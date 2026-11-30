-- name: ListInvocationsReadyToScan :many
-- Lists invocations whose tests should be rolled up by the test health
-- analyzer, newest first: finished (or past the grace period after
-- finishing), started at or after started_from and, if before is set,
-- before it, and either never claimed or claimed by an analyzer that has
-- not finished within stale_after_seconds (measured with the database
-- clock, like claimed_at).
--
-- The analyzer sweeps the backfill window in slices of bounded length,
-- so that the cost of one call is bounded by the invocations of one
-- slice, whatever the plan, and a sweep of the window walks past the
-- invocations that are already done once rather than on every batch.
--
-- This takes no row locks: ingestion of late events must never wait for
-- a scan. Claiming is done by ClaimTestHealthScan.
SELECT
    bi.id,
    bi.invocation_id,
    bi.started_at,
    bi.ended_at
FROM bazel_invocations bi
LEFT JOIN test_health_scans s
    ON s.bazel_invocation_test_health_scan = bi.id
WHERE bi.started_at >= sqlc.arg(started_from)::timestamptz
    AND (sqlc.narg(before)::timestamptz IS NULL OR bi.started_at < sqlc.narg(before)::timestamptz)
    AND (
        (bi.exit_code_name IS NOT NULL AND bi.ended_at < sqlc.arg(grace_cutoff)::timestamptz)
        OR bi.bep_completed
    )
    AND (
        s.id IS NULL
        OR (s.state = 'running' AND s.claimed_at < now() - sqlc.arg(stale_after_seconds)::bigint * interval '1 second')
    )
ORDER BY bi.started_at DESC
LIMIT sqlc.arg(lim)::int;

-- name: ClaimTestHealthScan :execrows
-- Claims an invocation for scanning. Returns 1 if the claim was taken,
-- either because the invocation was never claimed or because the
-- previous claim was running and older than stale_after_seconds
-- (database clock). Returns 0 if
-- somebody else holds a fresh claim or the scan is done.
INSERT INTO test_health_scans (
    bazel_invocation_test_health_scan,
    state,
    claimed_at,
    claimed_by
)
VALUES (
    sqlc.arg(bazel_invocation_id)::bigint,
    'running',
    now(),
    sqlc.arg(claimed_by)::text
)
ON CONFLICT (bazel_invocation_test_health_scan) DO UPDATE SET
    claimed_at = now(),
    claimed_by = EXCLUDED.claimed_by
WHERE test_health_scans.state = 'running'
    AND test_health_scans.claimed_at < now() - sqlc.arg(stale_after_seconds)::bigint * interval '1 second';

-- name: CompleteTestHealthScan :execrows
-- Marks a claimed scan as done. Updates nothing if the claim has been
-- taken over by another analyzer in the meantime.
UPDATE test_health_scans
SET state = 'done',
    completed_at = now(),
    logs_scanned = sqlc.arg(logs_scanned)::bigint,
    bytes_read = sqlc.arg(bytes_read)::bigint,
    read_errors = sqlc.arg(read_errors)::bigint
WHERE bazel_invocation_test_health_scan = sqlc.arg(bazel_invocation_id)::bigint
    AND state = 'running'
    AND claimed_by = sqlc.arg(claimed_by)::text;

-- name: GetInvocationSourceInputs :one
-- Returns what is needed to determine the source (e.g. branch or build
-- kind) of an invocation. Tags are JSON arrays of {key, value} objects.
SELECT
    COALESCE(bi.username, '')::text AS username,
    COALESCE(bi.hostname, '')::text AS hostname,
    COALESCE((
        SELECT jsonb_agg(jsonb_build_object('key', it.key, 'value', it.value) ORDER BY it.id)
        FROM invocation_tags it
        WHERE it.bazel_invocation_id = bi.id
    ), '[]'::jsonb)::jsonb AS invocation_tags,
    COALESCE((
        SELECT jsonb_agg(jsonb_build_object('key', bt.key, 'value', bt.value) ORDER BY bt.id)
        FROM build_tags bt
        WHERE bt.build_id = bi.build_invocations
    ), '[]'::jsonb)::jsonb AS build_tags,
    COALESCE(bi.canonical_command_line, '{}'::jsonb)::jsonb AS command_line
FROM bazel_invocations bi
WHERE bi.id = sqlc.arg(bazel_invocation_id)::bigint;

-- name: ListInvocationTestAttempts :many
-- Lists every test attempt of an invocation together with its test.log,
-- if any. Callers decide which attempts count as uncached.
SELECT
    t.label::text AS label,
    inst.name::text AS instance_name,
    COALESCE(ts.overall_status, '')::text AS overall_status,
    ts.id AS summary_id,
    COALESCE(tr.status, '')::text AS status,
    COALESCE(tr.exit_code, 0)::int AS exit_code,
    COALESCE(tr.test_attempt_duration_in_ms, 0)::bigint AS duration_ms,
    (tr.cached_remotely IS TRUE OR tr.cached_locally IS TRUE)::boolean AS cached,
    log.hash AS log_hash,
    COALESCE(log.size_bytes, 0)::bigint AS log_size,
    COALESCE(log.rev2_instance_name, '')::text AS log_instance,
    COALESCE(log.digest_function, 0)::smallint AS log_digest_function
