package testhealth

import (
	"context"
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	"github.com/buildbarn/bb-portal/internal/database"
	"github.com/buildbarn/bb-portal/internal/database/dbauthservice"
	"github.com/buildbarn/bb-portal/internal/database/embedded"
	"github.com/buildbarn/bb-portal/internal/database/sqlc"
	"github.com/buildbarn/bb-portal/internal/graphql/model"
	"github.com/buildbarn/bb-portal/internal/testhealth/extract"
	"github.com/buildbarn/bb-portal/internal/testhealth/store"
	"github.com/buildbarn/bb-portal/test/testutils"
	"github.com/buildbarn/bb-storage/pkg/auth"
	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/digest"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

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
	defer dbProvider.Cleanup()
	m.Run()
}

// now is the fixed time of all tests: the default 14-day window is
// 2025-03-07 to 2025-03-20, and the recent days are 2025-03-18 to
// 2025-03-20.
var now = time.Date(2025, 3, 20, 12, 0, 0, 0, time.UTC)

func adminContext() context.Context {
	return dbauthservice.NewContextWithDbAuthServiceBypass(context.Background())
}

type fixture struct {
	t       *testing.T
	db      database.Client
	store   *store.Store
	summary int64
}

func newFixture(t *testing.T, instanceNames ...string) *fixture {
	db := testutils.SetupTestDB(t, dbProvider)
	if len(instanceNames) == 0 {
		instanceNames = []string{"instance"}
	}
	for _, name := range instanceNames {
		testutils.CreateInstanceName(adminContext(), t, db.Ent(), name)
	}
	return &fixture{t: t, db: db, store: &store.Store{}}
}

func (f *fixture) service(cfg ServiceConfig) *Service {
	cfg.Now = func() time.Time { return now }
	return NewService(f.db, cfg)
}

// run describes n uncached runs of a label in one invocation.
type run struct {
	instance string // defaults to "instance"
	source   string // defaults to "main"
	daysAgo  int
	label    string
	n        int
	ms       int64
	status   string // overall status, defaults to PASSED
	attempt  string // attempt status, defaults to the overall status
	exitCode int32
	findings []extract.Finding
}

// write records runs through the analyzer's store, one invocation per run.
func (f *fixture) write(runs ...run) {
	f.t.Helper()
	for _, r := range runs {
		if r.instance == "" {
			r.instance = "instance"
		}
		if r.source == "" {
			r.source = "main"
		}
		if r.status == "" {
			r.status = "PASSED"
		}
		if r.attempt == "" {
			r.attempt = r.status
		}
		if r.exitCode == 0 && r.status == "FAILED" {
			r.exitCode = 1
		}
		attempts := make([]sqlc.ListInvocationTestAttemptsRow, 0, r.n)
		for i := 0; i < r.n; i++ {
			f.summary++
			attempts = append(attempts, sqlc.ListInvocationTestAttemptsRow{
				Label:         r.label,
				InstanceName:  r.instance,
				OverallStatus: r.status,
				SummaryID:     f.summary,
				Status:        r.attempt,
				ExitCode:      r.exitCode,
				DurationMs:    r.ms,
			})
		}
		rollups := store.BuildRollups(attempts)
		var findings map[string][]store.LogFindings
		if len(r.findings) > 0 {
			findings = map[string][]store.LogFindings{}
			for i := 0; i < r.n; i++ {
				findings[r.label] = append(findings[r.label], store.LogFindings{Digest: "abc-1", Findings: r.findings})
				rollups[r.label].AddLog(attempts[i], extract.Result{ErrorLines: 1, Exceptions: 1})
			}
		}
		day := now.AddDate(0, 0, -r.daysAgo)
		require.NoError(f.t, f.store.WriteInvocation(adminContext(), f.db, day, r.source, rollups, findings, uuid.New()))
	}
}

func finding(id byte, message string, bad bool) extract.Finding {
	return extract.Finding{
		Hash:          [16]byte{id},
		Kind:          extract.KindException,
		ExceptionType: "SomeException",
		Message:       message,
		TopFrame:      "pkg.Class.method",
		Bad:           bad,
		Count:         2,
		RetryLines:    1,
		Excerpt:       "SomeException: " + message,
	}
}

