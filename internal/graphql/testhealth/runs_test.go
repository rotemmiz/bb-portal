package testhealth

import (
	"testing"
	"time"

	"github.com/buildbarn/bb-portal/internal/database/sqlc"
	"github.com/buildbarn/bb-portal/internal/graphql/model"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

func TestRunOutcome(t *testing.T) {
	type at = model.TestRunAttempt
	pass := &at{Status: "PASSED"}
	fail := &at{Status: "FAILED", ExitCode: 1}
	crash := &at{Status: "FAILED", ExitCode: 137}
	timeout := &at{Status: "TIMEOUT", ExitCode: 142}
	cases := []struct {
		name     string
		overall  string
		attempts []*at
		want     model.TestRunOutcome
	}{
		{"clean pass", "PASSED", []*at{pass}, model.TestRunOutcomePassed},
		{"pass on retry", "FLAKY", []*at{fail, pass}, model.TestRunOutcomePassedOnRetry},
		{"pass after crash", "FLAKY", []*at{fail, crash, pass}, model.TestRunOutcomePassedAfterCrash},
		{"pass after timeout", "FLAKY", []*at{timeout, pass}, model.TestRunOutcomePassedAfterCrash},
		{"failed", "FAILED", []*at{fail, fail}, model.TestRunOutcomeFailed},
		{"crash then plain failure", "FAILED", []*at{crash, fail}, model.TestRunOutcomeFailed},
		{"failed by crash", "FAILED", []*at{fail, crash}, model.TestRunOutcomeCrashed},
		{"timed out", "TIMEOUT", []*at{timeout}, model.TestRunOutcomeTimedOut},
		{"failed to build", "FAILED_TO_BUILD", nil, model.TestRunOutcomeNotRun},
		{"remote failure", "REMOTE_FAILURE", []*at{crash}, model.TestRunOutcomeNotRun},
		{"no attempts", "PASSED", nil, model.TestRunOutcomeNotRun},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, runOutcome(tc.overall, tc.attempts), tc.name)
	}
}

func TestRunOutcomeShards(t *testing.T) {
	// The last attempt of each shard decides: shard 0 failed, shard 1
	// crashed on its last attempt.
	attempts := []*model.TestRunAttempt{
		{Shard: 0, Attempt: 1, Status: "FAILED", ExitCode: 1},
		{Shard: 1, Attempt: 1, Status: "FAILED", ExitCode: 1},
		{Shard: 1, Attempt: 2, Status: "FAILED", ExitCode: 139},
	}
	require.Equal(t, model.TestRunOutcomeCrashed, runOutcome("FAILED", attempts))
}

func TestTestRun(t *testing.T) {
	ts := func(s string) pgtype.Timestamptz {
		tm, err := time.Parse(time.RFC3339, s)
		require.NoError(t, err)
		return pgtype.Timestamptz{Time: tm, Valid: true}
	}
	row := func(shard, attempt int32, start, status string, exit int32, ms int64) sqlc.ListTestHealthLabelRunsRow {
		return sqlc.ListTestHealthLabelRunsRow{
			SummaryID: 7, StartedAt: ts("2026-11-20T10:05:00Z"), OverallStatus: "FLAKY",
			HasAttempt: true, Shard: shard, Attempt: attempt, AttemptStart: ts(start),
			Status: status, ExitCode: exit, DurationMs: ms,
		}
	}
	r := testRun([]sqlc.ListTestHealthLabelRunsRow{
		row(0, 1, "2026-11-20T10:00:00Z", "TIMEOUT", 142, 300_000),
		row(0, 2, "2026-11-20T10:06:00Z", "PASSED", 0, 40_000),
		row(1, 1, "2026-11-20T10:01:00Z", "PASSED", 0, 55_000),
	})
	// Starts at its first attempt; lasts as long as its longest last
	// attempt, without the timed-out retry.
	require.Equal(t, ts("2026-11-20T10:00:00Z").Time, r.StartedAt)
	require.EqualValues(t, 55_000, r.DurationMs)
	require.Equal(t, model.TestRunOutcomePassedAfterCrash, r.Outcome)
	require.Len(t, r.Attempts, 3)

	// A run without attempts is a single row without an attempt.
	notRun := testRun([]sqlc.ListTestHealthLabelRunsRow{{
		SummaryID: 8, StartedAt: ts("2026-11-20T11:00:00Z"), OverallStatus: "FAILED_TO_BUILD",
	}})
	require.Empty(t, notRun.Attempts)
	require.Equal(t, model.TestRunOutcomeNotRun, notRun.Outcome)
	require.Zero(t, notRun.DurationMs)
}
