package testhealth

import (
	"context"

	"github.com/buildbarn/bb-portal/internal/database/sqlc"
	"github.com/buildbarn/bb-portal/internal/graphql/model"
	"github.com/buildbarn/bb-portal/internal/testhealth/store"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	// MaxRuns caps the runs of targetHealth. More are not readable as
	// individual points in a chart anyway.
	MaxRuns = 2000
	// maxRunInvocations caps the invocations of a label whose source is
	// determined for targetHealth.
	maxRunInvocations = 5000
)

// runsResult is what runs returns for targetHealth.
type runsResult struct {
	runs      []*model.TestRun
	truncated bool
	cached    int
}

// runs returns the most recent runs of a label in the window that ran in
// invocations of the source and were not fully cached, whether there were
// more, and the number of fully cached runs. The source of each invocation
// is determined by the classifier, as in the analyzer, and only scanned
// invocations are considered, so that the runs match the rollups.
func (s *Service) runs(ctx context.Context, names []string, w window, source, label string) (runsResult, error) {
	result := runsResult{runs: []*model.TestRun{}}
	invocations, err := s.db.Sqlc().ListTestHealthLabelInvocations(ctx, sqlc.ListTestHealthLabelInvocationsParams{
		FromTime:      pgtype.Timestamptz{Time: w.from, Valid: true},
		ToTime:        pgtype.Timestamptz{Time: w.to.AddDate(0, 0, 1), Valid: true},
		Label:         label,
		InstanceNames: names,
		Lim:           maxRunInvocations + 1,
	})
	if err != nil {
		return runsResult{}, util.StatusWrap(err, "Failed to list test health invocations of label")
	}
	if len(invocations) > maxRunInvocations {
		invocations = invocations[:maxRunInvocations]
		result.truncated = true
	}
	var ids []int64
	for _, inv := range invocations {
		got, ok := s.cfg.Classifier.Source(sqlc.GetInvocationSourceInputsRow{
			Username:       inv.Username,
			Hostname:       inv.Hostname,
			InvocationTags: inv.InvocationTags,
			BuildTags:      inv.BuildTags,
			CommandLine:    inv.CommandLine,
		})
		if ok && got == source {
			ids = append(ids, inv.ID)
		}
	}
	if len(ids) == 0 {
		return result, nil
	}
	rows, err := s.db.Sqlc().ListTestHealthLabelRuns(ctx, sqlc.ListTestHealthLabelRunsParams{
		InvocationIds: ids,
		Label:         label,
		InstanceNames: names,
		Lim:           MaxRuns + 1,
	})
	if err != nil {
		return runsResult{}, util.StatusWrap(err, "Failed to list test health runs of label")
	}
	cached, err := s.db.Sqlc().CountTestHealthLabelCachedRuns(ctx, sqlc.CountTestHealthLabelCachedRunsParams{
		InvocationIds: ids,
		Label:         label,
		InstanceNames: names,
	})
	if err != nil {
		return runsResult{}, util.StatusWrap(err, "Failed to count cached test health runs of label")
	}
	result.cached = int(cached)
	for len(rows) > 0 {
		n := 1
		for n < len(rows) && rows[n].SummaryID == rows[0].SummaryID {
			n++
		}
		if len(result.runs) == MaxRuns {
			result.truncated = true
			break
		}
		result.runs = append(result.runs, testRun(rows[:n]))
		rows = rows[n:]
	}
	return result, nil
}

// testRun builds a run from its rows, which share a summary and are
// ordered by shard, run and attempt.
func testRun(rows []sqlc.ListTestHealthLabelRunsRow) *model.TestRun {
	r := &model.TestRun{
		InvocationID: uuid.UUID(rows[0].InvocationID.Bytes).String(),
		StartedAt:    rows[0].StartedAt.Time,
		Attempts:     []*model.TestRunAttempt{},
	}
	for _, row := range rows {
		if !row.HasAttempt {
			continue
		}
		if row.AttemptStart.Time.Before(r.StartedAt) {
			r.StartedAt = row.AttemptStart.Time
		}
		r.Attempts = append(r.Attempts, &model.TestRunAttempt{
			Shard:      int(row.Shard),
			Run:        int(row.Run),
			Attempt:    int(row.Attempt),
			Status:     row.Status,
			ExitCode:   int(row.ExitCode),
			DurationMs: float64(row.DurationMs),
		})
	}
	for _, a := range lastAttempts(r.Attempts) {
		r.DurationMs = max(r.DurationMs, a.DurationMs)
	}
	r.Outcome = runOutcome(rows[0].OverallStatus, r.Attempts)
	return r
}

// lastAttempts returns the last attempt of each shard and repeat, given
// attempts ordered by shard, run and attempt.
func lastAttempts(attempts []*model.TestRunAttempt) []*model.TestRunAttempt {
	var last []*model.TestRunAttempt
	for i, a := range attempts {
		if i+1 == len(attempts) || attempts[i+1].Shard != a.Shard || attempts[i+1].Run != a.Run {
			last = append(last, a)
		}
	}
	return last
}

func crashed(a *model.TestRunAttempt) bool {
	return store.AttemptCrashed(sqlc.ListInvocationTestAttemptsRow{Status: a.Status, ExitCode: int32(a.ExitCode)})
}

// runOutcome classifies a run by the overall status Bazel reported and its
// uncached attempts. As in store.AttemptCrashed, a crash is judged by the
// result of an attempt alone; crash markers in logs are not known per run.
func runOutcome(overallStatus string, attempts []*model.TestRunAttempt) model.TestRunOutcome {
	if len(attempts) == 0 {
		return model.TestRunOutcomeNotRun
	}
	switch overallStatus {
	case "PASSED", "FLAKY":
		outcome := model.TestRunOutcomePassed
		for _, a := range attempts {
			if a.Status == "PASSED" {
				continue
			}
			if crashed(a) {
				return model.TestRunOutcomePassedAfterCrash
			}
			outcome = model.TestRunOutcomePassedOnRetry
		}
		return outcome
	case "FAILED", "TIMEOUT":
		outcome := model.TestRunOutcomeFailed
		for _, a := range lastAttempts(attempts) {
			if a.Status == "TIMEOUT" {
				return model.TestRunOutcomeTimedOut
			}
			if crashed(a) {
				outcome = model.TestRunOutcomeCrashed
			}
		}
		return outcome
	default:
		// NO_STATUS, INCOMPLETE, REMOTE_FAILURE, FAILED_TO_BUILD and
		// TOOL_HALTED_BEFORE_TESTING.
		return model.TestRunOutcomeNotRun
	}
}