func health(t *testing.T, s *Service, ctx context.Context, args HealthArgs) *model.TestHealth {
	t.Helper()
	if args.WindowDays == 0 {
		args.WindowDays = 14
	}
	if args.Limit == 0 {
		args.Limit = 100
	}
	h, err := s.Health(ctx, args)
	require.NoError(t, err)
	require.NotNil(t, h)
	return h
}

func ptr[T any](v T) *T { return &v }

func slowLabels(tests []*model.SlowTest) []string {
	labels := []string{}
	for _, test := range tests {
		labels = append(labels, test.Label)
	}
	return labels
}

func specificPairs(fps []*model.TargetFingerprint) []string {
	pairs := []string{}
	for _, fp := range fps {
		pairs = append(pairs, fp.Label+" "+fp.Fingerprint.Message)
	}
	return pairs
}

func sharedMessages(fps []*model.HealthFingerprint) []string {
	messages := []string{}
	for _, fp := range fps {
		messages = append(messages, fp.Message)
	}
	return messages
}

func TestSharedVsSpecific(t *testing.T) {
	f := newFixture(t)
	shared := finding(1, "connection refused", false)
	specific := finding(2, "assertion failed", false)
	for i := 0; i < 25; i++ {
		f.write(run{daysAgo: 1, label: fmt.Sprintf("//pkg/s%02d:test", i), n: 1, ms: 1000, findings: []extract.Finding{shared}})
	}
	f.write(
		run{daysAgo: 1, label: "//pkg/s00:test", n: 1, ms: 1000, findings: []extract.Finding{specific}},
		run{daysAgo: 2, label: "//pkg/other:test", n: 1, ms: 1000, findings: []extract.Finding{specific}},
	)
	s := f.service(ServiceConfig{PageDefaultSource: "main", LogScanning: true})

	h := health(t, s, adminContext(), HealthArgs{})
	require.Equal(t, []string{"connection refused"}, sharedMessages(h.SharedProblems))
	sp := h.SharedProblems[0]
	require.Equal(t, 25, sp.Targets)
	require.Equal(t, 25, sp.RunsWith)
	require.Equal(t, 50, sp.Occurrences)
	require.NotEmpty(t, sp.ExampleLabels)
	require.NotNil(t, sp.ExampleInvocationID)
	require.Equal(t, 1, h.Totals.SharedProblems)

	require.ElementsMatch(t, []string{
		"//pkg/other:test assertion failed",
		"//pkg/s00:test assertion failed",
	}, specificPairs(h.TestSpecificErrors))
	for _, fp := range h.TestSpecificErrors {
		require.False(t, fp.Shared)
		require.Equal(t, 2, fp.Fingerprint.Targets)
	}

	target, err := s.Target(adminContext(), TargetArgs{Label: "//pkg/s00:test", WindowDays: 14})
	require.NoError(t, err)
	require.NotNil(t, target)
	require.Len(t, target.Fingerprints, 2)
	byMessage := map[string]*model.TargetFingerprint{}
	for _, fp := range target.Fingerprints {
		byMessage[fp.Fingerprint.Message] = fp
	}
	require.True(t, byMessage["connection refused"].Shared)
	require.False(t, byMessage["assertion failed"].Shared)
	require.Equal(t, 1, byMessage["assertion failed"].RunsWith)
	require.Equal(t, 2, byMessage["assertion failed"].Occurrences)

	// A lower threshold makes the specific fingerprint shared.
	s = f.service(ServiceConfig{PageDefaultSource: "main", SharedMinTargets: 2})
	h = health(t, s, adminContext(), HealthArgs{})
	require.ElementsMatch(t, []string{"connection refused", "assertion failed"}, sharedMessages(h.SharedProblems))
	require.Empty(t, h.TestSpecificErrors)
}