FROM invocation_targets it
JOIN targets t
    ON t.id = it.target_invocation_targets
JOIN instance_names inst
    ON inst.id = t.instance_name_targets
JOIN test_summaries ts
    ON ts.invocation_target_test_summary = it.id
JOIN test_results tr
    ON tr.test_summary_test_results = ts.id
LEFT JOIN LATERAL (
    SELECT d.hash, d.size_bytes, d.rev2_instance_name, d.digest_function
    FROM test_action_outputs tao
    JOIN files f
        ON f.id = tao.file_id
    JOIN file_paths fp
        ON fp.id = f.file_path_id
    JOIN digests d
        ON d.id = f.digest_id
    WHERE tao.test_result_id = tr.id
        AND (fp.path = 'test.log' OR fp.path LIKE '%/test.log')
    ORDER BY tao.id
    LIMIT 1
) log ON true
WHERE it.bazel_invocation_invocation_targets = sqlc.arg(bazel_invocation_id)::bigint
ORDER BY ts.id, tr.id;

-- name: UpsertTestHealthDaily :exec
-- Adds to the rollup of a label on a day. The histogram is added
-- element-wise.
INSERT INTO test_health_dailies (
    instance_name_test_health_dailies,
    source,
    label,
    day,
    uncached_runs,
    passed,
    failed,
    flaky,
    timeouts,
    crashes,
    duration_sum_ms,
    duration_histogram,
    logs_scanned,
    error_lines,
    exceptions
)
VALUES (
    sqlc.arg(instance_name_id)::bigint,
    sqlc.arg(source)::text,
    sqlc.arg(label)::text,
    sqlc.arg(day)::date,
    sqlc.arg(uncached_runs)::bigint,
    sqlc.arg(passed)::bigint,
    sqlc.arg(failed)::bigint,
    sqlc.arg(flaky)::bigint,
    sqlc.arg(timeouts)::bigint,
    sqlc.arg(crashes)::bigint,
    sqlc.arg(duration_sum_ms)::bigint,
    sqlc.arg(duration_histogram)::jsonb,
    sqlc.arg(logs_scanned)::bigint,
    sqlc.arg(error_lines)::bigint,
    sqlc.arg(exceptions)::bigint
)
ON CONFLICT (source, label, day, instance_name_test_health_dailies) DO UPDATE SET
    uncached_runs = test_health_dailies.uncached_runs + EXCLUDED.uncached_runs,
    passed = test_health_dailies.passed + EXCLUDED.passed,
    failed = test_health_dailies.failed + EXCLUDED.failed,
    flaky = test_health_dailies.flaky + EXCLUDED.flaky,
    timeouts = test_health_dailies.timeouts + EXCLUDED.timeouts,
    crashes = test_health_dailies.crashes + EXCLUDED.crashes,
    duration_sum_ms = test_health_dailies.duration_sum_ms + EXCLUDED.duration_sum_ms,
    duration_histogram = COALESCE((
        SELECT jsonb_agg(
            COALESCE((test_health_dailies.duration_histogram ->> (i - 1))::bigint, 0)
            + COALESCE((EXCLUDED.duration_histogram ->> (i - 1))::bigint, 0)
            ORDER BY i
        )
        FROM generate_series(
            1,
            GREATEST(
                jsonb_array_length(test_health_dailies.duration_histogram),
                jsonb_array_length(EXCLUDED.duration_histogram)
            )
        ) AS i
    ), '[]'::jsonb),
    logs_scanned = test_health_dailies.logs_scanned + EXCLUDED.logs_scanned,
    error_lines = test_health_dailies.error_lines + EXCLUDED.error_lines,
    exceptions = test_health_dailies.exceptions + EXCLUDED.exceptions;

-- name: UpsertTestHealthFingerprint :one
-- Inserts a fingerprint, or widens the seen range of an existing one.
-- The excerpt of an existing fingerprint is never changed. Returns the
-- ID of the fingerprint.
INSERT INTO test_health_fingerprints (
    instance_name_test_health_fingerprints,
    hash,
    kind,
    exception_type,
    normalized_message,
    top_frame,
    bad,
    excerpt,
    first_seen,
    last_seen
)
VALUES (
    sqlc.arg(instance_name_id)::bigint,
    sqlc.arg(hash)::bytea,
    sqlc.arg(kind)::text,
    sqlc.arg(exception_type)::text,
    sqlc.arg(normalized_message)::text,
    sqlc.arg(top_frame)::text,
    sqlc.arg(bad)::boolean,
    sqlc.arg(excerpt)::text,
    sqlc.arg(seen_at)::timestamptz,
    sqlc.arg(seen_at)::timestamptz
)
ON CONFLICT (hash, instance_name_test_health_fingerprints) DO UPDATE SET
    first_seen = least(test_health_fingerprints.first_seen, EXCLUDED.first_seen),
    last_seen = greatest(test_health_fingerprints.last_seen, EXCLUDED.last_seen)
RETURNING id;

