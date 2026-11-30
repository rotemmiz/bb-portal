// Package testhealth serves test health over a window of days, read from
// the daily rollups written by the test health analyzer.
//
// Rollups are kept per instance name; the API merges instance names: a
// label, or a fingerprint (identified by its hash), seen in several
// visible instance names is reported once. Results only include instance
// names the caller may see.
//
// # Known limitations and follow-ups
//
//   - Page load at scale: on a source with a few hundred thousand test runs
//     a day, the 14 day page takes several seconds, most of it in the shared
//     and test specific fingerprint queries, which count distinct labels per
//     fingerprint over the whole window. A pre-aggregated per-window label
//     count, or an integer array histogram instead of jsonb, would help.
//   - Example invocation links of findings older than the invocation
//     retention lead to deleted invocations.
//   - lastSeen and firstSeen of a fingerprint span all sources.
//   - A log reader pointed at the wrong storage gets NotFound for every log,
//     which looks like eviction, so the backfill completes without findings.
package testhealth

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/buildbarn/bb-portal/internal/database"
	"github.com/buildbarn/bb-portal/internal/database/dbauthservice"
	"github.com/buildbarn/bb-portal/internal/database/sqlc"
	"github.com/buildbarn/bb-portal/internal/graphql/model"
	"github.com/buildbarn/bb-portal/internal/testhealth/sources"
	"github.com/buildbarn/bb-portal/internal/testhealth/store"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	// DefaultWindowDays is the window used when none is given.
	DefaultWindowDays = 14
	// MaxWindowDays caps the window. Rollups are normally kept for
	// fewer days than this.
	MaxWindowDays = 90
	// DefaultLimit is the length of each list when no limit is given.
	DefaultLimit = 100
	// MaxLimit caps the length of each list.
	MaxLimit = 1000
	// DefaultSharedMinTargets is the number of distinct labels from which
	// on a fingerprint is shared.
	DefaultSharedMinTargets = 20

	// RecentDays is the number of most recent days of the window, today
	// included, whose median is compared with the earlier days.
	RecentDays = 3
	// SlowdownMinRuns is the minimum number of runs on each side.
	SlowdownMinRuns = 5
	// SlowdownMinRatio is the minimum ratio of the recent to the earlier
	// median.
	SlowdownMinRatio = 1.5
	// SlowdownMinIncreaseMs is the difference between the recent and the
	// earlier median that must be exceeded.
	SlowdownMinIncreaseMs = 5000

	// targetFingerprintLimit caps the fingerprints of targetHealth.
	targetFingerprintLimit = 100
)

// ServiceConfig configures a Service. Zero values select the defaults.
type ServiceConfig struct {
	// SharedMinTargets is the number of distinct labels from which on a
	// fingerprint is shared. Defaults to DefaultSharedMinTargets.
	SharedMinTargets int
	// PageDefaultSource is the source used when a query names none. If
	// empty, the first of LogScanningSources is used when log scanning is
	// configured, and otherwise the source with the most runs in the
	// window.
	PageDefaultSource string
	// LogScanning tells whether the analyzer scans test logs.
	LogScanning bool
	// LogScanningSources are the sources whose logs are scanned when
	// LogScanning is set. Empty means all sources.
	LogScanningSources []string
	// Classifier determines the source of an invocation, as in the
	// analyzer. It selects the runs of targetHealth.
	Classifier sources.Classifier
	// Now returns the current time. Defaults to time.Now.
	Now func() time.Time
}

// HealthArgs are the arguments of the testHealth query. Zero values select
// the defaults.
type HealthArgs struct {
	Source     *string
	WindowDays int
	PathPrefix *string
	Limit      int
}

// TargetArgs are the arguments of the targetHealth query. Zero values
// select the defaults.
type TargetArgs struct {
	Label      string
	Source     *string
	WindowDays int
}

// Service answers test health queries.
type Service struct {
	db  database.Client
	cfg ServiceConfig
}

