package testinsights

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/buildbarn/bb-portal/ent/gen/ent"
	"github.com/buildbarn/bb-portal/internal/database"
	"github.com/buildbarn/bb-portal/internal/database/dbauthservice"
	"github.com/buildbarn/bb-portal/internal/database/embedded"
	"github.com/buildbarn/bb-portal/internal/graphql/helpers"
	"github.com/buildbarn/bb-portal/internal/graphql/model"
	"github.com/buildbarn/bb-portal/test/testutils"
	"github.com/buildbarn/bb-storage/pkg/auth"
	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/digest"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	// Needed to avoid cyclic dependencies in ent (https://entgo.io/docs/privacy#privacy-policy-registration)
	_ "github.com/buildbarn/bb-portal/ent/gen/ent/runtime"
)

var dbProvider *embedded.DatabaseProvider

func TestMain(m *testing.M) {
	var err error
	dbProvider, err = embedded.NewDatabaseProvider(os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Could not start embedded DB: %v\n", err)
		os.Exit(1)
	}
	code := m.Run()
	dbProvider.Cleanup()
	os.Exit(code)
}

// fixture holds a target T with five earlier uncached runs (10s to 50s,
// one of them flaky), one earlier fully cached run (1s) and one later run
// (999s), and the subject invocation with T (PASSED, 90s) and a target U
// whose summary has no status yet.
type fixture struct {
	db           database.Client
	instanceName *ent.InstanceName
	subject      *ent.BazelInvocation
	targetT      *ent.Target
	targetU      *ent.Target
	summaryT     *ent.TestSummary
	summaryU     *ent.TestSummary
	later        *ent.BazelInvocation
}

type run struct {
	status     string
	durationMs int64
	cached     bool
}

func adminContext() context.Context {
	return dbauthservice.NewContextWithDbAuthServiceBypass(context.Background())
}

func newFixture(t *testing.T, complete bool) *fixture {
	ctx := adminContext()
	db := testutils.SetupTestDB(t, dbProvider)
	client := db.Ent()
	f := &fixture{db: db}
	f.instanceName = testutils.CreateInstanceName(ctx, t, client, "instance")
	f.targetT = f.createTarget(ctx, t, "//pkg:t_test")
	f.targetU = f.createTarget(ctx, t, "//pkg:u_test")

	base := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	for i, r := range []run{
		{"PASSED", 10000, false},
		{"PASSED", 20000, false},
		{"FLAKY", 30000, false},
		{"PASSED", 40000, false},
		{"PASSED", 50000, false},
	} {
		inv := f.createInvocation(ctx, t, base.Add(time.Duration(i-6)*time.Hour), true)
		f.createSummary(ctx, t, inv, f.targetT, r)
	}
	cachedInv := f.createInvocation(ctx, t, base.Add(-30*time.Minute), true)
	f.createSummary(ctx, t, cachedInv, f.targetT, run{"PASSED", 1000, true})
	f.later = f.createInvocation(ctx, t, base.Add(time.Hour), true)
	f.createSummary(ctx, t, f.later, f.targetT, run{"PASSED", 999000, false})

	f.subject = f.createInvocation(ctx, t, base, complete)
	f.summaryT = f.createSummary(ctx, t, f.subject, f.targetT, run{"PASSED", 90000, false})
	itU := client.InvocationTarget.Create().
		SetBazelInvocation(f.subject).
		SetTarget(f.targetU).
		SetAbortReason("NONE").
		SaveX(ctx)
	f.summaryU = client.TestSummary.Create().SetInvocationTarget(itU).SaveX(ctx)
	return f
}

func (f *fixture) createTarget(ctx context.Context, t *testing.T, label string) *ent.Target {
	return f.createTargetIn(ctx, t, f.instanceName, label)
}

func (f *fixture) createTargetIn(ctx context.Context, t *testing.T, instanceName *ent.InstanceName, label string) *ent.Target {
	target, err := f.db.Ent().Target.Create().
		SetLabel(label).
		SetAspect("").
		SetTargetKind("go_test rule").
		SetInstanceName(instanceName).
		Save(ctx)
	require.NoError(t, err)
	return target
}

func (f *fixture) createInvocation(ctx context.Context, t *testing.T, startedAt time.Time, complete bool) *ent.BazelInvocation {
	return f.createInvocationIn(ctx, t, f.instanceName, startedAt, complete)
}