func TestSlowestByTotalTime(t *testing.T) {
	f := newFixture(t)
	f.write(
		run{daysAgo: 2, label: "//pkg:short_but_often", n: 400, ms: 3 * 60_000},
		run{daysAgo: 2, label: "//pkg:long_but_rare", n: 2, ms: 10 * 60_000},
	)
	s := f.service(ServiceConfig{PageDefaultSource: "main"})
	h := health(t, s, adminContext(), HealthArgs{})
	require.Equal(t, []string{"//pkg:short_but_often", "//pkg:long_but_rare"}, slowLabels(h.Slowest))
	top := h.Slowest[0]
	require.Equal(t, 400, top.Runs)
	require.InDelta(t, 400*3*60_000, top.TotalMs, 1)
	require.NotNil(t, top.MedianMs)
	require.InEpsilon(t, 3*60_000, *top.MedianMs, 0.12)
	require.Len(t, top.Daily, 1)
	require.Equal(t, 400, top.Daily[0].Runs)
	require.Equal(t, time.Date(2025, 3, 18, 0, 0, 0, 0, time.UTC), top.Daily[0].Day.UTC())
	require.InDelta(t, 400*3*60_000+2*10*60_000, h.Totals.TestTimeMs, 1)
	require.Equal(t, 2, h.Totals.Labels)
	require.Equal(t, time.Date(2025, 3, 7, 0, 0, 0, 0, time.UTC), h.WindowStart.UTC())

	// The limit caps the lists.
	h = health(t, s, adminContext(), HealthArgs{Limit: 1})
	require.Equal(t, []string{"//pkg:short_but_often"}, slowLabels(h.Slowest))
}

func TestHistogramEdgeBuckets(t *testing.T) {
	// Every bucket of the histogram must be summed, the first and the last
	// included, for both the recent and the earlier days.
	f := newFixture(t)
	f.write(
		run{daysAgo: 8, label: "//pkg:test", n: 6, ms: 10},
		run{daysAgo: 1, label: "//pkg:test", n: 6, ms: 2 * 60 * 60_000},
	)
	s := f.service(ServiceConfig{PageDefaultSource: "main"})
	h := health(t, s, adminContext(), HealthArgs{})
	require.Len(t, h.Slowest, 1)
	test := h.Slowest[0]
	require.NotNil(t, test.EarlierMedianMs)
	require.NotNil(t, test.RecentMedianMs)
	first := 100 * math.Pow(1.25, 0.5)
	last := 100 * math.Pow(1.25, store.HistogramBuckets-0.5)
	require.InEpsilon(t, first, *test.EarlierMedianMs, 0.001)
	require.InEpsilon(t, last, *test.RecentMedianMs, 0.001)
	require.Equal(t, []string{"//pkg:test"}, slowLabels(h.SlowedDown))
}

func TestSlowedDownRule(t *testing.T) {
	f := newFixture(t)
	slowdown := func(label string, earlierRuns int, earlierMs int64, recentRuns int, recentMs int64) {
		f.write(
			run{daysAgo: 8, label: label, n: earlierRuns, ms: earlierMs},
			run{daysAgo: 1, label: label, n: recentRuns, ms: recentMs},
		)
	}
	slowdown("//pkg:slowed", 6, 10_000, 6, 30_000)
	slowdown("//pkg:exactly_five_runs", 5, 10_000, 5, 30_000)
	slowdown("//pkg:few_recent_runs", 6, 10_000, 4, 30_000)
	slowdown("//pkg:few_earlier_runs", 4, 10_000, 6, 30_000)
	// Three times slower, but only about 4 s.
	slowdown("//pkg:small_difference", 6, 2_000, 6, 6_000)
	// About 9 s slower, but only 1.25 times.
	slowdown("//pkg:low_ratio", 6, 40_000, 6, 50_000)
	// Faster.
	slowdown("//pkg:faster", 6, 30_000, 6, 10_000)
	// Recent runs only fall on the last three days: four days ago is
	// earlier.
	f.write(
		run{daysAgo: 8, label: "//pkg:outside_recent", n: 6, ms: 10_000},
		run{daysAgo: 4, label: "//pkg:outside_recent", n: 6, ms: 30_000},
	)

	s := f.service(ServiceConfig{PageDefaultSource: "main"})
	h := health(t, s, adminContext(), HealthArgs{})
	require.ElementsMatch(t, []string{"//pkg:slowed", "//pkg:exactly_five_runs"}, slowLabels(h.SlowedDown))
	for _, test := range h.SlowedDown {
		require.NotNil(t, test.EarlierMedianMs)
		require.NotNil(t, test.RecentMedianMs)
		require.InEpsilon(t, 10_000, *test.EarlierMedianMs, 0.12)
		require.InEpsilon(t, 30_000, *test.RecentMedianMs, 0.12)
		require.Len(t, test.Daily, 2)
	}
}