// NewService creates a Service reading from db.
func NewService(db database.Client, cfg ServiceConfig) *Service {
	if cfg.SharedMinTargets <= 0 {
		cfg.SharedMinTargets = DefaultSharedMinTargets
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{db: db, cfg: cfg}
}

// logScanning tells whether the logs of source are scanned. Without a
// source (no data), it tells whether log scanning is configured at all.
func (s *Service) logScanning(source string) bool {
	if !s.cfg.LogScanning {
		return false
	}
	if source == "" || len(s.cfg.LogScanningSources) == 0 {
		return true
	}
	return slices.Contains(s.cfg.LogScanningSources, source)
}

// window is a range of whole UTC days, both ends included.
type window struct {
	from, to, recentFrom time.Time
}

func (s *Service) window(days int) window {
	if days <= 0 {
		days = DefaultWindowDays
	}
	days = min(days, MaxWindowDays)
	now := s.cfg.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	return window{
		from:       today.AddDate(0, 0, -(days - 1)),
		to:         today,
		recentFrom: today.AddDate(0, 0, -(RecentDays - 1)),
	}
}

// labelStats are the sums of the rollups of a label over the window.
type labelStats struct {
	row                  sqlc.ListTestHealthLabelStatsRow
	recent, earlier, all store.Histogram
}

// Health returns the test health of one source.
func (s *Service) Health(ctx context.Context, args HealthArgs) (*model.TestHealth, error) {
	w := s.window(args.WindowDays)
	limit := args.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	limit = min(limit, MaxLimit)
	prefix := ""
	if args.PathPrefix != nil {
		prefix = NormalizePathPrefix(*args.PathPrefix)
	}

	result := &model.TestHealth{
		Sources:            []string{},
		LogScanning:        s.cfg.LogScanning,
		WindowStart:        w.from,
		Totals:             &model.TestHealthTotals{},
		SharedProblems:     []*model.HealthFingerprint{},
		Slowest:            []*model.SlowTest{},
		SlowedDown:         []*model.SlowTest{},
		Flaky:              []*model.FlakyTest{},
		Crashing:           []*model.CrashingTest{},
		TestSpecificErrors: []*model.TargetFingerprint{},
	}
	names, source, sources, err := s.scope(ctx, w, args.Source)
	if err != nil {
		return nil, err
	}
	if sources != nil {
		result.Sources = sources
	}
	if source == "" {
		return result, nil
	}
	result.Source = &source
	result.LogScanning = s.logScanning(source)
	q := s.db.Sqlc()

	stats, err := s.labelStats(ctx, names, w, source, prefix, pgtype.Text{})
	if err != nil {
		return nil, err
	}
	totals := result.Totals
	totals.Labels = len(stats)
	for _, st := range stats {
		totals.TestTimeMs += float64(st.row.TotalMs)
		if st.row.FlakyDays > 0 {
			totals.FlakyLabels++
		}
		if st.row.Crashes > 0 {
			totals.CrashingLabels++
		}
	}

	slowest := top(stats, limit, nil, func(a, b *labelStats) bool { return a.row.TotalMs > b.row.TotalMs })
	slowedDown := top(stats, limit, slowedDown, func(a, b *labelStats) bool {
		return increase(a) > increase(b)
	})
	flaky := top(stats, limit, func(st *labelStats) bool { return st.row.FlakyDays > 0 }, func(a, b *labelStats) bool {
		if a.row.FlakyDays != b.row.FlakyDays {
			return a.row.FlakyDays > b.row.FlakyDays
		}
		if a.row.FlakyRuns != b.row.FlakyRuns {
			return a.row.FlakyRuns > b.row.FlakyRuns
		}
		return a.row.Failed > b.row.Failed
	})
	crashing := top(stats, limit, func(st *labelStats) bool { return st.row.Crashes > 0 }, func(a, b *labelStats) bool {
		return a.row.Crashes > b.row.Crashes
	})

	labelSet := map[string]bool{}
	for _, list := range [][]*labelStats{slowest, slowedDown, flaky, crashing} {
		for _, st := range list {
			labelSet[st.row.Label] = true
		}
	}
	daily, err := s.daily(ctx, names, w, source, labelSet)
	if err != nil {
		return nil, err
	}
	for _, st := range slowest {
		result.Slowest = append(result.Slowest, slowTest(st, daily[st.row.Label]))
	}
	for _, st := range slowedDown {
		result.SlowedDown = append(result.SlowedDown, slowTest(st, daily[st.row.Label]))
	}
	for _, st := range flaky {
		result.Flaky = append(result.Flaky, flakyTest(st, daily[st.row.Label]))
	}
	for _, st := range crashing {
		result.Crashing = append(result.Crashing, crashingTest(st, daily[st.row.Label]))
	}

	shared, err := q.ListTestHealthSharedFingerprints(ctx, sqlc.ListTestHealthSharedFingerprintsParams{
		InstanceNames: names,
		FromDay:       pgDate(w.from),
		ToDay:         pgDate(w.to),
		Source:        source,
		PathPrefix:    prefix,
		MinTargets:    int64(s.cfg.SharedMinTargets),
		Lim:           int32(limit),
	})
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to list shared test health fingerprints")
	}
	for _, row := range shared {
		fp, err := healthFingerprint(fingerprintFields{
			Hash: row.Hash, Kind: row.Kind, ExceptionType: row.ExceptionType,
			NormalizedMessage: row.NormalizedMessage, TopFrame: row.TopFrame, Excerpt: row.Excerpt,
			Bad: row.Bad, FirstSeen: row.FirstSeen, LastSeen: row.LastSeen, Targets: row.Targets,
			RunsWith: row.RunsWith, Occurrences: row.Occurrences, RetryLines: row.RetryLines,
			ExampleInvocationID: row.ExampleInvocationID, ExampleLabels: row.ExampleLabels,
		})
		if err != nil {
			return nil, err
		}
		result.SharedProblems = append(result.SharedProblems, fp)
	}
	if len(shared) > 0 {
		totals.SharedProblems = int(shared[0].Total)
	}

	specific, err := q.ListTestHealthSpecificFingerprints(ctx, sqlc.ListTestHealthSpecificFingerprintsParams{
		InstanceNames: names,
		FromDay:       pgDate(w.from),
		ToDay:         pgDate(w.to),
		Source:        source,
		PathPrefix:    prefix,
		MinTargets:    int64(s.cfg.SharedMinTargets),
		Lim:           int32(limit),
	})
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to list test specific fingerprints")
	}
	for _, row := range specific {
		fp, err := healthFingerprint(fingerprintFields{
			Hash: row.Hash, Kind: row.Kind, ExceptionType: row.ExceptionType,
			NormalizedMessage: row.NormalizedMessage, TopFrame: row.TopFrame, Excerpt: row.Excerpt,
			Bad: row.Bad, FirstSeen: row.FirstSeen, LastSeen: row.LastSeen, Targets: row.Targets,
			RunsWith: row.RunsWith, Occurrences: row.Occurrences, RetryLines: row.RetryLines,
			ExampleInvocationID: row.ExampleInvocationID, ExampleLabels: row.ExampleLabels,
		})
		if err != nil {
			return nil, err
		}
		result.TestSpecificErrors = append(result.TestSpecificErrors, &model.TargetFingerprint{
			Label:       row.Label,
			Fingerprint: fp,
			RunsWith:    int(row.LabelRunsWith),
			Occurrences: int(row.LabelOccurrences),
			Shared:      false,
		})
	}

	bad, err := q.CountTestHealthLabelsWithBadFingerprints(ctx, sqlc.CountTestHealthLabelsWithBadFingerprintsParams{
		InstanceNames: names,
		FromDay:       pgDate(w.from),
		ToDay:         pgDate(w.to),
		Source:        source,
		PathPrefix:    prefix,
	})
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to count labels with bad fingerprints")
	}
	totals.LabelsWithBadExceptions = int(bad)
	return result, nil
}