func (f *fixture) createInvocationIn(ctx context.Context, t *testing.T, instanceName *ent.InstanceName, startedAt time.Time, complete bool) *ent.BazelInvocation {
	create := testutils.StartCreateInvocation(f.db.Ent(), instanceName).
		SetStartedAt(startedAt).
		SetUsername("user")
	if complete {
		create.SetExitCodeName("SUCCESS").SetBepCompleted(true)
	}
	inv, err := create.Save(ctx)
	require.NoError(t, err)
	return inv
}

func (f *fixture) createSummary(ctx context.Context, t *testing.T, inv *ent.BazelInvocation, target *ent.Target, r run) *ent.TestSummary {
	client := f.db.Ent()
	it, err := client.InvocationTarget.Create().
		SetBazelInvocation(inv).
		SetTarget(target).
		SetAbortReason("NONE").
		Save(ctx)
	require.NoError(t, err)
	numCached := int32(0)
	if r.cached {
		numCached = 1
	}
	summary, err := client.TestSummary.Create().
		SetInvocationTarget(it).
		SetOverallStatus(r.status).
		SetTotalRunDurationInMs(r.durationMs).
		SetTotalRunCount(1).
		SetTotalNumCached(numCached).
		SetShardCount(1).
		SetAttemptCount(1).
		Save(ctx)
	require.NoError(t, err)
	_, err = client.TestResult.Create().
		SetTestSummary(summary).
		SetRun(1).
		SetShard(1).
		SetAttempt(1).
		SetStatus(r.status).
		SetTestAttemptDurationInMs(r.durationMs).
		Save(ctx)
	require.NoError(t, err)
	return summary
}

func testSummaryID(summary *ent.TestSummary) string {
	return helpers.GraphQLIDFromTypeAndID("TestSummary", summary.ID)
}

func baselineFor(t *testing.T, baselines []*model.TestBaseline, summary *ent.TestSummary) *model.TestBaseline {
	for _, b := range baselines {
		if b.TestSummaryID == testSummaryID(summary) {
			return b
		}
	}
	require.Failf(t, "baseline not found", "test summary %d", summary.ID)
	return nil
}

func TestOverviewRowsAndCachedFlag(t *testing.T) {
	f := newFixture(t, true)
	overview, err := NewService(f.db).Overview(adminContext(), f.subject.InvocationID)
	require.NoError(t, err)
	require.NotNil(t, overview)
	require.Equal(t, f.subject.InvocationID, overview.InvocationID)
	require.True(t, overview.Complete)
	require.Len(t, overview.Tests, 2)

	byLabel := map[string]*model.InvocationTestRow{}
	for _, row := range overview.Tests {
		byLabel[row.Label] = row
	}
	rowT := byLabel["//pkg:t_test"]
	require.NotNil(t, rowT)
	require.Equal(t, testSummaryID(f.summaryT), rowT.TestSummaryID)
	require.Equal(t, helpers.GraphQLIDFromTypeAndID("Target", f.targetT.ID), rowT.TargetID)
	require.Equal(t, "PASSED", rowT.Status)
	require.Equal(t, 90000, *rowT.DurationMs)
	require.False(t, rowT.Cached)
	require.Equal(t, 1, rowT.ShardCount)

	rowU := byLabel["//pkg:u_test"]
	require.NotNil(t, rowU)
	require.Equal(t, "", rowU.Status)
	require.Nil(t, rowU.DurationMs)
	require.False(t, rowU.Cached)
}

func TestOverviewIncompleteInvocation(t *testing.T) {
	f := newFixture(t, false)
	overview, err := NewService(f.db).Overview(adminContext(), f.subject.InvocationID)
	require.NoError(t, err)
	require.False(t, overview.Complete)
}

func TestBaselineUsesEarlierUncachedOnly(t *testing.T) {
	f := newFixture(t, true)
	baselines, err := NewService(f.db).Baselines(adminContext(), f.subject.InvocationID)
	require.NoError(t, err)
	require.Len(t, baselines, 2)

	b := baselineFor(t, baselines, f.summaryT)
	require.NotNil(t, b.MedianMs)
	require.Equal(t, 30000.0, *b.MedianMs)
	require.Equal(t, 5, b.RunCount)
	durations := make([]int, 0, len(b.Recent))
	for _, r := range b.Recent {
		durations = append(durations, r.DurationMs)
	}
	require.Equal(t, []int{10000, 20000, 30000, 40000, 50000}, durations)
	require.Equal(t, "FLAKY", b.Recent[2].Status)
}

