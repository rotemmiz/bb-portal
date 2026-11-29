package analyzer

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/buildbarn/bb-portal/internal/testhealth/extract"
	"github.com/buildbarn/bb-portal/internal/testhealth/sources"
	"github.com/buildbarn/bb-portal/pkg/proto/configuration/bb_portal"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

// Defaults for zero configuration values.
const (
	DefaultScanInterval          = time.Minute
	DefaultGracePeriod           = 2 * time.Minute
	DefaultBackfillWindow        = 7 * 24 * time.Hour
	DefaultRollupRetention       = 30 * 24 * time.Hour
	DefaultMaxLogBytes           = 10 << 20
	DefaultConcurrency           = 8
	DefaultMaxFingerprintsPerLog = 50
	DefaultLogReadTimeout        = 2 * time.Minute
)

// Config configures an Analyzer. Use ConfigFromProto to build one from the
// application configuration; zero values in a hand-built Config are
// replaced by the defaults in New.
type Config struct {
	ScanInterval    time.Duration
	GracePeriod     time.Duration
	BackfillWindow  time.Duration
	RollupRetention time.Duration

	// Classifier assigns sources to invocations.
	Classifier sources.Classifier

	// MaxLogBytes caps the bytes read from one log.
	MaxLogBytes int64
	// Concurrency bounds the logs read concurrently per invocation.
	Concurrency int
	// LogReadTimeout bounds the time spent reading one log. A log that
	// takes longer is counted as a read error.
	LogReadTimeout time.Duration
	// MaxLogsPerInvocation bounds the distinct logs read per invocation.
	// Zero means unlimited.
	MaxLogsPerInvocation int
	// LogSources are the sources whose logs are scanned. Empty means all.
	LogSources []string
	// Extract configures the log extractor.
	Extract extract.Options
}

func (c *Config) applyDefaults() {
	if c.ScanInterval <= 0 {
		c.ScanInterval = DefaultScanInterval
	}
	if c.GracePeriod <= 0 {
		c.GracePeriod = DefaultGracePeriod
	}
	if c.BackfillWindow <= 0 {
		c.BackfillWindow = DefaultBackfillWindow
	}
	if c.RollupRetention <= 0 {
		c.RollupRetention = DefaultRollupRetention
	}
	if c.MaxLogBytes <= 0 {
		c.MaxLogBytes = DefaultMaxLogBytes
	}
	if c.Concurrency <= 0 {
		c.Concurrency = DefaultConcurrency
	}
	if c.LogReadTimeout <= 0 {
		c.LogReadTimeout = DefaultLogReadTimeout
	}
	if c.Extract.FrameworkPrefixes == nil {
		c.Extract.FrameworkPrefixes = extract.DefaultOptions().FrameworkPrefixes
	}
	if c.Extract.MaxFingerprints <= 0 {
		c.Extract.MaxFingerprints = DefaultMaxFingerprintsPerLog
	}
}