// Target returns the test health of one label, or nil if it has no data
// in the window.
func (s *Service) Target(ctx context.Context, args TargetArgs) (*model.TargetHealth, error) {
	w := s.window(args.WindowDays)
	names, source, _, err := s.scope(ctx, w, args.Source)
	if err != nil || source == "" {
		return nil, err
	}
	stats, err := s.labelStats(ctx, names, w, source, "", pgtype.Text{String: args.Label, Valid: true})
	if err != nil {
		return nil, err
	}
	var st *labelStats
	if len(stats) > 0 {
		st = stats[0]
	}
	rows, err := s.db.Sqlc().ListTestHealthLabelFingerprints(ctx, sqlc.ListTestHealthLabelFingerprintsParams{
		InstanceNames: names,
		FromDay:       pgDate(w.from),
		ToDay:         pgDate(w.to),
		Source:        source,
		Label:         args.Label,
		Lim:           targetFingerprintLimit,
	})
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to list test health fingerprints of label")
	}
	if st == nil && len(rows) == 0 {
		return nil, nil
	}

	result := &model.TargetHealth{
		Label:        args.Label,
		Source:       &source,
		LogScanning:  s.logScanning(source),
		Daily:        []*model.DailyPoint{},
		Runs:         []*model.TestRun{},
		Fingerprints: []*model.TargetFingerprint{},
	}
	if st != nil {
		runs, err := s.runs(ctx, names, w, source, args.Label)
		if err != nil {
			return nil, err
		}
		result.Runs, result.RunsTruncated, result.CachedRuns = runs.runs, runs.truncated, runs.cached
	}
	if st != nil {
		daily, err := s.daily(ctx, names, w, source, map[string]bool{args.Label: true})
		if err != nil {
			return nil, err
		}
		points := daily[args.Label]
		if points != nil {
			result.Daily = points
		}
		result.Slow = slowTest(st, points)
		if st.row.FlakyDays > 0 {
			result.Flaky = flakyTest(st, points)
		}
		if st.row.Crashes > 0 {
			result.Crashing = crashingTest(st, points)
		}
	}
	for _, row := range rows {
		fp, err := healthFingerprint(fingerprintFields{
			Hash: row.Hash, Kind: row.Kind, ExceptionType: row.ExceptionType,
			NormalizedMessage: row.NormalizedMessage, TopFrame: row.TopFrame, Excerpt: row.Excerpt,
			Bad: row.Bad, FirstSeen: row.FirstSeen, LastSeen: row.LastSeen, Targets: row.Targets,
			RunsWith: row.RunsWith, Occurrences: row.Occurrences, RetryLines: row.RetryLines,
			ExampleInvocationID: row.ExampleInvocationID, ExampleLabels: row.ExampleLabels,
		})
		if err != nil {
			return nil, err
		}
		result.Fingerprints = append(result.Fingerprints, &model.TargetFingerprint{
			Label:       args.Label,
			Fingerprint: fp,
			RunsWith:    int(row.LabelRunsWith),
			Occurrences: int(row.LabelOccurrences),
			Shared:      row.Targets >= int64(s.cfg.SharedMinTargets),
		})
	}
	return result, nil
}