func TestBaselineEmptyForUnknownTarget(t *testing.T) {
	f := newFixture(t, true)
	baselines, err := NewService(f.db).Baselines(adminContext(), f.subject.InvocationID)
	require.NoError(t, err)
	b := baselineFor(t, baselines, f.summaryU)
	require.Equal(t, 0, b.RunCount)
	require.Nil(t, b.MedianMs)
	require.Empty(t, b.Recent)
}

func TestBaselinesRecomputedForNewTestsOfRunningInvocation(t *testing.T) {
	f := newFixture(t, false)
	s := NewService(f.db)
	ctx := adminContext()
	baselines, err := s.Baselines(ctx, f.subject.InvocationID)
	require.NoError(t, err)
	require.Len(t, baselines, 2)

	targetV := f.createTarget(ctx, t, "//pkg:v_test")
	summaryV := f.createSummary(ctx, t, f.subject, targetV, run{"PASSED", 5000, false})
	baselines, err = s.Baselines(ctx, f.subject.InvocationID)
	require.NoError(t, err)
	require.Len(t, baselines, 3)
	require.Equal(t, 0, baselineFor(t, baselines, summaryV).RunCount)
	require.Equal(t, 5, baselineFor(t, baselines, f.summaryT).RunCount)

	// Served from the cache, in the same order as when computed.
	cached, err := s.Baselines(ctx, f.subject.InvocationID)
	require.NoError(t, err)
	require.Equal(t, baselines, cached)
	require.Equal(t, testSummaryID(f.summaryT), cached[0].TestSummaryID)
	require.Equal(t, testSummaryID(f.summaryU), cached[1].TestSummaryID)
	require.Equal(t, testSummaryID(summaryV), cached[2].TestSummaryID)
}

func TestBaselinesBecomeFinalOnceInvocationCompletes(t *testing.T) {
	f := newFixture(t, false)
	s := NewService(f.db)
	ctx := adminContext()
	_, err := s.Baselines(ctx, f.subject.InvocationID)
	require.NoError(t, err)
	entry, ok := s.baselines.get(f.subject.ID)
	require.True(t, ok)
	require.False(t, entry.final)

	f.db.Ent().BazelInvocation.UpdateOne(f.subject).
		SetExitCodeName("SUCCESS").
		SetBepCompleted(true).
		ExecX(ctx)
	baselines, err := s.Baselines(ctx, f.subject.InvocationID)
	require.NoError(t, err)
	require.Len(t, baselines, 2)
	entry, ok = s.baselines.get(f.subject.ID)
	require.True(t, ok)
	require.True(t, entry.final)
}

func TestBaselineCacheEvictsByWeight(t *testing.T) {
	entryWithTests := func(n int) *baselineEntry {
		return &baselineEntry{tests: make([]cachedBaseline, n)}
	}
	c := newBaselineCache(10)
	c.add(1, entryWithTests(4)) // weight 5
	c.add(2, entryWithTests(3)) // weight 4
	_, ok := c.get(1)           // 1 is now the most recently used
	require.True(t, ok)
	c.add(3, entryWithTests(0)) // weight 1, total 10
	require.Equal(t, 10, c.weight)

	c.add(4, entryWithTests(1)) // weight 2: evicts 2, the least recently used
	_, ok = c.get(2)
	require.False(t, ok)
	for _, key := range []int64{1, 3, 4} {
		_, ok = c.get(key)
		require.True(t, ok, key)
	}
	require.Equal(t, 8, c.weight)

	c.add(1, entryWithTests(0)) // replacing an entry releases its weight
	require.Equal(t, 4, c.weight)

	c.add(5, entryWithTests(10)) // larger than the budget: not cached
	_, ok = c.get(5)
	require.False(t, ok)
	require.Equal(t, 4, c.weight)
}

func TestBaselinesCachedForFinishedInvocation(t *testing.T) {
	f := newFixture(t, true)
	s := NewService(f.db)
	ctx := adminContext()
	baselines, err := s.Baselines(ctx, f.subject.InvocationID)
	require.NoError(t, err)
	require.Len(t, baselines, 2)

	// The baselines of a finished invocation are final, so a test summary
	// added afterwards is not looked up again.
	targetV := f.createTarget(ctx, t, "//pkg:v_test")
	f.createSummary(ctx, t, f.subject, targetV, run{"PASSED", 5000, false})
	baselines, err = s.Baselines(ctx, f.subject.InvocationID)
	require.NoError(t, err)
	require.Len(t, baselines, 2)
}

