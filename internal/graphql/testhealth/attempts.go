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
	// MaxAttempts caps the attempts of targetHealth. More are not
	// readable as individual points in a chart anyway.
	MaxAttempts = 2000
	// maxAttemptInvocations caps the invocations of a label whose source
	// is determined for targetHealth.
	maxAttemptInvocations = 5000
)

// attempts returns the most recent uncached attempts of a label in the
// window that ran in invocations of the source, and whether there were
// more. The source of each invocation is determined by the classifier, as
// in the analyzer, and only scanned invocations are considered, so that
// the attempts match the rollups.
func (s *Service) attempts(ctx context.Context, names []string, w window, source, label string) ([]*model.TestAttempt, bool, error) {
	invocations, err := s.db.Sqlc().ListTestHealthLabelInvocations(ctx, sqlc.ListTestHealthLabelInvocationsParams{
		FromTime:      pgtype.Timestamptz{Time: w.from, Valid: true},
		ToTime:        pgtype.Timestamptz{Time: w.to.AddDate(0, 0, 1), Valid: true},
		Label:         label,
		InstanceNames: names,
		Lim:           maxAttemptInvocations + 1,
	})
	if err != nil {
		return nil, false, util.StatusWrap(err, "Failed to list test health invocations of label")
	}
	truncated := len(invocations) > maxAttemptInvocations
	if truncated {
		invocations = invocations[:maxAttemptInvocations]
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
	result := []*model.TestAttempt{}
	if len(ids) == 0 {
		return result, truncated, nil
	}
	rows, err := s.db.Sqlc().ListTestHealthLabelAttempts(ctx, sqlc.ListTestHealthLabelAttemptsParams{
		InvocationIds: ids,
		Label:         label,
		InstanceNames: names,
		Lim:           MaxAttempts + 1,
	})
	if err != nil {
		return nil, false, util.StatusWrap(err, "Failed to list test health attempts of label")
	}
	if len(rows) > MaxAttempts {
		rows = rows[:MaxAttempts]
		truncated = true
	}
	for _, row := range rows {
		result = append(result, &model.TestAttempt{
			InvocationID: uuid.UUID(row.InvocationID.Bytes).String(),
			StartedAt:    row.StartedAt.Time,
			DurationMs:   float64(row.DurationMs),
			Outcome:      attemptOutcome(row),
		})
	}
	return result, truncated, nil
}

// attemptOutcome classifies an attempt. A crash is judged by the result of
// the attempt alone, as in store.AttemptCrashed; crash markers in logs are
// not known per attempt.
func attemptOutcome(row sqlc.ListTestHealthLabelAttemptsRow) model.TestAttemptOutcome {
	switch {
	case row.Status == "PASSED":
		return model.TestAttemptOutcomePassed
	case store.AttemptCrashed(sqlc.ListInvocationTestAttemptsRow{Status: row.Status, ExitCode: row.ExitCode}):
		return model.TestAttemptOutcomeCrashed
	case row.OverallStatus == "PASSED" || row.OverallStatus == "FLAKY":
		return model.TestAttemptOutcomeFlaky
	default:
		return model.TestAttemptOutcomeFailed
	}
}
