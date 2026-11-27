// Package testinsights serves the tests of an invocation together with the
// recent history of the same targets.
package testinsights

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/buildbarn/bb-portal/ent/gen/ent/bazelinvocation"
	"github.com/buildbarn/bb-portal/ent/gen/ent/target"
	"github.com/buildbarn/bb-portal/internal/database"
	"github.com/buildbarn/bb-portal/internal/database/sqlc"
	"github.com/buildbarn/bb-portal/internal/graphql/helpers"
	"github.com/buildbarn/bb-portal/internal/graphql/model"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/sync/singleflight"
)

const (
	// BaselineRuns is the number of most recent earlier uncached runs a
	// baseline is computed from. The API returns baselines with any number
	// of runs; the minimum a baseline needs before it is used to judge a
	// test is MIN_BASELINE_RUNS in
	// frontend/src/components/TestInsights/constants.ts.
	BaselineRuns = 20
	// HistoryWindow is how far before the start of an invocation (or
	// before now, without an invocation) history is looked up.
	HistoryWindow = 7 * 24 * time.Hour
	// HistoryLimit is the default maximum number of runs returned by
	// History.
	HistoryLimit = 500
	// ShardHistoryLimit caps the number of attempts returned by
	// ShardHistory, newest first. It is a safeguard: a week of runs of a
	// target normally has far fewer attempts.
	ShardHistoryLimit = 20_000
)

// Service answers test insight queries. Visibility of invocations and
// targets is checked through ent, so that the instance name policies
// apply; the data itself is read with sqlc queries scoped to them.
type Service struct {
	db           database.Client
	historyLimit int32

	// baselines caches baselines per invocation database ID. Baselines
	// only look at earlier invocations, so they are reused once computed.
	// They can still drift: an earlier invocation that is still running
	// may record more runs, and cleanup may delete runs. That staleness is
	// accepted; it is bounded by the cache's eviction.
	baselines *baselineCache
	inflight  singleflight.Group
}

// NewService creates a Service reading from db.
func NewService(db database.Client) *Service {
	return &Service{
		db:           db,
		historyLimit: HistoryLimit,
		baselines:    newBaselineCache(baselineCacheBudget),
	}
}

// Overview returns the tests of an invocation, or nil if the invocation
// does not exist or is not visible.
func (s *Service) Overview(ctx context.Context, invocationID uuid.UUID) (*model.InvocationTestOverview, error) {
	inv, err := s.invocation(ctx, invocationID)
	if err != nil || inv == nil {
		return nil, err
	}
	rows, err := s.db.Sqlc().ListInvocationTests(ctx, inv.ID)
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to list tests of invocation")
	}
	tests := make([]*model.InvocationTestRow, 0, len(rows))
	for _, row := range rows {
		tests = append(tests, &model.InvocationTestRow{
			TestSummaryID:  helpers.GraphQLIDFromTypeAndID("TestSummary", row.TestSummaryID),
			TargetID:       helpers.GraphQLIDFromTypeAndID("Target", row.TargetID),
			Label:          row.Label,
			Status:         row.OverallStatus.String,
			DurationMs:     optionalInt(row.TotalRunDurationInMs),
			Cached:         row.Cached,
			ShardCount:     int(row.ShardCount.Int32),
			AttemptCount:   int(row.AttemptCount.Int32),
			FirstStartTime: optionalTime(row.FirstStartTime),
			LastStopTime:   optionalTime(row.LastStopTime),
			QueueMs:        optionalInt(row.QueueMs),
		})
	}
	return &model.InvocationTestOverview{
		InvocationID: invocationID,
		StartedAt:    optionalTime(inv.StartedAt),
		EndedAt:      optionalTime(inv.EndedAt),
		Complete:     isComplete(inv),
		Tests:        tests,
	}, nil
}

