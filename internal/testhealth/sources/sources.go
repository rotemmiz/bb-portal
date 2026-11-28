// Package sources classifies invocations into build sources (for example
// "main", "ci" or "local"). Rollups are kept per source, so that a flaky test
// is judged within the kind of build it ran in.
package sources

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/buildbarn/bb-portal/internal/database/sqlc"
)

// Rule assigns the source Name to invocations it matches.
type Rule struct {
	Name string
	// Field selects what is matched: "invocation_tag:<key>",
	// "build_tag:<key>", "username", "hostname" or "option:<name>". For
	// options, the name may be given with or without leading dashes.
	Field string
	// Re is matched against the value. A nil Re only requires the tag or
	// option to be present.
	Re *regexp.Regexp
}

// Classifier determines the source of an invocation.
type Classifier struct {
	Rules []Rule
	// Default is the source of invocations matching no rule. The empty
	// string means such invocations are skipped.
	Default string
}

type keyValue struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type commandLine struct {
	Options []struct {
		Option string `json:"option"`
		Value  string `json:"value"`
	} `json:"options"`
}

// Source returns the source of an invocation, and false if it is to be
// skipped. The first matching rule wins.
func (c Classifier) Source(in sqlc.GetInvocationSourceInputsRow) (string, bool) {
	var invocationTags, buildTags []keyValue
	_ = json.Unmarshal(in.InvocationTags, &invocationTags)
	_ = json.Unmarshal(in.BuildTags, &buildTags)
	var cl commandLine
	_ = json.Unmarshal(in.CommandLine, &cl)

	for _, rule := range c.Rules {
		if rule.matches(in, invocationTags, buildTags, cl) {
			return rule.Name, true
		}
	}
	if c.Default != "" {
		return c.Default, true
	}
	return "", false
}

func (r Rule) matchValue(v string) bool {
	return r.Re == nil || r.Re.MatchString(v)
}

func (r Rule) matches(in sqlc.GetInvocationSourceInputsRow, invocationTags, buildTags []keyValue, cl commandLine) bool {
	switch {
	case r.Field == "username":
		return r.matchValue(in.Username)
	case r.Field == "hostname":
		return r.matchValue(in.Hostname)
	case strings.HasPrefix(r.Field, "invocation_tag:"):
		return r.anyTag(invocationTags, strings.TrimPrefix(r.Field, "invocation_tag:"))
	case strings.HasPrefix(r.Field, "build_tag:"):
		return r.anyTag(buildTags, strings.TrimPrefix(r.Field, "build_tag:"))
	case strings.HasPrefix(r.Field, "option:"):
		name := strings.TrimLeft(strings.TrimPrefix(r.Field, "option:"), "-")
		for _, o := range cl.Options {
			if strings.TrimLeft(o.Option, "-") == name && r.matchValue(o.Value) {
				return true
			}
		}
	}
	return false
}

func (r Rule) anyTag(tags []keyValue, key string) bool {
	for _, t := range tags {
		if t.Key == key && r.matchValue(t.Value) {
			return true
		}
	}
	return false
}