// ConfigFromProto validates the test health configuration and converts it
// into a Config. Zero values mean the defaults. Configured framework
// prefixes and bad exception types are added to the extractor's built-in
// ones; they never replace them.
func ConfigFromProto(p *bb_portal.TestHealthConfiguration) (Config, error) {
	var c Config
	var err error
	for _, d := range []struct {
		name string
		in   *durationpb.Duration
		out  *time.Duration
	}{
		{"scan_interval", p.GetScanInterval(), &c.ScanInterval},
		{"grace_period", p.GetGracePeriod(), &c.GracePeriod},
		{"backfill_window", p.GetBackfillWindow(), &c.BackfillWindow},
		{"rollup_retention", p.GetRollupRetention(), &c.RollupRetention},
	} {
		if *d.out, err = duration(d.name, d.in); err != nil {
			return Config{}, err
		}
	}

	for i, r := range p.GetSources() {
		rule, err := sourceRule(r)
		if err != nil {
			return Config{}, status.Errorf(codes.InvalidArgument, "Invalid test health source rule %d: %s", i, err)
		}
		c.Classifier.Rules = append(c.Classifier.Rules, rule)
	}
	c.Classifier.Default = p.GetDefaultSource()

	ls := p.GetLogScanning()
	if ls.GetMaxLogBytes() < 0 || ls.GetConcurrency() < 0 || ls.GetMaxLogsPerInvocation() < 0 || ls.GetMaxFingerprintsPerLog() < 0 {
		return Config{}, status.Error(codes.InvalidArgument, "Test health log scanning limits must not be negative")
	}
	c.MaxLogBytes = ls.GetMaxLogBytes()
	c.Concurrency = int(ls.GetConcurrency())
	c.MaxLogsPerInvocation = int(ls.GetMaxLogsPerInvocation())
	c.LogSources = append([]string(nil), ls.GetSources()...)

	c.Extract = extract.DefaultOptions()
	c.Extract.FrameworkPrefixes = append(c.Extract.FrameworkPrefixes, ls.GetFrameworkPrefixes()...)
	c.Extract.ExtraBadTypes = append(c.Extract.ExtraBadTypes, ls.GetExtraBadTypes()...)
	if n := ls.GetMaxFingerprintsPerLog(); n > 0 {
		c.Extract.MaxFingerprints = int(n)
	}
	for _, s := range ls.GetIgnorePatterns() {
		re, err := regexp.Compile(s)
		if err != nil {
			return Config{}, status.Errorf(codes.InvalidArgument, "Invalid test health ignore pattern %q: %s", s, err)
		}
		c.Extract.IgnorePatterns = append(c.Extract.IgnorePatterns, re)
	}

	c.applyDefaults()
	if c.BackfillWindow <= c.GracePeriod {
		return Config{}, status.Errorf(codes.InvalidArgument,
			"Test health backfill_window (%s) must be longer than grace_period (%s), or nothing is ever scanned", c.BackfillWindow, c.GracePeriod)
	}
	if c.BackfillWindow > c.RollupRetention {
		return Config{}, status.Errorf(codes.InvalidArgument,
			"Test health backfill_window (%s) must not be longer than rollup_retention (%s), or rollups are deleted soon after being written", c.BackfillWindow, c.RollupRetention)
	}
	known := func(name string) bool {
		return name == c.Classifier.Default || slices.ContainsFunc(c.Classifier.Rules, func(r sources.Rule) bool { return r.Name == name })
	}
	for _, name := range c.LogSources {
		if !known(name) {
			return Config{}, status.Errorf(codes.InvalidArgument,
				"Test health log scanning source %q is neither the name of a source rule nor the default source", name)
		}
	}
	// Not used by the analyzer, but validated here so that a typo is
	// reported at start-up rather than opening the pages on no data.
	if name := p.GetPageDefaultSource(); name != "" && !known(name) {
		return Config{}, status.Errorf(codes.InvalidArgument,
			"Test health page_default_source %q is neither the name of a source rule nor the default source", name)
	}
	return c, nil
}

func duration(name string, d *durationpb.Duration) (time.Duration, error) {
	if d == nil {
		return 0, nil
	}
	if err := d.CheckValid(); err != nil {
		return 0, status.Errorf(codes.InvalidArgument, "Invalid test health %s: %s", name, err)
	}
	if d.AsDuration() < 0 {
		return 0, status.Errorf(codes.InvalidArgument, "Test health %s must not be negative", name)
	}
	return d.AsDuration(), nil
}

// sourceRule validates a source rule. The accepted field forms must match
// those understood by sources.Rule; anything else would silently never
// match.
func sourceRule(r *bb_portal.TestHealthConfiguration_SourceRule) (sources.Rule, error) {
	if r.GetName() == "" {
		return sources.Rule{}, status.Error(codes.InvalidArgument, "name is empty")
	}
	field := r.GetField()
	switch {
	case field == "username", field == "hostname":
	case hasKey(field, "invocation_tag:"), hasKey(field, "build_tag:"):
	case hasKey(field, "option:") && strings.TrimLeft(strings.TrimPrefix(field, "option:"), "-") != "":
	default:
		return sources.Rule{}, status.Errorf(codes.InvalidArgument,
			`field %q of source %q is not one of "invocation_tag:<key>", "build_tag:<key>", "username", "hostname" or "option:<name>"`,
			field, r.GetName())
	}
	rule := sources.Rule{Name: r.GetName(), Field: field}
	if r.GetRegex() != "" {
		re, err := regexp.Compile(r.GetRegex())
		if err != nil {
			return sources.Rule{}, status.Errorf(codes.InvalidArgument, "regex of source %q: %s", r.GetName(), err)
		}
		rule.Re = re
	}
	return rule, nil
}

func hasKey(field, prefix string) bool {
	return strings.HasPrefix(field, prefix) && len(field) > len(prefix)
}
