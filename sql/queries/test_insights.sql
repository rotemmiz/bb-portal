-- name: GetInvocationForTests :one
SELECT
    bi.id,
    bi.started_at,
    bi.ended_at,
    bi.exit_code_name,
    bi.bep_completed
FROM bazel_invocations bi
WHERE bi.invocation_id = sqlc.arg(invocation_id)::uuid;

-- name: ListInvocationTestSummaryIDs :many
-- Lists the test summary IDs of an invocation, to check whether cached
-- per-test data still covers all tests of a running invocation.
--
-- The invocation targets are collected into an array first: as a join,
-- the planner prefers a sequential scan of all test summaries, which is
-- several times slower for large invocations.
SELECT ts.id
FROM test_summaries ts
WHERE ts.invocation_target_test_summary = ANY(ARRAY(
    SELECT it.id
    FROM invocation_targets it
    WHERE it.bazel_invocation_invocation_targets = sqlc.arg(bazel_invocation_id)::bigint
))
ORDER BY ts.id;

-- name: ListInvocationTests :many
WITH queue AS (
    -- Time spent queued, summed over the results that actually ran.
    SELECT
        tr.test_summary_test_results AS test_summary_id,
        sum((child.value ->> 'DurationMillis')::bigint)::bigint AS queue_ms
    FROM invocation_targets it
    JOIN test_summaries ts
        ON ts.invocation_target_test_summary = it.id
    JOIN test_results tr
        ON tr.test_summary_test_results = ts.id
    CROSS JOIN LATERAL jsonb_array_elements(
        CASE WHEN jsonb_typeof(tr.timing_breakdown -> 'Children') = 'array'
            THEN tr.timing_breakdown -> 'Children' ELSE '[]'::jsonb END
    ) AS child(value)
    WHERE it.bazel_invocation_invocation_targets = sqlc.arg(bazel_invocation_id)::bigint
        AND tr.cached_remotely IS NOT TRUE
        AND child.value ->> 'Name' = 'queueTime'
    GROUP BY tr.test_summary_test_results
)
SELECT
    ts.id AS test_summary_id,
    t.id AS target_id,
    t.label,
    ts.overall_status,
    ts.total_run_duration_in_ms,
    COALESCE(ts.total_num_cached >= ts.total_run_count AND ts.total_run_count > 0, false)::boolean AS cached,
    ts.shard_count,
    ts.attempt_count,
    ts.first_start_time,
    ts.last_stop_time,
    queue.queue_ms
FROM invocation_targets it
JOIN targets t
    ON t.id = it.target_invocation_targets
JOIN test_summaries ts
    ON ts.invocation_target_test_summary = it.id
LEFT JOIN queue
    ON queue.test_summary_id = ts.id
WHERE it.bazel_invocation_invocation_targets = sqlc.arg(bazel_invocation_id)::bigint;