-- name: UpsertTestHealthTargetFingerprintDaily :exec
-- Adds to the counts of a fingerprint for a label on a day. An existing
-- example is kept.
INSERT INTO test_health_target_fingerprint_dailies (
    instance_name_test_health_target_fingerprint_dailies,
    source,
    label,
    fingerprint_id,
    day,
    runs_with,
    occurrences,
    retry_lines,
    example_invocation_id,
    example_log_digest
)
VALUES (
    sqlc.arg(instance_name_id)::bigint,
    sqlc.arg(source)::text,
    sqlc.arg(label)::text,
    sqlc.arg(fingerprint_id)::bigint,
    sqlc.arg(day)::date,
    sqlc.arg(runs_with)::bigint,
    sqlc.arg(occurrences)::bigint,
    sqlc.arg(retry_lines)::bigint,
    sqlc.narg(example_invocation_id)::uuid,
    sqlc.arg(example_log_digest)::text
)
ON CONFLICT (source, label, fingerprint_id, day, instance_name_test_health_target_fingerprint_dailies) DO UPDATE SET
    runs_with = test_health_target_fingerprint_dailies.runs_with + EXCLUDED.runs_with,
    occurrences = test_health_target_fingerprint_dailies.occurrences + EXCLUDED.occurrences,
    retry_lines = test_health_target_fingerprint_dailies.retry_lines + EXCLUDED.retry_lines,
    example_invocation_id = COALESCE(test_health_target_fingerprint_dailies.example_invocation_id, EXCLUDED.example_invocation_id),
    example_log_digest = CASE
        WHEN test_health_target_fingerprint_dailies.example_invocation_id IS NULL
            THEN EXCLUDED.example_log_digest
        ELSE test_health_target_fingerprint_dailies.example_log_digest
    END;

-- name: DeleteExpiredTestHealth :one
-- Deletes daily rows and target-fingerprint rows older than cutoff, and
-- fingerprints that have not been seen since cutoff and are not used by
-- a remaining row. Returns the number of rows deleted.
WITH deleted_daily AS (
    DELETE FROM test_health_dailies
    WHERE day < sqlc.arg(cutoff)::date
    RETURNING 1
), deleted_target_fingerprint AS (
    DELETE FROM test_health_target_fingerprint_dailies
    WHERE day < sqlc.arg(cutoff)::date
    RETURNING 1
), deleted_fingerprint AS (
    DELETE FROM test_health_fingerprints fp
    -- cutoff is a UTC date: compare in UTC, whatever the session time zone.
    WHERE fp.last_seen < (sqlc.arg(cutoff)::date)::timestamp AT TIME ZONE 'UTC'
        AND NOT EXISTS (
            SELECT 1
            FROM test_health_target_fingerprint_dailies tfd
            WHERE tfd.fingerprint_id = fp.id
                AND tfd.day >= sqlc.arg(cutoff)::date
        )
    RETURNING 1
)
SELECT (
    (SELECT count(*) FROM deleted_daily)
    + (SELECT count(*) FROM deleted_target_fingerprint)
    + (SELECT count(*) FROM deleted_fingerprint)
)::bigint AS deleted;

-- name: ListTestHealthDaily :many
-- Lists the daily rollups of the given instance names in a day range
-- (inclusive), optionally restricted to one source.
SELECT
    inst.name::text AS instance_name,
    d.source,
    d.label,
    d.day,
    d.uncached_runs,
    d.passed,
    d.failed,
    d.flaky,
    d.timeouts,
    d.crashes,
    d.duration_sum_ms,
    d.duration_histogram,
    d.logs_scanned,
    d.error_lines,
    d.exceptions
FROM test_health_dailies d
JOIN instance_names inst
    ON inst.id = d.instance_name_test_health_dailies
WHERE inst.name = ANY(sqlc.arg(instance_names)::text[])
    AND d.day >= sqlc.arg(from_day)::date
    AND d.day <= sqlc.arg(to_day)::date
    AND (sqlc.narg(source)::text IS NULL OR d.source = sqlc.narg(source)::text)
ORDER BY d.label, d.day;

-- name: ListTestHealthFingerprintsByLabel :many
-- Lists, per label, the fingerprints seen in a day range (inclusive),
-- with their counts summed over the range.
SELECT
    inst.name::text AS instance_name,
    tfd.source,
    tfd.label,
    fp.id AS fingerprint_id,
    fp.hash,
    fp.kind,
    fp.exception_type,
    fp.normalized_message,
    fp.top_frame,
    fp.bad,
    fp.excerpt,
    sum(tfd.runs_with)::bigint AS runs_with,
    sum(tfd.occurrences)::bigint AS occurrences,
    sum(tfd.retry_lines)::bigint AS retry_lines,
    (array_agg(tfd.example_invocation_id ORDER BY tfd.day DESC)
        FILTER (WHERE tfd.example_invocation_id IS NOT NULL))[1]::uuid AS example_invocation_id,
    (array_agg(tfd.example_log_digest ORDER BY tfd.day DESC)
        FILTER (WHERE tfd.example_invocation_id IS NOT NULL))[1]::text AS example_log_digest
FROM test_health_target_fingerprint_dailies tfd
JOIN test_health_fingerprints fp
    ON fp.id = tfd.fingerprint_id