// scope returns the instance names the caller may see, the sources with
// data in the window and the source to report on. source is empty if
// there is nothing to report.
func (s *Service) scope(ctx context.Context, w window, requested *string) (names []string, source string, sources []string, err error) {
	names, err = authorizedInstanceNames(ctx, s.db)
	if err != nil || len(names) == 0 {
		return nil, "", nil, err
	}
	rows, err := s.db.Sqlc().ListTestHealthSources(ctx, sqlc.ListTestHealthSourcesParams{
		InstanceNames: names,
		FromDay:       pgDate(w.from),
		ToDay:         pgDate(w.to),
	})
	if err != nil {
		return nil, "", nil, util.StatusWrap(err, "Failed to list test health sources")
	}
	sources = make([]string, 0, len(rows))
	for _, row := range rows {
		sources = append(sources, row.Source)
	}
	// Byte order, independent of the database collation.
	sort.Strings(sources)
	switch {
	case requested != nil && *requested != "":
		source = *requested
	case s.cfg.PageDefaultSource != "":
		source = s.cfg.PageDefaultSource
	case s.cfg.LogScanning && len(s.cfg.LogScanningSources) > 0:
		// Open on a source whose logs are scanned.
		source = s.cfg.LogScanningSources[0]
	case len(rows) > 0:
		// The source with the most runs in the window. Flakiness is
		// judged within a source, so sources are never mixed.
		source = rows[0].Source
	}
	return names, source, sources, nil
}

// NormalizePathPrefix turns a path filter into the package prefix the
// queries match at a package boundary: a trailing "/...", "/" or ":" is
// removed, so "//pkg/...", "//pkg/", "//pkg:" and "//pkg" are the same
// filter. The queries match a label equal to the prefix, or continuing it
// with '/' or ':', so "//pkg" selects "//pkg:test" and "//pkg/sub:test"
// but not "//pkg-other:test".
func NormalizePathPrefix(prefix string) string {
	if p := strings.TrimSuffix(prefix, "/..."); p != prefix {
		return p
	}
	if strings.HasSuffix(prefix, "/") || strings.HasSuffix(prefix, ":") {
		return prefix[:len(prefix)-1]
	}
	return prefix
}

// authorizedInstanceNames returns the names of the instance names the
// caller may see. It applies the same rules as the ent privacy policies
// (see ent/authschema): everything when authorization is bypassed, the
// instance names the DbAuthService authorizes otherwise, and nothing
// without a DbAuthService.
func authorizedInstanceNames(ctx context.Context, db database.Client) ([]string, error) {
	if dbauthservice.BypassDbAuthServiceFromContext(ctx) {
		names, err := db.Ent().InstanceName.Query().Select("name").Strings(ctx)
		if err != nil {
			return nil, util.StatusWrap(err, "Failed to list instance names")
		}
		return names, nil
	}
	authService := dbauthservice.FromContext(ctx)
	if authService == nil {
		return nil, nil
	}
	authorized := authService.GetAuthorizedInstanceNames(ctx)
	names := make([]string, 0, len(authorized))
	for _, name := range authorized {
		if s, ok := name.(string); ok {
			names = append(names, s)
		}
	}
	return names, nil
}