func TestDefaultSource(t *testing.T) {
	f := newFixture(t)
	// On main the label passes, on a branch it fails on the same day:
	// that is not flaky, because flakiness is judged within a source.
	f.write(
		run{source: "main", daysAgo: 1, label: "//pkg:main_test", n: 3, ms: 1000},
		run{source: "branch", daysAgo: 1, label: "//pkg:main_test", n: 1, ms: 1000, status: "FAILED"},
		run{source: "branch", daysAgo: 1, label: "//pkg:branch_test", n: 1, ms: 1000},
	)
	s := f.service(ServiceConfig{PageDefaultSource: "main"})

	h := health(t, s, adminContext(), HealthArgs{})
	require.Equal(t, ptr("main"), h.Source)
	require.Equal(t, []string{"branch", "main"}, h.Sources)
	require.Equal(t, []string{"//pkg:main_test"}, slowLabels(h.Slowest))
	require.Empty(t, h.Flaky)
	require.Equal(t, 0, h.Totals.FlakyLabels)

	h = health(t, s, adminContext(), HealthArgs{Source: ptr("branch")})
	require.Equal(t, ptr("branch"), h.Source)
	require.ElementsMatch(t, []string{"//pkg:main_test", "//pkg:branch_test"}, slowLabels(h.Slowest))
	require.Empty(t, h.Flaky)

	target, err := s.Target(adminContext(), TargetArgs{Label: "//pkg:main_test", WindowDays: 14})
	require.NoError(t, err)
	require.Equal(t, ptr("main"), target.Source)
	require.Equal(t, 3, target.Daily[0].Runs)
	require.Equal(t, 0, target.Daily[0].Failed)

	// Without a configured default source, the source with the most runs
	// is used rather than mixing sources: main has 3, branch 2.
	s = f.service(ServiceConfig{})
	h = health(t, s, adminContext(), HealthArgs{})
	require.Equal(t, ptr("main"), h.Source)
	f.write(run{source: "branch", daysAgo: 2, label: "//pkg:branch_test", n: 2, ms: 1000})
	h = health(t, s, adminContext(), HealthArgs{})
	require.Equal(t, ptr("branch"), h.Source)

	// With log scanning, the pages open on the first scanned source
	// rather than on the busiest one.
	s = f.service(ServiceConfig{LogScanning: true, LogScanningSources: []string{"main", "branch"}})
	h = health(t, s, adminContext(), HealthArgs{})
	require.Equal(t, ptr("main"), h.Source)
	require.True(t, h.LogScanning)
	// An explicit page default wins.
	s = f.service(ServiceConfig{PageDefaultSource: "branch", LogScanning: true, LogScanningSources: []string{"main"}})
	h = health(t, s, adminContext(), HealthArgs{})
	require.Equal(t, ptr("branch"), h.Source)
}

func TestFlakyAndCrashing(t *testing.T) {
	f := newFixture(t)
	f.write(
		// Passed and failed on the same day.
		run{daysAgo: 1, label: "//pkg:passes_and_fails", n: 2, ms: 1000},
		run{daysAgo: 1, label: "//pkg:passes_and_fails", n: 1, ms: 1000, status: "FAILED"},
		// Flaky on two days.
		run{daysAgo: 1, label: "//pkg:flaky", n: 2, ms: 1000, status: "FLAKY"},
		run{daysAgo: 3, label: "//pkg:flaky", n: 1, ms: 1000, status: "FLAKY"},
		// Failed on one day and passed on another: not flaky.
		run{daysAgo: 1, label: "//pkg:broken_then_fixed", n: 1, ms: 1000, status: "FAILED"},
		run{daysAgo: 2, label: "//pkg:broken_then_fixed", n: 1, ms: 1000},
		// Crashes: a timeout and a signal.
		run{daysAgo: 1, label: "//pkg:crashes", n: 2, ms: 1000, status: "FAILED", attempt: "TIMEOUT"},
		run{daysAgo: 2, label: "//pkg:crashes", n: 1, ms: 1000, status: "FAILED", exitCode: 137},
	)
	s := f.service(ServiceConfig{PageDefaultSource: "main"})
	h := health(t, s, adminContext(), HealthArgs{})

	flaky := map[string]*model.FlakyTest{}
	for _, test := range h.Flaky {
		flaky[test.Label] = test
	}
	require.Len(t, flaky, 2)
	require.Equal(t, "//pkg:flaky", h.Flaky[0].Label)
	require.Equal(t, 2, flaky["//pkg:flaky"].FlakyDays)
	require.Equal(t, 3, flaky["//pkg:flaky"].FlakyRuns)
	require.Equal(t, 1, flaky["//pkg:passes_and_fails"].FlakyDays)
	require.Equal(t, 1, flaky["//pkg:passes_and_fails"].Failed)
	require.Equal(t, 2, h.Totals.FlakyLabels)

	require.Len(t, h.Crashing, 1)
	require.Equal(t, "//pkg:crashes", h.Crashing[0].Label)
	require.Equal(t, 3, h.Crashing[0].Crashes)
	require.Equal(t, 2, h.Crashing[0].Timeouts)
	require.Equal(t, 3, h.Crashing[0].Runs)
	require.Len(t, h.Crashing[0].Daily, 2)
	require.Equal(t, 1, h.Totals.CrashingLabels)

	target, err := s.Target(adminContext(), TargetArgs{Label: "//pkg:crashes", WindowDays: 14})
	require.NoError(t, err)
	require.NotNil(t, target.Crashing)
	require.Nil(t, target.Flaky)
	require.NotNil(t, target.Slow)
	require.Equal(t, 3, target.Slow.Runs)
}