JOIN instance_names inst
    ON inst.id = tfd.instance_name_test_health_target_fingerprint_dailies
WHERE inst.name = ANY(sqlc.arg(instance_names)::text[])
    AND tfd.day >= sqlc.arg(from_day)::date
    AND tfd.day <= sqlc.arg(to_day)::date
    AND (sqlc.narg(source)::text IS NULL OR tfd.source = sqlc.narg(source)::text)
GROUP BY inst.name, tfd.source, tfd.label, fp.id
ORDER BY tfd.label, occurrences DESC;

-- name: ListTestHealthFingerprintLabelCounts :many
-- Counts, per fingerprint, the distinct labels it was seen in within a
-- day range (inclusive). Used to recognise fingerprints shared by many
-- labels, which point at infrastructure rather than at one test.
SELECT
    tfd.fingerprint_id,
    count(DISTINCT tfd.label)::bigint AS label_count
FROM test_health_target_fingerprint_dailies tfd
JOIN instance_names inst
    ON inst.id = tfd.instance_name_test_health_target_fingerprint_dailies
WHERE inst.name = ANY(sqlc.arg(instance_names)::text[])
    AND tfd.day >= sqlc.arg(from_day)::date
    AND tfd.day <= sqlc.arg(to_day)::date
    AND (sqlc.narg(source)::text IS NULL OR tfd.source = sqlc.narg(source)::text)
GROUP BY tfd.fingerprint_id;

-- name: ListTestHealthSources :many
-- Lists the sources with daily rollups of the given instance names in a
-- day range (inclusive), with their uncached runs, most runs first.
SELECT
    d.source::text AS source,
    sum(d.uncached_runs)::bigint AS runs
FROM test_health_dailies d
JOIN instance_names inst
    ON inst.id = d.instance_name_test_health_dailies
WHERE inst.name = ANY(sqlc.arg(instance_names)::text[])
    AND d.day >= sqlc.arg(from_day)::date
    AND d.day <= sqlc.arg(to_day)::date
GROUP BY d.source
ORDER BY runs DESC, d.source COLLATE "C";

-- name: ListTestHealthLabelStats :many
-- Sums the daily rollups of one source per label over a day range
-- (inclusive), merging instance names. Days from recent_from on are
-- recent, the others earlier. A label-day is flaky when, on one instance
-- name, it has a flaky run or both a passed and a failed run: a pass on
-- one instance name and a failure on another is not flaky.
--
-- The histograms of the recent and the earlier days are summed
-- element-wise, one aggregate per bucket: there must be exactly
-- store.HistogramBuckets (40) of them. A bucket is null when there are no
-- such days. This is a single pass over the rows: exploding the
-- histograms into one row per bucket is several times slower at
-- main-branch scale.
--
-- path_prefix selects labels at a package boundary: a label matches when
-- path_prefix is empty, equals the label, or is followed in the label by
-- '/' or ':'. label, when set, selects that label only.
SELECT
    d.label::text AS label,
    sum(d.uncached_runs)::bigint AS runs,
    sum(d.duration_sum_ms)::bigint AS total_ms,
    sum(d.failed)::bigint AS failed,
    sum(d.flaky)::bigint AS flaky_runs,
    (count(DISTINCT d.day) FILTER (WHERE d.flaky > 0 OR (d.passed > 0 AND d.failed > 0)))::bigint AS flaky_days,
    sum(d.crashes)::bigint AS crashes,
    sum(d.timeouts)::bigint AS timeouts,
    COALESCE(sum(d.uncached_runs) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date), 0)::bigint AS recent_runs,
    COALESCE(sum(d.uncached_runs) FILTER (WHERE d.day < sqlc.arg(recent_from)::date), 0)::bigint AS earlier_runs,
    jsonb_build_array(
        sum((d.duration_histogram ->> 0)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 1)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 2)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 3)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 4)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 5)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 6)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 7)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 8)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 9)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 10)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 11)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 12)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 13)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 14)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 15)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 16)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 17)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 18)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 19)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 20)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 21)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 22)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 23)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 24)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 25)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 26)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 27)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 28)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 29)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 30)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 31)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 32)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 33)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 34)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 35)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 36)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 37)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 38)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 39)::bigint) FILTER (WHERE d.day >= sqlc.arg(recent_from)::date)
    )::jsonb AS recent_histogram,
    jsonb_build_array(
        sum((d.duration_histogram ->> 0)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 1)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 2)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 3)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 4)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 5)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 6)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 7)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 8)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 9)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 10)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 11)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 12)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 13)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 14)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 15)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 16)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 17)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 18)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 19)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 20)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 21)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 22)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 23)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 24)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 25)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 26)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 27)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 28)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 29)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 30)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 31)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 32)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 33)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 34)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 35)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 36)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 37)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 38)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date),
        sum((d.duration_histogram ->> 39)::bigint) FILTER (WHERE d.day < sqlc.arg(recent_from)::date)
    )::jsonb AS earlier_histogram
FROM test_health_dailies d
JOIN instance_names inst
    ON inst.id = d.instance_name_test_health_dailies