-- name: ListInvocationTestBaselines :many
-- For every test summary of an invocation, aggregates the (up to)
-- baseline_runs most recent uncached runs of the same target that started
-- in [window_start, started_at).
--
-- The history is ranked set-wise instead of with one LATERAL lookup per
-- target: there is no index that orders a target's runs by time, so a
-- per-target lookup has to visit every run of the target (hundreds each),
-- which is far slower for large invocations than one pass over the window.
WITH baseline AS (
    SELECT
        ranked.target_id,
        count(*) AS run_count,
        percentile_cont(0.5) WITHIN GROUP (ORDER BY ranked.duration_ms)::float8 AS median_ms,
        jsonb_agg(jsonb_build_array(ranked.duration_ms, ranked.status) ORDER BY ranked.started_at) AS recent
    FROM (
        SELECT
            it2.target_invocation_targets AS target_id,
            ts2.total_run_duration_in_ms AS duration_ms,
            ts2.overall_status AS status,
            bi2.started_at,
            row_number() OVER (
                PARTITION BY it2.target_invocation_targets
                ORDER BY bi2.started_at DESC, bi2.id DESC
            ) AS rn
        FROM test_summaries ts2
        JOIN invocation_targets it2
            ON it2.id = ts2.invocation_target_test_summary
        JOIN bazel_invocations bi2
            ON bi2.id = it2.bazel_invocation_invocation_targets
        WHERE bi2.started_at < sqlc.arg(started_at)::timestamptz
            AND bi2.started_at >= sqlc.arg(window_start)::timestamptz
            AND bi2.id <> sqlc.arg(bazel_invocation_id)::bigint
            -- Keep this IN (SELECT ...) inline. As a CTE the planner
            -- misestimates the number of distinct targets and picks a plan
            -- that took ~17 s instead of ~3.4 s on a production-sized
            -- dataset.
            AND it2.target_invocation_targets IN (
                SELECT it3.target_invocation_targets
                FROM invocation_targets it3
                WHERE it3.bazel_invocation_invocation_targets = sqlc.arg(bazel_invocation_id)::bigint
            )
            AND NOT COALESCE(ts2.total_num_cached >= ts2.total_run_count AND ts2.total_run_count > 0, false)
            AND ts2.overall_status <> ''
            AND ts2.total_run_duration_in_ms IS NOT NULL
    ) AS ranked
    WHERE ranked.rn <= sqlc.arg(baseline_runs)::bigint
    GROUP BY ranked.target_id
)
SELECT
    ts.id AS test_summary_id,
    COALESCE(baseline.run_count, 0)::bigint AS run_count,
    baseline.median_ms,
    -- [duration_ms, status] pairs, oldest to newest.
    COALESCE(baseline.recent, '[]'::jsonb)::jsonb AS recent
FROM invocation_targets it
JOIN test_summaries ts
    ON ts.invocation_target_test_summary = it.id
LEFT JOIN baseline
    ON baseline.target_id = it.target_invocation_targets
WHERE it.bazel_invocation_invocation_targets = sqlc.arg(bazel_invocation_id)::bigint;

-- name: ListTestTargetHistory :many
SELECT
    bi.invocation_id,
    ts.id AS test_summary_id,
    bi.started_at,
    bi.username,
    ts.overall_status,
    ts.total_run_duration_in_ms,
    COALESCE(ts.total_num_cached >= ts.total_run_count AND ts.total_run_count > 0, false)::boolean AS cached,
    ts.shard_count,
    ts.attempt_count
FROM invocation_targets it
JOIN bazel_invocations bi
    ON bi.id = it.bazel_invocation_invocation_targets
JOIN test_summaries ts
    ON ts.invocation_target_test_summary = it.id
WHERE it.target_invocation_targets = sqlc.arg(target_id)::bigint
    AND bi.started_at >= sqlc.arg(since)::timestamptz
ORDER BY bi.started_at DESC
LIMIT sqlc.arg(lim)::int;

-- name: ListTestShardHistory :many
-- The newest attempts first, capped at lim as a safeguard against targets
-- with an unusually large number of shards and runs.
SELECT
    tr.shard,
    tr.attempt,
    tr.status,
    tr.test_attempt_duration_in_ms
FROM invocation_targets it
JOIN bazel_invocations bi
    ON bi.id = it.bazel_invocation_invocation_targets
JOIN test_summaries ts
    ON ts.invocation_target_test_summary = it.id
JOIN test_results tr
    ON tr.test_summary_test_results = ts.id
WHERE it.target_invocation_targets = sqlc.arg(target_id)::bigint
    AND bi.started_at >= sqlc.arg(since)::timestamptz
    AND NOT COALESCE(ts.total_num_cached >= ts.total_run_count AND ts.total_run_count > 0, false)
ORDER BY bi.started_at DESC
LIMIT sqlc.arg(lim)::int;

-- name: SetPlanCacheModeForceCustomPlan :exec
-- Makes PostgreSQL plan each execution of a prepared statement with its
-- actual parameters for the rest of the current transaction.
SELECT set_config('plan_cache_mode', 'force_custom_plan', true);