func TestPathPrefix(t *testing.T) {
	f := newFixture(t)
	infra := finding(1, "connection refused", false)
	local := finding(2, "assertion failed", true)
	// 20 labels under //b and one under //a share a fingerprint: 21 labels
	// in all, so it is shared even though only one matches the prefix.
	for i := 0; i < 20; i++ {
		f.write(run{daysAgo: 1, label: fmt.Sprintf("//b/p%02d:test", i), n: 1, ms: 5000, findings: []extract.Finding{infra}})
	}
	f.write(
		run{daysAgo: 1, label: "//a/one:test", n: 1, ms: 1000, findings: []extract.Finding{infra}},
		run{daysAgo: 1, label: "//a/two:test", n: 1, ms: 2000},
		run{daysAgo: 1, label: "//b/p00:test", n: 1, ms: 5000, findings: []extract.Finding{local}},
	)
	s := f.service(ServiceConfig{PageDefaultSource: "main", LogScanning: true})

	h := health(t, s, adminContext(), HealthArgs{PathPrefix: ptr("//a/")})
	require.Equal(t, []string{"//a/two:test", "//a/one:test"}, slowLabels(h.Slowest))
	require.Equal(t, 2, h.Totals.Labels)
	require.InDelta(t, 3000, h.Totals.TestTimeMs, 1)
	// The shared fingerprint is still shared, and counts all its labels.
	require.Equal(t, []string{"connection refused"}, sharedMessages(h.SharedProblems))
	require.Equal(t, 21, h.SharedProblems[0].Targets)
	require.Empty(t, h.TestSpecificErrors)
	require.Equal(t, 0, h.Totals.LabelsWithBadExceptions)

	// A prefix that matches none of the labels of a shared fingerprint
	// hides it.
	h = health(t, s, adminContext(), HealthArgs{PathPrefix: ptr("//c/")})
	require.Empty(t, h.SharedProblems)
	require.Empty(t, h.Slowest)

	h = health(t, s, adminContext(), HealthArgs{PathPrefix: ptr("//b/")})
	require.Equal(t, []string{"//b/p00:test assertion failed"}, specificPairs(h.TestSpecificErrors))
	require.Equal(t, 1, h.Totals.LabelsWithBadExceptions)
	require.Equal(t, 21, h.SharedProblems[0].Targets)
}

