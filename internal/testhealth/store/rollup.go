package store

import (
	"github.com/buildbarn/bb-portal/internal/database/sqlc"
	"github.com/buildbarn/bb-portal/internal/testhealth/extract"
)

// LabelRollup is what one invocation contributes to the daily rollup of one
// test label. Passed, Failed and Flaky count uncached test summaries by
// overall status, where TIMEOUT counts as failed; Runs counts uncached
// attempts. Whether a label-day is flaky is derived at read time (Flaky > 0,
// or both Passed > 0 and Failed > 0 within one source).
type LabelRollup struct {
	InstanceName, Label                            string
	Runs, Passed, Failed, Flaky, Timeouts, Crashes int32
	DurationSumMs                                  int64
	Hist                                           Histogram
	LogsScanned, ErrorLines, Exceptions            int32
}

// AttemptCrashed reports whether an attempt counts as a crash judging by
// its result alone: it timed out, or its exit code is neither 0 nor 1.
func AttemptCrashed(a sqlc.ListInvocationTestAttemptsRow) bool {
	return a.Status == "TIMEOUT" || (a.ExitCode != 0 && a.ExitCode != 1)
}

// BuildRollups builds the per-label rollups (keyed by label) of the uncached
// attempts of an invocation. Cached attempts are ignored; labels without
// uncached attempts get no rollup. A summary is counted once, if any of its
// attempts is uncached.
func BuildRollups(attempts []sqlc.ListInvocationTestAttemptsRow) map[string]*LabelRollup {
	rollups := map[string]*LabelRollup{}
	seen := map[int64]bool{}
	for _, a := range attempts {
		if a.Cached {
			continue
		}
		r := rollups[a.Label]
		if r == nil {
			r = &LabelRollup{InstanceName: a.InstanceName, Label: a.Label}
			rollups[a.Label] = r
		}
		r.Runs++
		r.DurationSumMs += a.DurationMs
		r.Hist.Add(a.DurationMs)
		if a.Status == "TIMEOUT" {
			r.Timeouts++
		}
		if AttemptCrashed(a) {
			r.Crashes++
		}
		if !seen[a.SummaryID] {
			seen[a.SummaryID] = true
			switch a.OverallStatus {
			case "PASSED":
				r.Passed++
			case "FAILED", "TIMEOUT":
				// A pass and a timeout on one day is as flaky as
				// a pass and a failure.
				r.Failed++
			case "FLAKY":
				r.Flaky++
			}
		}
	}
	return rollups
}

// AddLog records the scan of the log of attempt a, which must be one of the
// attempts BuildRollups was called with. It counts the log and its error
// lines and exceptions, and counts a crash if the log has a crash marker,
// the attempt did not pass and it was not already a crash by AttemptCrashed.
// A passed attempt survived whatever its log reports. Call it once per
// scanned attempt.
func (r *LabelRollup) AddLog(a sqlc.ListInvocationTestAttemptsRow, res extract.Result) {
	r.LogsScanned++
	r.ErrorLines += int32(res.ErrorLines)
	r.Exceptions += int32(res.Exceptions)
	if res.Crash && a.Status != "PASSED" && !AttemptCrashed(a) {
		r.Crashes++
	}
}