WHERE inst.name = ANY(sqlc.arg(instance_names)::text[])
    AND d.day >= sqlc.arg(from_day)::date
    AND d.day <= sqlc.arg(to_day)::date
    AND d.source = sqlc.arg(source)::text
    AND (sqlc.arg(path_prefix)::text = ''
        OR d.label = sqlc.arg(path_prefix)::text
        OR starts_with(d.label, sqlc.arg(path_prefix)::text || '/')
        OR starts_with(d.label, sqlc.arg(path_prefix)::text || ':'))
    AND (sqlc.narg(label)::text IS NULL OR d.label = sqlc.narg(label)::text)
GROUP BY d.label
ORDER BY d.label COLLATE "C";

-- name: ListTestHealthDailyForLabels :many
-- Lists the daily rollups of the given labels of one source in a day range
-- (inclusive). Rows of different instance names are returned separately.
SELECT
    d.label,
    d.day,
    d.uncached_runs,
    d.passed,
    d.failed,
    d.flaky,
    d.crashes,
    d.duration_histogram,
    d.error_lines
FROM test_health_dailies d
JOIN instance_names inst
    ON inst.id = d.instance_name_test_health_dailies
WHERE inst.name = ANY(sqlc.arg(instance_names)::text[])
    AND d.day >= sqlc.arg(from_day)::date
    AND d.day <= sqlc.arg(to_day)::date
    AND d.source = sqlc.arg(source)::text
    AND d.label = ANY(sqlc.arg(labels)::text[])
ORDER BY d.label COLLATE "C", d.day;

-- name: ListTestHealthLabelInvocations :many
-- Lists the scanned invocations that started in [from_time, to_time) and
-- ran the label, most recent first, with what is needed to determine their
-- source (as in GetInvocationSourceInputs).
SELECT
    bi.id,
    bi.started_at,
    COALESCE(bi.username, '')::text AS username,
    COALESCE(bi.hostname, '')::text AS hostname,
    COALESCE((
        SELECT jsonb_agg(jsonb_build_object('key', itag.key, 'value', itag.value) ORDER BY itag.id)
        FROM invocation_tags itag
        WHERE itag.bazel_invocation_id = bi.id
    ), '[]'::jsonb)::jsonb AS invocation_tags,
    COALESCE((
        SELECT jsonb_agg(jsonb_build_object('key', bt.key, 'value', bt.value) ORDER BY bt.id)
        FROM build_tags bt
        WHERE bt.build_id = bi.build_invocations
    ), '[]'::jsonb)::jsonb AS build_tags,
    COALESCE(bi.canonical_command_line, '{}'::jsonb)::jsonb AS command_line
FROM bazel_invocations bi
JOIN test_health_scans sc
    ON sc.bazel_invocation_test_health_scan = bi.id
    AND sc.state = 'done'
WHERE bi.started_at >= sqlc.arg(from_time)::timestamptz
    AND bi.started_at < sqlc.arg(to_time)::timestamptz
    AND bi.id IN (
        SELECT it.bazel_invocation_invocation_targets
        FROM targets t
        JOIN instance_names inst
            ON inst.id = t.instance_name_targets
        JOIN invocation_targets it
            ON it.target_invocation_targets = t.id
        WHERE t.label = sqlc.arg(label)::text
            AND inst.name = ANY(sqlc.arg(instance_names)::text[])
    )
ORDER BY bi.started_at DESC, bi.id DESC
LIMIT sqlc.arg(lim)::int;

-- name: ListTestHealthLabelRuns :many
-- Lists the runs (test summaries) of a label in the given invocations that
-- are not fully cached, at most lim of them, most recent first, with one
-- row per uncached attempt. A run without attempts has one row with a null
-- attempt.
WITH runs AS (
    SELECT
        ts.id,
        bi.invocation_id,
        COALESCE(ts.first_start_time, bi.started_at) AS started_at,
        COALESCE(ts.overall_status, '') AS overall_status
    FROM bazel_invocations bi
    JOIN invocation_targets it
        ON it.bazel_invocation_invocation_targets = bi.id
    JOIN targets t
        ON t.id = it.target_invocation_targets
    JOIN instance_names inst
        ON inst.id = t.instance_name_targets
    JOIN test_summaries ts
        ON ts.invocation_target_test_summary = it.id
    WHERE bi.id = ANY(sqlc.arg(invocation_ids)::bigint[])
        AND t.label = sqlc.arg(label)::text
        AND inst.name = ANY(sqlc.arg(instance_names)::text[])
        AND NOT (
            EXISTS (
                SELECT 1 FROM test_results tr
                WHERE tr.test_summary_test_results = ts.id
            )
            AND NOT EXISTS (
                SELECT 1 FROM test_results tr
                WHERE tr.test_summary_test_results = ts.id
                    AND tr.cached_remotely IS NOT TRUE
                    AND tr.cached_locally IS NOT TRUE
            )
        )
    ORDER BY 3 DESC, ts.id DESC
    LIMIT sqlc.arg(lim)::int
)
SELECT
    r.id AS summary_id,
    r.invocation_id,
    r.started_at::timestamptz AS started_at,
    r.overall_status::text AS overall_status,
    (tr.id IS NOT NULL)::boolean AS has_attempt,
    COALESCE(tr.shard, 0)::int AS shard,
    COALESCE(tr.run, 0)::int AS run,
    COALESCE(tr.attempt, 0)::int AS attempt,
    COALESCE(tr.test_attempt_start, r.started_at)::timestamptz AS attempt_start,
    COALESCE(tr.status, '')::text AS status,
    COALESCE(tr.exit_code, 0)::int AS exit_code,
    COALESCE(tr.test_attempt_duration_in_ms, 0)::bigint AS duration_ms