// Baselines returns a baseline for every test of an invocation, ordered by
// test summary ID, or none if the invocation does not exist or is not
// visible.
func (s *Service) Baselines(ctx context.Context, invocationID uuid.UUID) ([]*model.TestBaseline, error) {
	inv, err := s.invocation(ctx, invocationID)
	if err != nil {
		return nil, err
	}
	if inv == nil {
		return []*model.TestBaseline{}, nil
	}
	if entry, ok := s.baselines.get(inv.ID); ok {
		if entry.final {
			return entry.toModel(), nil
		}
		ids, err := s.db.Sqlc().ListInvocationTestSummaryIDs(ctx, inv.ID)
		if err != nil {
			return nil, util.StatusWrap(err, "Failed to list test summaries of invocation")
		}
		if entry.covers(ids) {
			if isComplete(inv) {
				// The invocation completed after the entry was computed and
				// the entry covers all of its tests: stop checking.
				final := *entry
				final.final = true
				s.baselines.add(inv.ID, &final)
			}
			return entry.toModel(), nil
		}
	}
	// Concurrent requests for the same invocation share one computation.
	// It is not canceled with the request that started it, as its result
	// is cached for the others. A request joining a computation that
	// started before its invocation recorded more tests gets a result
	// without them; the next request recomputes.
	computed, err, _ := s.inflight.Do(strconv.FormatInt(inv.ID, 10), func() (any, error) {
		return s.computeBaselines(context.WithoutCancel(ctx), inv)
	})
	if err != nil {
		return nil, err
	}
	return computed.(*baselineEntry).toModel(), nil
}

// computeBaselines computes the baselines of all tests of an invocation
// and caches them. The result covers every current test summary, so it
// replaces any earlier entry.
func (s *Service) computeBaselines(ctx context.Context, inv *sqlc.GetInvocationForTestsRow) (*baselineEntry, error) {
	rows, err := s.listBaselines(ctx, inv)
	if err != nil {
		return nil, err
	}
	entry, err := newBaselineEntry(rows, isComplete(inv))
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to decode test baselines")
	}
	s.baselines.add(inv.ID, entry)
	return entry, nil
}

// listBaselines runs ListInvocationTestBaselines with custom plans forced.
// The pgx driver caches prepared statements per connection, and after five
// executions PostgreSQL may switch a prepared statement to a generic plan.
// For this query the generic plan cannot use the invocation's actual
// targets and time window, and took ~14 s instead of ~2.5 s on a
// production-sized dataset. SET LOCAL limits the setting to this
// transaction, so the pooled connection is left unchanged.
func (s *Service) listBaselines(ctx context.Context, inv *sqlc.GetInvocationForTestsRow) ([]sqlc.ListInvocationTestBaselinesRow, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := tx.Sqlc().SetPlanCacheModeForceCustomPlan(ctx); err != nil {
		return nil, util.StatusWrap(err, "Failed to force custom plans")
	}
	end := referenceTime(inv)
	rows, err := tx.Sqlc().ListInvocationTestBaselines(ctx, sqlc.ListInvocationTestBaselinesParams{
		BazelInvocationID: inv.ID,
		StartedAt:         timestamptz(end),
		WindowStart:       timestamptz(end.Add(-HistoryWindow)),
		BaselineRuns:      BaselineRuns,
	})
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to compute test baselines")
	}
	return rows, nil
}

// History returns the runs of a target, newest first, from HistoryWindow
// before the start of the invocation until now. Without an invocation the
// window starts HistoryWindow before now.
func (s *Service) History(ctx context.Context, targetDBID int64, invocationID *uuid.UUID) ([]*model.TestRunPoint, error) {
	since, ok, err := s.historySince(ctx, targetDBID, invocationID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []*model.TestRunPoint{}, nil
	}
	rows, err := s.db.Sqlc().ListTestTargetHistory(ctx, sqlc.ListTestTargetHistoryParams{
		TargetID: targetDBID,
		Since:    timestamptz(since),
		Lim:      s.historyLimit,
	})
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to list test target history")
	}
	points := make([]*model.TestRunPoint, 0, len(rows))
	for _, row := range rows {
		point := &model.TestRunPoint{
			InvocationID:  uuid.UUID(row.InvocationID.Bytes),
			TestSummaryID: helpers.GraphQLIDFromTypeAndID("TestSummary", row.TestSummaryID),
			StartedAt:     row.StartedAt.Time,
			Status:        row.OverallStatus.String,
			DurationMs:    optionalInt(row.TotalRunDurationInMs),
			Cached:        row.Cached,
			ShardCount:    int(row.ShardCount.Int32),
			AttemptCount:  int(row.AttemptCount.Int32),
		}
		if row.Username.Valid {
			point.Username = &row.Username.String
		}
		points = append(points, point)
	}
	return points, nil
}