// labelStats returns the stats of the labels matching prefix, or of label
// only when it is set.
func (s *Service) labelStats(ctx context.Context, names []string, w window, source, prefix string, label pgtype.Text) ([]*labelStats, error) {
	rows, err := s.db.Sqlc().ListTestHealthLabelStats(ctx, sqlc.ListTestHealthLabelStatsParams{
		InstanceNames: names,
		FromDay:       pgDate(w.from),
		ToDay:         pgDate(w.to),
		RecentFrom:    pgDate(w.recentFrom),
		Source:        source,
		PathPrefix:    prefix,
		Label:         label,
	})
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to list test health label stats")
	}
	stats := make([]*labelStats, 0, len(rows))
	for _, row := range rows {
		st := &labelStats{row: row}
		if st.recent, err = decodeHistogram(row.RecentHistogram); err != nil {
			return nil, err
		}
		if st.earlier, err = decodeHistogram(row.EarlierHistogram); err != nil {
			return nil, err
		}
		st.all = store.Merge(st.recent, st.earlier)
		stats = append(stats, st)
	}
	return stats, nil
}

// daily returns the daily points of the given labels, oldest first.
func (s *Service) daily(ctx context.Context, names []string, w window, source string, labelSet map[string]bool) (map[string][]*model.DailyPoint, error) {
	result := map[string][]*model.DailyPoint{}
	if len(labelSet) == 0 {
		return result, nil
	}
	labels := make([]string, 0, len(labelSet))
	for label := range labelSet {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	rows, err := s.db.Sqlc().ListTestHealthDailyForLabels(ctx, sqlc.ListTestHealthDailyForLabelsParams{
		InstanceNames: names,
		FromDay:       pgDate(w.from),
		ToDay:         pgDate(w.to),
		Source:        source,
		Labels:        labels,
	})
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to list test health daily rollups")
	}
	// Rows are ordered by label and day; rows of different instance names
	// for the same label and day are merged.
	type point struct {
		model.DailyPoint
		hist store.Histogram
	}
	var points []*point
	var labelsOf []string
	for _, row := range rows {
		hist, err := decodeHistogram(row.DurationHistogram)
		if err != nil {
			return nil, err
		}
		n := len(points)
		if n == 0 || labelsOf[n-1] != row.Label || !points[n-1].Day.Equal(row.Day.Time) {
			points = append(points, &point{DailyPoint: model.DailyPoint{Day: row.Day.Time}})
			labelsOf = append(labelsOf, row.Label)
			n++
		}
		p := points[n-1]
		p.Runs += int(row.UncachedRuns)
		p.Passed += int(row.Passed)
		p.Failed += int(row.Failed)
		p.Flaky += int(row.Flaky)
		p.Crashes += int(row.Crashes)
		p.ErrorLines += int(row.ErrorLines)
		p.hist = store.Merge(p.hist, hist)
	}
	for i, p := range points {
		dp := p.DailyPoint
		dp.MedianMs = median(p.hist)
		result[labelsOf[i]] = append(result[labelsOf[i]], &dp)
	}
	return result, nil
}

