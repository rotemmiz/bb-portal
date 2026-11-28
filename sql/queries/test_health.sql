-- name: ListInvocationsReadyToScan :many
-- Lists invocations whose tests should be rolled up by the test health
-- analyzer, newest first: finished (or past the grace period after
-- finishing), started within the backfill window, and either never
-- claimed or claimed by an analyzer that has not finished within
-- stale_after_seconds (measured with the database clock, like
-- claimed_at).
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
WHERE bi.started_at >= sqlc.arg(backfill_cutoff)::timestamptz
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
    WHERE fp.last_seen < sqlc.arg(cutoff)::date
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