func TestAuthorizationFiltersInstances(t *testing.T) {
	f := newFixture(t, "visible", "hidden")
	common := finding(1, "connection refused", false)
	// 15 visible and 10 hidden labels share a fingerprint hash. Only the
	// visible ones count for a caller that cannot see the hidden instance
	// name, so for it the fingerprint is not shared.
	for i := 0; i < 15; i++ {
		f.write(run{instance: "visible", daysAgo: 1, label: fmt.Sprintf("//v/p%02d:test", i), n: 1, ms: 1000, findings: []extract.Finding{common}})
	}
	for i := 0; i < 10; i++ {
		f.write(run{instance: "hidden", daysAgo: 1, label: fmt.Sprintf("//h/p%02d:test", i), n: 1, ms: 1000, findings: []extract.Finding{common}})
	}
	f.write(
		run{instance: "hidden", daysAgo: 1, label: "//h:slow_test", n: 5, ms: 600_000, status: "FLAKY"},
		run{instance: "hidden", source: "secret", daysAgo: 1, label: "//h:other_test", n: 1, ms: 1000},
	)
	s := f.service(ServiceConfig{PageDefaultSource: "main", SharedMinTargets: 20})

	authorizer := auth.NewStaticAuthorizer(func(in digest.InstanceName) bool { return in.String() == "visible" })
	authService := dbauthservice.NewDbAuthService(f.db.Ent(), clock.SystemClock, authorizer, 0)
	ctx := dbauthservice.NewContextWithDbAuthService(context.Background(), authService)

	h := health(t, s, ctx, HealthArgs{})
	require.Equal(t, []string{"main"}, h.Sources)
	require.Len(t, h.Slowest, 15)
	for _, test := range h.Slowest {
		require.Regexp(t, "^//v/", test.Label)
	}
	require.Empty(t, h.Flaky)
	require.Empty(t, h.SharedProblems)
	require.Len(t, h.TestSpecificErrors, 15)
	for _, fp := range h.TestSpecificErrors {
		require.Equal(t, 15, fp.Fingerprint.Targets)
		require.Regexp(t, "^//v/", fp.Label)
	}
	require.Equal(t, 15, h.Totals.Labels)

	target, err := s.Target(ctx, TargetArgs{Label: "//h:slow_test", WindowDays: 14})
	require.NoError(t, err)
	require.Nil(t, target)
	target, err = s.Target(ctx, TargetArgs{Label: "//v/p00:test", WindowDays: 14})
	require.NoError(t, err)
	require.NotNil(t, target)
	require.False(t, target.Fingerprints[0].Shared)

	// An administrator sees both instance names: the fingerprint is
	// shared by 25 labels.
	h = health(t, s, adminContext(), HealthArgs{})
	require.Equal(t, []string{"main", "secret"}, h.Sources)
	require.Equal(t, []string{"connection refused"}, sharedMessages(h.SharedProblems))
	require.Equal(t, 25, h.SharedProblems[0].Targets)
	require.Equal(t, "//h:slow_test", h.Slowest[0].Label)

	// Without an authorization service nothing is visible.
	h = health(t, s, context.Background(), HealthArgs{})
	require.Empty(t, h.Sources)
	require.Empty(t, h.Slowest)
	require.Empty(t, h.SharedProblems)
	require.Empty(t, h.TestSpecificErrors)
}

func TestLogScanningOffFlag(t *testing.T) {
	f := newFixture(t)

	// Not configured: the API still answers, with empty lists.
	s := NewService(f.db, ServiceConfig{})
	h := health(t, s, adminContext(), HealthArgs{})
	require.False(t, h.LogScanning)
	require.Nil(t, h.Source)
	require.NotNil(t, h.Sources)
	require.NotNil(t, h.Totals)
	for _, list := range []any{h.Sources, h.SharedProblems, h.Slowest, h.SlowedDown, h.Flaky, h.Crashing, h.TestSpecificErrors} {
		require.NotNil(t, list)
		require.Empty(t, list)
	}
	target, err := s.Target(adminContext(), TargetArgs{Label: "//pkg:test", WindowDays: 14})
	require.NoError(t, err)
	require.Nil(t, target)

	f.write(run{daysAgo: 1, label: "//pkg:test", n: 1, ms: 1000})
	h = health(t, f.service(ServiceConfig{PageDefaultSource: "main"}), adminContext(), HealthArgs{})
	require.False(t, h.LogScanning)
	require.Len(t, h.Slowest, 1)
	target, err = f.service(ServiceConfig{PageDefaultSource: "main"}).Target(adminContext(), TargetArgs{Label: "//pkg:test", WindowDays: 14})
	require.NoError(t, err)
	require.False(t, target.LogScanning)
	h = health(t, f.service(ServiceConfig{PageDefaultSource: "main", LogScanning: true}), adminContext(), HealthArgs{})
	require.True(t, h.LogScanning)
	target, err = f.service(ServiceConfig{PageDefaultSource: "main", LogScanning: true}).Target(adminContext(), TargetArgs{Label: "//pkg:test", WindowDays: 14})
	require.NoError(t, err)
	require.True(t, target.LogScanning)
}