func TestUnknownInvocationReturnsNil(t *testing.T) {
	f := newFixture(t, true)
	s := NewService(f.db)
	ctx := adminContext()
	unknown := uuid.New()

	overview, err := s.Overview(ctx, unknown)
	require.NoError(t, err)
	require.Nil(t, overview)

	baselines, err := s.Baselines(ctx, unknown)
	require.NoError(t, err)
	require.Empty(t, baselines)

	history, err := s.History(ctx, f.targetT.ID, &unknown)
	require.NoError(t, err)
	require.Empty(t, history)

	shards, err := s.ShardHistory(ctx, f.targetT.ID, &unknown)
	require.NoError(t, err)
	require.Empty(t, shards)
}

func TestUnauthorizedInstanceNameIsHidden(t *testing.T) {
	f := newFixture(t, true)
	s := NewService(f.db)
	denyAll := auth.NewStaticAuthorizer(func(digest.InstanceName) bool { return false })
	authService := dbauthservice.NewDbAuthService(f.db.Ent(), clock.SystemClock, denyAll, 0)
	ctx := dbauthservice.NewContextWithDbAuthService(context.Background(), authService)

	overview, err := s.Overview(ctx, f.subject.InvocationID)
	require.NoError(t, err)
	require.Nil(t, overview)

	baselines, err := s.Baselines(ctx, f.subject.InvocationID)
	require.NoError(t, err)
	require.Empty(t, baselines)

	history, err := s.History(ctx, f.targetT.ID, &f.subject.InvocationID)
	require.NoError(t, err)
	require.Empty(t, history)

	shards, err := s.ShardHistory(ctx, f.targetT.ID, &f.subject.InvocationID)
	require.NoError(t, err)
	require.Empty(t, shards)
}

func TestTargetOfHiddenInstanceNameIsHidden(t *testing.T) {
	f := newFixture(t, true)
	adminCtx := adminContext()
	otherInstanceName := testutils.CreateInstanceName(adminCtx, t, f.db.Ent(), "other")
	otherTarget := f.createTargetIn(adminCtx, t, otherInstanceName, "//pkg:other_test")
	otherInvocation := f.createInvocationIn(adminCtx, t, otherInstanceName, time.Now().Add(-time.Hour), true)
	f.createSummary(adminCtx, t, otherInvocation, otherTarget, run{"PASSED", 7000, false})

	// Only the instance name of the subject invocation is authorized.
	authorizer := auth.NewStaticAuthorizer(func(in digest.InstanceName) bool {
		return in.String() == f.instanceName.Name
	})
	authService := dbauthservice.NewDbAuthService(f.db.Ent(), clock.SystemClock, authorizer, 0)
	ctx := dbauthservice.NewContextWithDbAuthService(context.Background(), authService)
	s := NewService(f.db)

	// The target of the authorized instance name is visible.
	history, err := s.History(ctx, f.targetT.ID, &f.subject.InvocationID)
	require.NoError(t, err)
	require.NotEmpty(t, history)

	history, err = s.History(ctx, otherTarget.ID, &f.subject.InvocationID)
	require.NoError(t, err)
	require.Empty(t, history)

	shards, err := s.ShardHistory(ctx, otherTarget.ID, &f.subject.InvocationID)
	require.NoError(t, err)
	require.Empty(t, shards)
}

func TestHistoryNewestFirstAndCapped(t *testing.T) {
	f := newFixture(t, true)
	s := NewService(f.db)
	ctx := adminContext()

	history, err := s.History(ctx, f.targetT.ID, &f.subject.InvocationID)
	require.NoError(t, err)
	// Five earlier runs, the cached run, the subject and the later run.
	require.Len(t, history, 8)
	require.Equal(t, f.later.InvocationID, history[0].InvocationID)
	require.Equal(t, 999000, *history[0].DurationMs)
	require.Equal(t, f.subject.InvocationID, history[1].InvocationID)
	require.Equal(t, testSummaryID(f.summaryT), history[1].TestSummaryID)
	require.Equal(t, "user", *history[1].Username)
	for i := 1; i < len(history); i++ {
		require.False(t, history[i].StartedAt.After(history[i-1].StartedAt))
	}
	cached := 0
	for _, point := range history {
		if point.Cached {
			cached++
		}
	}
	require.Equal(t, 1, cached)

	s.historyLimit = 2
	history, err = s.History(ctx, f.targetT.ID, &f.subject.InvocationID)
	require.NoError(t, err)
	require.Len(t, history, 2)
	require.Equal(t, f.later.InvocationID, history[0].InvocationID)
	require.Equal(t, f.subject.InvocationID, history[1].InvocationID)
}