FROM runs r
LEFT JOIN test_results tr
    ON tr.test_summary_test_results = r.id
    AND tr.cached_remotely IS NOT TRUE
    AND tr.cached_locally IS NOT TRUE
ORDER BY r.started_at DESC, r.id DESC, tr.shard, tr.run, tr.attempt;

-- name: CountTestHealthLabelCachedRuns :one
-- Counts the runs (test summaries) of a label in the given invocations
-- all of whose attempts were cached.
SELECT count(*)::int
FROM bazel_invocations bi
JOIN invocation_targets it
    ON it.bazel_invocation_invocation_targets = bi.id
JOIN targets t
    ON t.id = it.target_invocation_targets
JOIN instance_names inst
    ON inst.id = t.instance_name_targets
JOIN test_summaries ts
    ON ts.invocation_target_test_summary = it.id
WHERE bi.id = ANY(sqlc.arg(invocation_ids)::bigint[])
    AND t.label = sqlc.arg(label)::text
    AND inst.name = ANY(sqlc.arg(instance_names)::text[])
    AND EXISTS (
        SELECT 1 FROM test_results tr
        WHERE tr.test_summary_test_results = ts.id
    )
    AND NOT EXISTS (
        SELECT 1 FROM test_results tr
        WHERE tr.test_summary_test_results = ts.id
            AND tr.cached_remotely IS NOT TRUE
            AND tr.cached_locally IS NOT TRUE
    );

-- name: ListTestHealthSharedFingerprints :many
-- Lists the fingerprints of one source seen in at least min_targets
-- distinct labels within a day range (inclusive), most labels first.
-- Fingerprints are identified by hash, merging instance names. Whether a
-- fingerprint is shared is decided over all labels; path_prefix only
-- hides fingerprints none of whose labels match it (at a package
-- boundary, as in ListTestHealthLabelStats). total is the
-- number of matching fingerprints before the limit.
WITH pairs AS (
    SELECT
        fp.hash,
        tfd.label,
        sum(tfd.runs_with) AS runs_with,
        sum(tfd.occurrences) AS occurrences,
        sum(tfd.retry_lines) AS retry_lines,
        (array_agg(tfd.example_invocation_id ORDER BY tfd.day DESC)
            FILTER (WHERE tfd.example_invocation_id IS NOT NULL))[1] AS example_invocation_id,
        max(tfd.day) AS last_day
    FROM test_health_target_fingerprint_dailies tfd
    JOIN test_health_fingerprints fp
        ON fp.id = tfd.fingerprint_id
    JOIN instance_names inst
        ON inst.id = tfd.instance_name_test_health_target_fingerprint_dailies
    WHERE inst.name = ANY(sqlc.arg(instance_names)::text[])
        AND tfd.day >= sqlc.arg(from_day)::date
        AND tfd.day <= sqlc.arg(to_day)::date
        AND tfd.source = sqlc.arg(source)::text
    GROUP BY fp.hash, tfd.label
), fps AS (
    SELECT
        hash,
        count(*) AS targets,
        sum(runs_with) AS runs_with,
        sum(occurrences) AS occurrences,
        sum(retry_lines) AS retry_lines,
        (array_agg(example_invocation_id ORDER BY last_day DESC)
            FILTER (WHERE example_invocation_id IS NOT NULL))[1] AS example_invocation_id,
        to_jsonb((array_agg(label ORDER BY runs_with DESC, label COLLATE "C"))[1:5]) AS example_labels,
        bool_or((sqlc.arg(path_prefix)::text = ''
            OR label = sqlc.arg(path_prefix)::text
            OR starts_with(label, sqlc.arg(path_prefix)::text || '/')
            OR starts_with(label, sqlc.arg(path_prefix)::text || ':'))) AS matches_prefix
    FROM pairs
    GROUP BY hash
    HAVING count(*) >= sqlc.arg(min_targets)::bigint
), meta AS (
    SELECT
        f.hash,
        min(f.id) AS representative_id,
        bool_or(f.bad) AS bad,
        min(f.first_seen) AS first_seen,
        max(f.last_seen) AS last_seen
    FROM test_health_fingerprints f
    JOIN instance_names inst
        ON inst.id = f.instance_name_test_health_fingerprints
    WHERE inst.name = ANY(sqlc.arg(instance_names)::text[])
        AND f.hash IN (SELECT hash FROM fps WHERE matches_prefix)
    GROUP BY f.hash
)
SELECT
    fps.hash::bytea AS hash,
    rep.kind::text AS kind,
    rep.exception_type::text AS exception_type,
    rep.normalized_message::text AS normalized_message,
    rep.top_frame::text AS top_frame,
    rep.excerpt::text AS excerpt,
    meta.bad::boolean AS bad,
    meta.first_seen::timestamptz AS first_seen,
    meta.last_seen::timestamptz AS last_seen,
    fps.targets::bigint AS targets,
    fps.runs_with::bigint AS runs_with,
    fps.occurrences::bigint AS occurrences,
    fps.retry_lines::bigint AS retry_lines,
    fps.example_invocation_id::uuid AS example_invocation_id,
    COALESCE(fps.example_labels, '[]'::jsonb)::jsonb AS example_labels,
    (count(*) OVER ())::bigint AS total