func TestLogScanningPerSource(t *testing.T) {
	f := newFixture(t)
	f.write(
		run{daysAgo: 1, source: "main", label: "//pkg:test", n: 1, ms: 1000},
		run{daysAgo: 1, source: "local", label: "//pkg:test", n: 1, ms: 1000},
	)
	main, local := "main", "local"

	// Logs of main only are scanned: local must not claim to be scanned,
	// or its empty error lists would read as healthy.
	s := f.service(ServiceConfig{PageDefaultSource: "main", LogScanning: true, LogScanningSources: []string{"main"}})
	for _, tc := range []struct {
		source *string
		want   bool
	}{{nil, true}, {&main, true}, {&local, false}} {
		h := health(t, s, adminContext(), HealthArgs{Source: tc.source})
		require.Equal(t, tc.want, h.LogScanning, "testHealth source %s", *h.Source)
		target, err := s.Target(adminContext(), TargetArgs{Label: "//pkg:test", Source: tc.source, WindowDays: 14})
		require.NoError(t, err)
		require.Equal(t, tc.want, target.LogScanning, "targetHealth source %s", *target.Source)
	}

	// An empty list scans every source.
	s = f.service(ServiceConfig{PageDefaultSource: "main", LogScanning: true})
	require.True(t, health(t, s, adminContext(), HealthArgs{Source: &local}).LogScanning)

	// Sources do not matter when log scanning is off.
	s = f.service(ServiceConfig{PageDefaultSource: "main", LogScanningSources: []string{"main"}})
	require.False(t, health(t, s, adminContext(), HealthArgs{Source: &main}).LogScanning)
}

func TestBadFirstInSpecific(t *testing.T) {
	f := newFixture(t)
	f.write(
		run{daysAgo: 1, label: "//pkg:noisy", n: 10, ms: 1000, findings: []extract.Finding{finding(1, "harmless warning", false)}},
		run{daysAgo: 1, label: "//pkg:buggy", n: 1, ms: 1000, findings: []extract.Finding{finding(2, "null dereference", true)}},
	)
	s := f.service(ServiceConfig{PageDefaultSource: "main", LogScanning: true})
	h := health(t, s, adminContext(), HealthArgs{})
	require.Equal(t, []string{
		"//pkg:buggy null dereference",
		"//pkg:noisy harmless warning",
	}, specificPairs(h.TestSpecificErrors))
	require.True(t, h.TestSpecificErrors[0].Fingerprint.Bad)
	require.Equal(t, 10, h.TestSpecificErrors[1].RunsWith)
	require.Equal(t, 1, h.Totals.LabelsWithBadExceptions)
	require.Equal(t, ptr("SomeException"), h.TestSpecificErrors[0].Fingerprint.ExceptionType)
	require.Equal(t, "SomeException: null dereference", h.TestSpecificErrors[0].Fingerprint.Excerpt)
}

func TestPathPrefixAtPackageBoundary(t *testing.T) {
	f := newFixture(t)
	f.write(
		run{daysAgo: 1, label: "//react:x", n: 1, ms: 3000, findings: []extract.Finding{finding(1, "in react", true)}},
		run{daysAgo: 1, label: "//react/sub:y", n: 1, ms: 2000},
		run{daysAgo: 1, label: "//react-webpack:z", n: 1, ms: 1000, findings: []extract.Finding{finding(2, "in webpack", true)}},
		// Wildcards of LIKE are not special.
		run{daysAgo: 1, label: "//re_ct:w", n: 1, ms: 500},
	)
	s := f.service(ServiceConfig{PageDefaultSource: "main"})
	for _, prefix := range []string{"//react", "//react/...", "//react/", "//react:"} {
		h := health(t, s, adminContext(), HealthArgs{PathPrefix: ptr(prefix)})
		require.Equal(t, []string{"//react:x", "//react/sub:y"}, slowLabels(h.Slowest), prefix)
		require.Equal(t, 2, h.Totals.Labels, prefix)
		require.Equal(t, []string{"//react:x in react"}, specificPairs(h.TestSpecificErrors), prefix)
		require.Equal(t, 1, h.Totals.LabelsWithBadExceptions, prefix)
	}
	// A whole label matches itself.
	h := health(t, s, adminContext(), HealthArgs{PathPrefix: ptr("//react:x")})
	require.Equal(t, []string{"//react:x"}, slowLabels(h.Slowest))
	h = health(t, s, adminContext(), HealthArgs{PathPrefix: ptr("//re_ct")})
	require.Equal(t, []string{"//re_ct:w"}, slowLabels(h.Slowest))
	h = health(t, s, adminContext(), HealthArgs{PathPrefix: ptr("//rea")})
	require.Empty(t, h.Slowest)
	// The root matches everything.
	h = health(t, s, adminContext(), HealthArgs{PathPrefix: ptr("//...")})
	require.Len(t, h.Slowest, 4)
}