// top returns up to limit stats that pass keep (all if keep is nil),
// ordered by less and then by label.
func top(stats []*labelStats, limit int, keep func(*labelStats) bool, less func(a, b *labelStats) bool) []*labelStats {
	var out []*labelStats
	for _, st := range stats {
		if keep == nil || keep(st) {
			out = append(out, st)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if less(out[i], out[j]) {
			return true
		}
		if less(out[j], out[i]) {
			return false
		}
		return out[i].row.Label < out[j].row.Label
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// slowedDown reports whether the median of the recent days is at least
// SlowdownMinRatio times, and more than SlowdownMinIncreaseMs above, the
// median of the earlier days, with SlowdownMinRuns runs on each side.
func slowedDown(st *labelStats) bool {
	if st.row.RecentRuns < SlowdownMinRuns || st.row.EarlierRuns < SlowdownMinRuns {
		return false
	}
	recent, ok1 := st.recent.Median()
	earlier, ok2 := st.earlier.Median()
	if !ok1 || !ok2 {
		return false
	}
	return recent >= SlowdownMinRatio*earlier && recent-earlier > SlowdownMinIncreaseMs
}

// increase is the difference between the recent and the earlier median.
func increase(st *labelStats) float64 {
	recent, _ := st.recent.Median()
	earlier, _ := st.earlier.Median()
	return recent - earlier
}

func slowTest(st *labelStats, daily []*model.DailyPoint) *model.SlowTest {
	return &model.SlowTest{
		Label:           st.row.Label,
		Runs:            int(st.row.Runs),
		TotalMs:         float64(st.row.TotalMs),
		MedianMs:        median(st.all),
		EarlierMedianMs: median(st.earlier),
		RecentMedianMs:  median(st.recent),
		Daily:           orEmpty(daily),
	}
}

func flakyTest(st *labelStats, daily []*model.DailyPoint) *model.FlakyTest {
	return &model.FlakyTest{
		Label:     st.row.Label,
		Runs:      int(st.row.Runs),
		FlakyDays: int(st.row.FlakyDays),
		FlakyRuns: int(st.row.FlakyRuns),
		Failed:    int(st.row.Failed),
		Daily:     orEmpty(daily),
	}
}

func crashingTest(st *labelStats, daily []*model.DailyPoint) *model.CrashingTest {
	return &model.CrashingTest{
		Label:    st.row.Label,
		Runs:     int(st.row.Runs),
		Crashes:  int(st.row.Crashes),
		Timeouts: int(st.row.Timeouts),
		Daily:    orEmpty(daily),
	}
}

func orEmpty(daily []*model.DailyPoint) []*model.DailyPoint {
	if daily == nil {
		return []*model.DailyPoint{}
	}
	return daily
}

// fingerprintFields are the columns the fingerprint queries have in
// common.
type fingerprintFields struct {
	Hash                                                      []byte
	Kind, ExceptionType, NormalizedMessage, TopFrame, Excerpt string
	Bad                                                       bool
	FirstSeen, LastSeen                                       pgtype.Timestamptz
	Targets, RunsWith, Occurrences, RetryLines                int64
	ExampleInvocationID                                       pgtype.UUID
	ExampleLabels                                             []byte
}

func healthFingerprint(row fingerprintFields) (*model.HealthFingerprint, error) {
	exampleLabels := []string{}
	if len(row.ExampleLabels) > 0 {
		if err := json.Unmarshal(row.ExampleLabels, &exampleLabels); err != nil {
			return nil, util.StatusWrap(err, "Failed to decode example labels")
		}
		if exampleLabels == nil {
			exampleLabels = []string{}
		}
	}
	fp := &model.HealthFingerprint{
		ID:            hex.EncodeToString(row.Hash),
		Kind:          row.Kind,
		ExceptionType: optionalString(row.ExceptionType),
		Message:       row.NormalizedMessage,
		TopFrame:      optionalString(row.TopFrame),
		Bad:           row.Bad,
		Excerpt:       row.Excerpt,
		Targets:       int(row.Targets),
		RunsWith:      int(row.RunsWith),
		Occurrences:   int(row.Occurrences),
		RetryLines:    int(row.RetryLines),
		FirstSeen:     row.FirstSeen.Time,
		LastSeen:      row.LastSeen.Time,
		ExampleLabels: exampleLabels,
	}
	if row.ExampleInvocationID.Valid {
		id := uuid.UUID(row.ExampleInvocationID.Bytes).String()
		fp.ExampleInvocationID = &id
	}
	return fp, nil
}

// decodeHistogram decodes a duration histogram stored as a JSON array.
// Missing buckets count as zero.
func decodeHistogram(data []byte) (store.Histogram, error) {
	var h store.Histogram
	if len(data) == 0 {
		return h, nil
	}
	var counts []int64
	if err := json.Unmarshal(data, &counts); err != nil {
		return h, util.StatusWrap(err, "Failed to decode duration histogram")
	}
	if len(counts) > store.HistogramBuckets {
		return h, fmt.Errorf("duration histogram has %d buckets, expected at most %d", len(counts), store.HistogramBuckets)
	}
	for i, c := range counts {
		h[i] = int32(c)
	}
	return h, nil
}

func median(h store.Histogram) *float64 {
	ms, ok := h.Median()
	if !ok {
		return nil
	}
	return &ms
}

func optionalString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func pgDate(t time.Time) pgtype.Date {
	return pgtype.Date{Time: t, Valid: true}
}