FROM fps
JOIN meta
    ON meta.hash = fps.hash
JOIN test_health_fingerprints rep
    ON rep.id = meta.representative_id
WHERE fps.matches_prefix
ORDER BY fps.targets DESC, fps.runs_with DESC, fps.hash
LIMIT sqlc.arg(lim)::int;

-- name: ListTestHealthSpecificFingerprints :many
-- Lists, per label matching path_prefix (at a package boundary, as in
-- ListTestHealthLabelStats), the fingerprints of one
-- source within a day range (inclusive) that are seen in fewer than
-- min_targets distinct labels in all. Bad fingerprints come first, then
-- the ones in most runs. Fingerprints are identified by hash, merging
-- instance names. The label_ columns are the counts of the label, the
-- others are summed over all labels.
WITH pairs AS (
    SELECT
        fp.hash,
        tfd.label,
        sum(tfd.runs_with) AS runs_with,
        sum(tfd.occurrences) AS occurrences,
        sum(tfd.retry_lines) AS retry_lines,
        (array_agg(tfd.example_invocation_id ORDER BY tfd.day DESC)
            FILTER (WHERE tfd.example_invocation_id IS NOT NULL))[1] AS example_invocation_id,
        max(tfd.day) AS last_day
    FROM test_health_target_fingerprint_dailies tfd
    JOIN test_health_fingerprints fp
        ON fp.id = tfd.fingerprint_id
    JOIN instance_names inst
        ON inst.id = tfd.instance_name_test_health_target_fingerprint_dailies
    WHERE inst.name = ANY(sqlc.arg(instance_names)::text[])
        AND tfd.day >= sqlc.arg(from_day)::date
        AND tfd.day <= sqlc.arg(to_day)::date
        AND tfd.source = sqlc.arg(source)::text
    GROUP BY fp.hash, tfd.label
), fps AS (
    SELECT
        hash,
        count(*) AS targets,
        sum(runs_with) AS runs_with,
        sum(occurrences) AS occurrences,
        sum(retry_lines) AS retry_lines,
        to_jsonb((array_agg(label ORDER BY runs_with DESC, label COLLATE "C"))[1:5]) AS example_labels
    FROM pairs
    GROUP BY hash
    HAVING count(*) < sqlc.arg(min_targets)::bigint
), meta AS (
    SELECT
        f.hash,
        min(f.id) AS representative_id,
        bool_or(f.bad) AS bad,
        min(f.first_seen) AS first_seen,
        max(f.last_seen) AS last_seen
    FROM test_health_fingerprints f
    JOIN instance_names inst
        ON inst.id = f.instance_name_test_health_fingerprints
    WHERE inst.name = ANY(sqlc.arg(instance_names)::text[])
        AND f.hash IN (SELECT hash FROM fps)
    GROUP BY f.hash
)
SELECT
    p.label::text AS label,
    p.runs_with::bigint AS label_runs_with,
    p.occurrences::bigint AS label_occurrences,
    fps.hash::bytea AS hash,
    rep.kind::text AS kind,
    rep.exception_type::text AS exception_type,
    rep.normalized_message::text AS normalized_message,
    rep.top_frame::text AS top_frame,
    rep.excerpt::text AS excerpt,
    meta.bad::boolean AS bad,
    meta.first_seen::timestamptz AS first_seen,
    meta.last_seen::timestamptz AS last_seen,
    fps.targets::bigint AS targets,
    fps.runs_with::bigint AS runs_with,
    fps.occurrences::bigint AS occurrences,
    fps.retry_lines::bigint AS retry_lines,
    p.example_invocation_id::uuid AS example_invocation_id,
    COALESCE(fps.example_labels, '[]'::jsonb)::jsonb AS example_labels
FROM pairs p
JOIN fps
    ON fps.hash = p.hash
JOIN meta
    ON meta.hash = p.hash
JOIN test_health_fingerprints rep
    ON rep.id = meta.representative_id
WHERE (sqlc.arg(path_prefix)::text = ''
            OR p.label = sqlc.arg(path_prefix)::text
            OR starts_with(p.label, sqlc.arg(path_prefix)::text || '/')
            OR starts_with(p.label, sqlc.arg(path_prefix)::text || ':'))
ORDER BY meta.bad DESC, p.runs_with DESC, p.occurrences DESC, p.label COLLATE "C", p.hash
LIMIT sqlc.arg(lim)::int;

-- name: CountTestHealthLabelsWithBadFingerprints :one
-- Counts the labels of one source matching path_prefix (at a package
-- boundary, as in ListTestHealthLabelStats) that had a bad fingerprint within a day range (inclusive).
SELECT count(DISTINCT tfd.label)::bigint AS labels
FROM test_health_target_fingerprint_dailies tfd
JOIN test_health_fingerprints fp
    ON fp.id = tfd.fingerprint_id