func TestNormalizePathPrefix(t *testing.T) {
	for in, want := range map[string]string{
		"":            "",
		"//pkg":       "//pkg",
		"//pkg/...":   "//pkg",
		"//pkg/":      "//pkg",
		"//pkg:":      "//pkg",
		"//pkg:test":  "//pkg:test",
		"//...":       "/",
		"//pkg/sub/":  "//pkg/sub",
		"@repo//pkg/": "@repo//pkg",
	} {
		require.Equal(t, want, NormalizePathPrefix(in), in)
	}
}

func TestFlakyJudgedPerInstance(t *testing.T) {
	f := newFixture(t, "a", "b")
	f.write(
		// Passes on one instance name and fails on the other on the same
		// day: a deterministic failure on one platform, not flaky.
		run{instance: "a", daysAgo: 1, label: "//pkg:platform_test", n: 2, ms: 1000},
		run{instance: "b", daysAgo: 1, label: "//pkg:platform_test", n: 2, ms: 1000, status: "FAILED"},
		// Passes and fails on the same instance name: flaky.
		run{instance: "a", daysAgo: 1, label: "//pkg:flaky_test", n: 1, ms: 1000},
		run{instance: "a", daysAgo: 1, label: "//pkg:flaky_test", n: 1, ms: 1000, status: "FAILED"},
		run{instance: "b", daysAgo: 1, label: "//pkg:flaky_test", n: 1, ms: 1000},
	)
	s := f.service(ServiceConfig{PageDefaultSource: "main"})
	h := health(t, s, adminContext(), HealthArgs{})
	require.Len(t, h.Flaky, 1)
	require.Equal(t, "//pkg:flaky_test", h.Flaky[0].Label)
	require.Equal(t, 1, h.Flaky[0].FlakyDays)
	require.Equal(t, 1, h.Totals.FlakyLabels)

	target, err := s.Target(adminContext(), TargetArgs{Label: "//pkg:platform_test", WindowDays: 14})
	require.NoError(t, err)
	require.Nil(t, target.Flaky)
	require.Equal(t, 2, target.Daily[0].Failed)
}

func TestInstanceMerge(t *testing.T) {
	f := newFixture(t, "a", "b")
	f.write(
		run{instance: "a", daysAgo: 1, label: "//pkg:test", n: 3, ms: 1000},
		run{instance: "b", daysAgo: 1, label: "//pkg:test", n: 2, ms: 1000, status: "FAILED"},
		run{instance: "b", daysAgo: 2, label: "//pkg:test", n: 1, ms: 1000},
		// A label that is a prefix of the other must not be mixed in by
		// targetHealth.
		run{instance: "a", daysAgo: 1, label: "//pkg:test_long", n: 8, ms: 1000},
	)
	s := f.service(ServiceConfig{PageDefaultSource: "main"})
	h := health(t, s, adminContext(), HealthArgs{})
	require.Equal(t, []string{"//pkg:test_long", "//pkg:test"}, slowLabels(h.Slowest))
	merged := h.Slowest[1]
	require.Equal(t, 6, merged.Runs)
	require.InDelta(t, 6000, merged.TotalMs, 1)
	require.Len(t, merged.Daily, 2)
	require.Equal(t, 1, merged.Daily[0].Runs)
	require.Equal(t, 1, merged.Daily[0].Passed)
	require.Equal(t, 5, merged.Daily[1].Runs)
	require.Equal(t, 3, merged.Daily[1].Passed)
	require.Equal(t, 2, merged.Daily[1].Failed)
	require.NotNil(t, merged.Daily[1].MedianMs)

	target, err := s.Target(adminContext(), TargetArgs{Label: "//pkg:test", WindowDays: 14})
	require.NoError(t, err)
	require.Equal(t, 6, target.Slow.Runs)
	require.Len(t, target.Daily, 2)
	require.Equal(t, 5, target.Daily[1].Runs)
}
