package sources_test

import (
	"regexp"
	"testing"

	"github.com/buildbarn/bb-portal/internal/database/sqlc"
	"github.com/buildbarn/bb-portal/internal/testhealth/sources"
	"github.com/stretchr/testify/require"
)

func inputs() sqlc.GetInvocationSourceInputsRow {
	return sqlc.GetInvocationSourceInputsRow{
		Username:       "alice",
		Hostname:       "host-1",
		InvocationTags: []byte(`[{"key":"job_name","value":"nightly-main"},{"key":"flavor","value":"x"}]`),
		BuildTags:      []byte(`[{"key":"branch","value":"feature/y"}]`),
		CommandLine:    []byte(`{"options":[{"option":"remote_executor","value":"grpc://exec"}]}`),
	}
}

func TestSourceFirstMatchWins(t *testing.T) {
	c := sources.Classifier{
		Rules: []sources.Rule{
			{Name: "main", Field: "invocation_tag:job_name", Re: regexp.MustCompile(`main`)},
			{Name: "ci", Field: "invocation_tag:job_name"},
			{Name: "branch", Field: "build_tag:branch", Re: regexp.MustCompile(`^feature/`)},
			{Name: "user", Field: "username", Re: regexp.MustCompile(`^alice$`)},
			{Name: "host", Field: "hostname", Re: regexp.MustCompile(`host`)},
			{Name: "opt", Field: "option:remote_executor", Re: regexp.MustCompile(`grpc`)},
		},
		Default: "local",
	}
	src, ok := c.Source(inputs())
	require.True(t, ok)
	require.Equal(t, "main", src)

	// Each field kind matches on its own.
	for field, want := range map[string]string{
		"invocation_tag:job_name":  "r",
		"build_tag:branch":         "r",
		"username":                 "r",
		"hostname":                 "r",
		"option:remote_executor":   "r",
		"option:--remote_executor": "r",
	} {
		c := sources.Classifier{Rules: []sources.Rule{{Name: want, Field: field}}}
		src, ok := c.Source(inputs())
		require.True(t, ok, field)
		require.Equal(t, want, src, field)
	}
	// Presence-only rule on a missing key does not match.
	c = sources.Classifier{Rules: []sources.Rule{{Name: "r", Field: "invocation_tag:absent"}}}
	_, ok = c.Source(inputs())
	require.False(t, ok)
}

func TestSourceDefaultSkip(t *testing.T) {
	rules := []sources.Rule{{Name: "main", Field: "username", Re: regexp.MustCompile(`^bob$`)}}

	src, ok := sources.Classifier{Rules: rules, Default: "local"}.Source(inputs())
	require.True(t, ok)
	require.Equal(t, "local", src)

	_, ok = sources.Classifier{Rules: rules}.Source(inputs())
	require.False(t, ok)

	// Malformed JSON inputs never match and never panic.
	bad := inputs()
	bad.InvocationTags = []byte(`nope`)
	bad.CommandLine = nil
	_, ok = sources.Classifier{Rules: []sources.Rule{
		{Name: "a", Field: "invocation_tag:job_name"},
		{Name: "b", Field: "option:remote_executor"},
		{Name: "c", Field: "unknown_field"},
	}}.Source(bad)
	require.False(t, ok)
}