JOIN instance_names inst
    ON inst.id = tfd.instance_name_test_health_target_fingerprint_dailies
WHERE inst.name = ANY(sqlc.arg(instance_names)::text[])
    AND tfd.day >= sqlc.arg(from_day)::date
    AND tfd.day <= sqlc.arg(to_day)::date
    AND tfd.source = sqlc.arg(source)::text
    AND fp.bad
    AND (sqlc.arg(path_prefix)::text = ''
            OR tfd.label = sqlc.arg(path_prefix)::text
            OR starts_with(tfd.label, sqlc.arg(path_prefix)::text || '/')
            OR starts_with(tfd.label, sqlc.arg(path_prefix)::text || ':'));

-- name: ListTestHealthLabelFingerprints :many
-- Lists the fingerprints of one label of one source within a day range
-- (inclusive), bad ones first, then the ones in most runs. Fingerprints
-- are identified by hash, merging instance names. The label_ columns are
-- the counts of the label; targets and the other counts are over all
-- labels, so that shared fingerprints can be recognised.
WITH mine AS (
    SELECT
        fp.hash,
        sum(tfd.runs_with) AS runs_with,
        sum(tfd.occurrences) AS occurrences,
        (array_agg(tfd.example_invocation_id ORDER BY tfd.day DESC)
            FILTER (WHERE tfd.example_invocation_id IS NOT NULL))[1] AS example_invocation_id
    FROM test_health_target_fingerprint_dailies tfd
    JOIN test_health_fingerprints fp
        ON fp.id = tfd.fingerprint_id
    JOIN instance_names inst
        ON inst.id = tfd.instance_name_test_health_target_fingerprint_dailies
    WHERE inst.name = ANY(sqlc.arg(instance_names)::text[])
        AND tfd.day >= sqlc.arg(from_day)::date
        AND tfd.day <= sqlc.arg(to_day)::date
        AND tfd.source = sqlc.arg(source)::text
        AND tfd.label = sqlc.arg(label)::text
    GROUP BY fp.hash
), pairs AS (
    SELECT
        fp.hash,
        tfd.label,
        sum(tfd.runs_with) AS runs_with,
        sum(tfd.occurrences) AS occurrences,
        sum(tfd.retry_lines) AS retry_lines
    FROM test_health_target_fingerprint_dailies tfd
    JOIN test_health_fingerprints fp
        ON fp.id = tfd.fingerprint_id
    JOIN instance_names inst
        ON inst.id = tfd.instance_name_test_health_target_fingerprint_dailies
    WHERE inst.name = ANY(sqlc.arg(instance_names)::text[])
        AND tfd.day >= sqlc.arg(from_day)::date
        AND tfd.day <= sqlc.arg(to_day)::date
        AND tfd.source = sqlc.arg(source)::text
        AND fp.hash IN (SELECT hash FROM mine)
    GROUP BY fp.hash, tfd.label
), fps AS (
    SELECT
        hash,
        count(*) AS targets,
        sum(runs_with) AS runs_with,
        sum(occurrences) AS occurrences,
        sum(retry_lines) AS retry_lines,
        to_jsonb((array_agg(label ORDER BY runs_with DESC, label COLLATE "C"))[1:5]) AS example_labels
    FROM pairs
    GROUP BY hash
), meta AS (
    SELECT
        f.hash,
        min(f.id) AS representative_id,
        bool_or(f.bad) AS bad,
        min(f.first_seen) AS first_seen,
        max(f.last_seen) AS last_seen
    FROM test_health_fingerprints f
    JOIN instance_names inst
        ON inst.id = f.instance_name_test_health_fingerprints
    WHERE inst.name = ANY(sqlc.arg(instance_names)::text[])
        AND f.hash IN (SELECT hash FROM mine)
    GROUP BY f.hash
)
SELECT
    mine.runs_with::bigint AS label_runs_with,
    mine.occurrences::bigint AS label_occurrences,
    fps.hash::bytea AS hash,
    rep.kind::text AS kind,
    rep.exception_type::text AS exception_type,
    rep.normalized_message::text AS normalized_message,
    rep.top_frame::text AS top_frame,
    rep.excerpt::text AS excerpt,
    meta.bad::boolean AS bad,
    meta.first_seen::timestamptz AS first_seen,
    meta.last_seen::timestamptz AS last_seen,
    fps.targets::bigint AS targets,
    fps.runs_with::bigint AS runs_with,
    fps.occurrences::bigint AS occurrences,
    fps.retry_lines::bigint AS retry_lines,
    mine.example_invocation_id::uuid AS example_invocation_id,
    COALESCE(fps.example_labels, '[]'::jsonb)::jsonb AS example_labels
FROM mine
JOIN fps
    ON fps.hash = mine.hash
JOIN meta
    ON meta.hash = mine.hash
JOIN test_health_fingerprints rep
    ON rep.id = meta.representative_id
ORDER BY meta.bad DESC, mine.runs_with DESC, mine.occurrences DESC, mine.hash
LIMIT sqlc.arg(lim)::int;