func TestShardHistoryUncachedOnly(t *testing.T) {
	f := newFixture(t, true)
	shards, err := NewService(f.db).ShardHistory(adminContext(), f.targetT.ID, &f.subject.InvocationID)
	require.NoError(t, err)
	// Five earlier runs, the subject and the later run; not the cached run.
	require.Len(t, shards, 7)
	for _, shard := range shards {
		require.NotEqual(t, 1000, shard.DurationMs)
		require.Equal(t, 1, shard.Shard)
		require.Equal(t, 1, shard.Attempt)
	}
}

func TestHistoryWithoutInvocation(t *testing.T) {
	f := newFixture(t, true)
	s := NewService(f.db)
	ctx := adminContext()
	// Within HistoryWindow of the subject's start, but not of now.
	old := f.createInvocation(ctx, t, time.Now().Add(-HistoryWindow-time.Hour), true)
	f.createSummary(ctx, t, old, f.targetT, run{"PASSED", 7000, false})

	history, err := s.History(ctx, f.targetT.ID, &f.subject.InvocationID)
	require.NoError(t, err)
	require.Len(t, history, 9)
	require.Equal(t, old.InvocationID, history[8].InvocationID)
	shards, err := s.ShardHistory(ctx, f.targetT.ID, &f.subject.InvocationID)
	require.NoError(t, err)
	require.Len(t, shards, 8)

	// Without an invocation the window starts HistoryWindow before now.
	history, err = s.History(ctx, f.targetT.ID, nil)
	require.NoError(t, err)
	require.Len(t, history, 8)
	for _, point := range history {
		require.NotEqual(t, old.InvocationID, point.InvocationID)
	}
	shards, err = s.ShardHistory(ctx, f.targetT.ID, nil)
	require.NoError(t, err)
	require.Len(t, shards, 7)
	for _, shard := range shards {
		require.NotEqual(t, 7000, shard.DurationMs)
	}
}

func TestHistoryWithoutInvocationChecksTarget(t *testing.T) {
	f := newFixture(t, true)
	adminCtx := adminContext()
	otherInstanceName := testutils.CreateInstanceName(adminCtx, t, f.db.Ent(), "other")
	otherTarget := f.createTargetIn(adminCtx, t, otherInstanceName, "//pkg:other_test")
	otherInvocation := f.createInvocationIn(adminCtx, t, otherInstanceName, time.Now().Add(-time.Hour), true)
	f.createSummary(adminCtx, t, otherInvocation, otherTarget, run{"PASSED", 7000, false})

	authorizer := auth.NewStaticAuthorizer(func(in digest.InstanceName) bool {
		return in.String() == f.instanceName.Name
	})
	authService := dbauthservice.NewDbAuthService(f.db.Ent(), clock.SystemClock, authorizer, 0)
	ctx := dbauthservice.NewContextWithDbAuthService(context.Background(), authService)
	s := NewService(f.db)

	history, err := s.History(ctx, f.targetT.ID, nil)
	require.NoError(t, err)
	require.NotEmpty(t, history)

	history, err = s.History(ctx, otherTarget.ID, nil)
	require.NoError(t, err)
	require.Empty(t, history)
	shards, err := s.ShardHistory(ctx, otherTarget.ID, nil)
	require.NoError(t, err)
	require.Empty(t, shards)
}

func TestShardHistoryNewestFirst(t *testing.T) {
	f := newFixture(t, true)
	shards, err := NewService(f.db).ShardHistory(adminContext(), f.targetT.ID, nil)
	require.NoError(t, err)
	// The later run is the newest, the first earlier run the oldest.
	require.Equal(t, 999000, shards[0].DurationMs)
	require.Equal(t, 10000, shards[len(shards)-1].DurationMs)
}

func TestBaselineModelsDoNotAliasTheCache(t *testing.T) {
	f := newFixture(t, true)
	s := NewService(f.db)
	ctx := adminContext()
	baselines, err := s.Baselines(ctx, f.subject.InvocationID)
	require.NoError(t, err)
	*baselineFor(t, baselines, f.summaryT).MedianMs = -1

	baselines, err = s.Baselines(ctx, f.subject.InvocationID)
	require.NoError(t, err)
	require.Equal(t, 30000.0, *baselineFor(t, baselines, f.summaryT).MedianMs)
}
