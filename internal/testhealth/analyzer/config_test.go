package analyzer_test

import (
	"testing"
	"time"

	"github.com/buildbarn/bb-portal/internal/testhealth/analyzer"
	"github.com/buildbarn/bb-portal/internal/testhealth/extract"
	"github.com/buildbarn/bb-portal/pkg/proto/configuration/bb_portal"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestConfigDefaults(t *testing.T) {
	c, err := analyzer.ConfigFromProto(&bb_portal.TestHealthConfiguration{})
	require.NoError(t, err)
	require.Equal(t, time.Minute, c.ScanInterval)
	require.Equal(t, 2*time.Minute, c.GracePeriod)
	require.Equal(t, 7*24*time.Hour, c.BackfillWindow)
	require.Equal(t, 30*24*time.Hour, c.RollupRetention)
	require.EqualValues(t, 10<<20, c.MaxLogBytes)
	require.Equal(t, 8, c.Concurrency)
	require.Equal(t, 0, c.MaxLogsPerInvocation)
	require.Equal(t, 50, c.Extract.MaxFingerprints)
	require.Equal(t, extract.DefaultOptions().FrameworkPrefixes, c.Extract.FrameworkPrefixes)
	require.Empty(t, c.LogSources)
}

func TestConfigFromProto(t *testing.T) {
	c, err := analyzer.ConfigFromProto(&bb_portal.TestHealthConfiguration{
		ScanInterval:      durationpb.New(5 * time.Minute),
		DefaultSource:     "local",
		PageDefaultSource: "main",
		Sources: []*bb_portal.TestHealthConfiguration_SourceRule{
			{Name: "main", Field: "invocation_tag:job", Regex: "^main$"},
			{Name: "ci", Field: "build_tag:ci"},
			{Name: "opt", Field: "option:--remote_instance_name", Regex: "x"},
			{Name: "user", Field: "username", Regex: "bot"},
			{Name: "host", Field: "hostname"},
		},
		LogScanning: &bb_portal.TestHealthConfiguration_LogScanning{
			MaxLogBytes:           1024,
			Concurrency:           2,
			MaxLogsPerInvocation:  7,
			MaxFingerprintsPerLog: 3,
			Sources:               []string{"main"},
			IgnorePatterns:        []string{"^noise"},
			FrameworkPrefixes:     []string{"org.example.framework."},
			ExtraBadTypes:         []string{"MyBadError"},
		},
	})
	require.NoError(t, err)
	require.Equal(t, 5*time.Minute, c.ScanInterval)
	require.Equal(t, "local", c.Classifier.Default)
	require.Len(t, c.Classifier.Rules, 5)
	require.Nil(t, c.Classifier.Rules[1].Re)
	require.True(t, c.Classifier.Rules[0].Re.MatchString("main"))
	require.EqualValues(t, 1024, c.MaxLogBytes)
	require.Equal(t, 2, c.Concurrency)
	require.Equal(t, 7, c.MaxLogsPerInvocation)
	require.Equal(t, 3, c.Extract.MaxFingerprints)
	require.Equal(t, []string{"main"}, c.LogSources)
	require.Len(t, c.Extract.IgnorePatterns, 1)
	// Prefixes and bad types are added to the built-in ones.
	defaults := extract.DefaultOptions().FrameworkPrefixes
	require.Len(t, c.Extract.FrameworkPrefixes, len(defaults)+1)
	require.Subset(t, c.Extract.FrameworkPrefixes, defaults)
	require.Contains(t, c.Extract.FrameworkPrefixes, "org.example.framework.")
	require.Equal(t, []string{"MyBadError"}, c.Extract.ExtraBadTypes)
}

func TestConfigRejectsInvalid(t *testing.T) {
	for name, cfg := range map[string]*bb_portal.TestHealthConfiguration{
		"UnknownField":     {Sources: []*bb_portal.TestHealthConfiguration_SourceRule{{Name: "x", Field: "branch"}}},
		"MisspelledPrefix": {Sources: []*bb_portal.TestHealthConfiguration_SourceRule{{Name: "x", Field: "invocation_tags:job"}}},
		"EmptyKey":         {Sources: []*bb_portal.TestHealthConfiguration_SourceRule{{Name: "x", Field: "build_tag:"}}},
		"EmptyOption":      {Sources: []*bb_portal.TestHealthConfiguration_SourceRule{{Name: "x", Field: "option:--"}}},
		"EmptyName":        {Sources: []*bb_portal.TestHealthConfiguration_SourceRule{{Field: "username"}}},
		"BadRegex":         {Sources: []*bb_portal.TestHealthConfiguration_SourceRule{{Name: "x", Field: "username", Regex: "("}}},
		"BadIgnorePattern": {LogScanning: &bb_portal.TestHealthConfiguration_LogScanning{IgnorePatterns: []string{"["}}},
		"NegativeLimit":    {LogScanning: &bb_portal.TestHealthConfiguration_LogScanning{Concurrency: -1}},
		"NegativeDuration": {GracePeriod: durationpb.New(-time.Minute)},
		"WindowNotAfterGrace": {
			BackfillWindow: durationpb.New(time.Hour),
			GracePeriod:    durationpb.New(time.Hour),
		},
		"WindowBeyondRetention": {
			BackfillWindow:  durationpb.New(40 * 24 * time.Hour),
			RollupRetention: durationpb.New(30 * 24 * time.Hour),
		},
		"UnknownPageDefaultSource": {
			Sources:           []*bb_portal.TestHealthConfiguration_SourceRule{{Name: "main", Field: "username"}},
			DefaultSource:     "local",
			PageDefaultSource: "mian",
		},
		"UnknownLogSource": {
			Sources:       []*bb_portal.TestHealthConfiguration_SourceRule{{Name: "main", Field: "username"}},
			DefaultSource: "local",
			LogScanning:   &bb_portal.TestHealthConfiguration_LogScanning{Sources: []string{"main", "mian"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := analyzer.ConfigFromProto(cfg)
			require.Error(t, err)
			require.Equal(t, codes.InvalidArgument, status.Code(err))
		})
	}
}

// TestConfigExample parses the example in config/portal.jsonnet (as JSON).
func TestConfigExample(t *testing.T) {
	var app bb_portal.ApplicationConfiguration
	require.NoError(t, protojson.Unmarshal([]byte(`{
		"testHealthConfiguration": {
			"scanInterval": "60s",
			"gracePeriod": "120s",
			"backfillWindow": "604800s",
			"rollupRetention": "2592000s",
			"sources": [
				{"name": "main", "field": "build_tag:branch", "regex": "^main$"},
				{"name": "ci", "field": "invocation_tag:job"}
			],
			"defaultSource": "local",
			"pageDefaultSource": "main",
			"logScanning": {
				"cas": {},
				"maxLogBytes": 10485760,
				"concurrency": 8,
				"sources": ["main", "ci"]
			}
		}
	}`), &app))
	c, err := analyzer.ConfigFromProto(app.TestHealthConfiguration)
	require.NoError(t, err)
	require.Equal(t, 7*24*time.Hour, c.BackfillWindow)
	require.Len(t, c.Classifier.Rules, 2)
	require.NotNil(t, app.TestHealthConfiguration.LogScanning.GetCas())
	require.Equal(t, "main", app.TestHealthConfiguration.GetPageDefaultSource())

	require.NoError(t, protojson.Unmarshal([]byte(`{"logScanning": {"byteStream": {"address": "localhost:8980"}}}`), app.TestHealthConfiguration))
	require.Equal(t, "localhost:8980", app.TestHealthConfiguration.LogScanning.GetByteStream().GetAddress())
}