// ShardHistory returns the attempts of the uncached runs of a target over
// the same window as History.
func (s *Service) ShardHistory(ctx context.Context, targetDBID int64, invocationID *uuid.UUID) ([]*model.ShardPoint, error) {
	since, ok, err := s.historySince(ctx, targetDBID, invocationID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []*model.ShardPoint{}, nil
	}
	rows, err := s.db.Sqlc().ListTestShardHistory(ctx, sqlc.ListTestShardHistoryParams{
		TargetID: targetDBID,
		Since:    timestamptz(since),
		Lim:      ShardHistoryLimit,
	})
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to list test shard history")
	}
	points := make([]*model.ShardPoint, 0, len(rows))
	for _, row := range rows {
		points = append(points, &model.ShardPoint{
			Shard:      int(row.Shard),
			Attempt:    int(row.Attempt),
			Status:     row.Status.String,
			DurationMs: int(row.TestAttemptDurationInMs.Int64),
		})
	}
	return points, nil
}

// historySince returns the start of the history window, and false if the
// target, or the invocation when given, does not exist or is not visible.
func (s *Service) historySince(ctx context.Context, targetDBID int64, invocationID *uuid.UUID) (time.Time, bool, error) {
	reference := time.Now()
	if invocationID != nil {
		inv, err := s.invocation(ctx, *invocationID)
		if err != nil || inv == nil {
			return time.Time{}, false, err
		}
		reference = referenceTime(inv)
	}
	visible, err := s.db.Ent().Target.Query().Where(target.ID(targetDBID)).Exist(ctx)
	if err != nil {
		return time.Time{}, false, util.StatusWrap(err, "Failed to look up target")
	}
	if !visible {
		return time.Time{}, false, nil
	}
	return reference.Add(-HistoryWindow), true, nil
}

// invocation looks up an invocation, returning nil if it does not exist or
// is not visible.
func (s *Service) invocation(ctx context.Context, invocationID uuid.UUID) (*sqlc.GetInvocationForTestsRow, error) {
	// The ent query applies the instance name policy.
	visible, err := s.db.Ent().BazelInvocation.Query().
		Where(bazelinvocation.InvocationID(invocationID)).
		Exist(ctx)
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to look up invocation")
	}
	if !visible {
		return nil, nil
	}
	row, err := s.db.Sqlc().GetInvocationForTests(ctx, pgtype.UUID{Bytes: invocationID, Valid: true})
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to look up invocation")
	}
	return &row, nil
}

func isComplete(inv *sqlc.GetInvocationForTestsRow) bool {
	return inv.ExitCodeName.String != "" || inv.BepCompleted
}

// referenceTime is the time history is looked up from: the start of the
// invocation, or now if it has not been recorded.
func referenceTime(inv *sqlc.GetInvocationForTestsRow) time.Time {
	if inv.StartedAt.Valid {
		return inv.StartedAt.Time
	}
	return time.Now()
}

func timestamptz(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t, Valid: true}
}

func optionalInt(v pgtype.Int8) *int {
	if !v.Valid {
		return nil
	}
	i := int(v.Int64)
	return &i
}

func optionalTime(v pgtype.Timestamptz) *time.Time {
	if !v.Valid {
		return nil
	}
	return &v.Time
}
