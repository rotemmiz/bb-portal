package store_test

import (
	"testing"

	"github.com/buildbarn/bb-portal/internal/database/sqlc"
	"github.com/buildbarn/bb-portal/internal/testhealth/extract"
	"github.com/buildbarn/bb-portal/internal/testhealth/store"
	"github.com/stretchr/testify/require"
)

type attempt = sqlc.ListInvocationTestAttemptsRow

func TestRollupCountsUncachedOnly(t *testing.T) {
	rollups := store.BuildRollups([]attempt{
		{Label: "//a:t", InstanceName: "i", SummaryID: 1, OverallStatus: "PASSED", Status: "PASSED", DurationMs: 1000},
		{Label: "//a:t", InstanceName: "i", SummaryID: 2, OverallStatus: "PASSED", Status: "PASSED", DurationMs: 3000, Cached: true},
		{Label: "//b:t", InstanceName: "i", SummaryID: 3, OverallStatus: "PASSED", Status: "PASSED", Cached: true},
	})
	require.Len(t, rollups, 1)
	r := rollups["//a:t"]
	require.Equal(t, "i", r.InstanceName)
	require.EqualValues(t, 1, r.Runs)
	require.EqualValues(t, 1, r.Passed)
	require.EqualValues(t, 1000, r.DurationSumMs)
	var total int32
	for _, c := range r.Hist {
		total += c
	}
	require.EqualValues(t, 1, total)
}

func TestSummariesCountOnce(t *testing.T) {
	// A flaky summary with three attempts is one flaky summary, three runs.
	rollups := store.BuildRollups([]attempt{
		{Label: "//a:t", InstanceName: "i", SummaryID: 1, OverallStatus: "FLAKY", Status: "FAILED", ExitCode: 1},
		{Label: "//a:t", InstanceName: "i", SummaryID: 1, OverallStatus: "FLAKY", Status: "FAILED", ExitCode: 1},
		{Label: "//a:t", InstanceName: "i", SummaryID: 1, OverallStatus: "FLAKY", Status: "PASSED"},
	})
	r := rollups["//a:t"]
	require.EqualValues(t, 3, r.Runs)
	require.EqualValues(t, 1, r.Flaky)
	require.EqualValues(t, 0, r.Passed)
	require.EqualValues(t, 0, r.Failed)
}

func TestCrashDefinition(t *testing.T) {
	cases := []struct {
		status   string
		exit     int32
		crash    bool
		timeouts int32
	}{
		{"PASSED", 0, false, 0},
		{"FAILED", 1, false, 0},
		{"FAILED", 142, true, 0},
		{"FAILED", -1, true, 0},
		{"FAILED", 2, true, 0},
		{"TIMEOUT", 0, true, 1},
		{"TIMEOUT", 1, true, 1},
	}
	for _, tc := range cases {
		a := attempt{Label: "//a:t", InstanceName: "i", SummaryID: 1, Status: tc.status, ExitCode: tc.exit}
		require.Equal(t, tc.crash, store.AttemptCrashed(a), "%s/%d", tc.status, tc.exit)
		r := store.BuildRollups([]attempt{a})["//a:t"]
		want := int32(0)
		if tc.crash {
			want = 1
		}
		require.Equal(t, want, r.Crashes, "%s/%d", tc.status, tc.exit)
		require.Equal(t, tc.timeouts, r.Timeouts, "%s/%d", tc.status, tc.exit)
	}
}

func TestAddLog(t *testing.T) {
	clean := attempt{Label: "//a:t", InstanceName: "i", SummaryID: 1, Status: "FAILED", ExitCode: 1}
	crashed := attempt{Label: "//a:t", InstanceName: "i", SummaryID: 2, Status: "FAILED", ExitCode: 139}
	passed := attempt{Label: "//a:t", InstanceName: "i", SummaryID: 3, Status: "PASSED"}
	r := store.BuildRollups([]attempt{clean, crashed, passed})["//a:t"]
	require.EqualValues(t, 1, r.Crashes)

	// A crash marker in the log of a clean attempt adds a crash; one in the
	// log of an attempt that already crashed does not.
	r.AddLog(clean, extract.Result{Crash: true, ErrorLines: 2, Exceptions: 1})
	r.AddLog(crashed, extract.Result{Crash: true, ErrorLines: 3})
	r.AddLog(clean, extract.Result{})
	// A passed attempt did not crash, whatever its log says (for example
	// an OutOfMemoryError the test survived).
	r.AddLog(passed, extract.Result{Crash: true})
	require.EqualValues(t, 2, r.Crashes)
	require.EqualValues(t, 4, r.LogsScanned)
	require.EqualValues(t, 5, r.ErrorLines)
	require.EqualValues(t, 1, r.Exceptions)
}

func TestFlakyWithinSource(t *testing.T) {
	derivedFlaky := func(r *store.LabelRollup) bool {
		return r.Flaky > 0 || (r.Passed > 0 && r.Failed > 0)
	}
	pass := attempt{Label: "//a:t", InstanceName: "i", SummaryID: 1, OverallStatus: "PASSED", Status: "PASSED"}
	fail := attempt{Label: "//a:t", InstanceName: "i", SummaryID: 2, OverallStatus: "FAILED", Status: "FAILED", ExitCode: 1}

	// Pass in source A and fail in source B: neither source is flaky.
	a := store.BuildRollups([]attempt{pass})["//a:t"]
	b := store.BuildRollups([]attempt{fail})["//a:t"]
	require.False(t, derivedFlaky(a))
	require.False(t, derivedFlaky(b))

	// Pass and fail within A: A is flaky.
	both := store.BuildRollups([]attempt{pass, fail})["//a:t"]
	require.True(t, derivedFlaky(both))
}

func TestTimedOutSummaryCountsAsFailed(t *testing.T) {
	// A pass and a timeout of one label on one day make it flaky, like a
	// pass and a failure: the timeout counts with the failures.
	rollups := store.BuildRollups([]attempt{
		{Label: "//a:t", InstanceName: "i", SummaryID: 1, OverallStatus: "PASSED", Status: "PASSED"},
		{Label: "//a:t", InstanceName: "i", SummaryID: 2, OverallStatus: "TIMEOUT", Status: "TIMEOUT", ExitCode: 142},
	})
	r := rollups["//a:t"]
	require.EqualValues(t, 1, r.Passed)
	require.EqualValues(t, 1, r.Failed)
	require.EqualValues(t, 1, r.Timeouts)
}
