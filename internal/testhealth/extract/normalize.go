package extract

import (
	"regexp"
	"strings"
)

var normalizers = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d(?:[.,]\d+)?(?:Z|[+-]\d\d:?\d\d)?`), "<ts>"},
	{regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`), "<uuid>"},
	{regexp.MustCompile(`"[^"]*"`), "<str>"},
	// Single quotes only open a string after a non-alphanumeric, so
	// apostrophes inside words do not pair up.
	{regexp.MustCompile(`(^|[^A-Za-z0-9])'[^']*'`), "${1}<str>"},
	{regexp.MustCompile(`\[[^\]\[]*\d[^\]\[]*\]`), "[<thread>]"},
	{regexp.MustCompile(`(?:[A-Za-z]:)?(?:/[\w.@+~-]+){2,}/?`), "<path>"},
	// The value of a key=value pair (name=foo-cache, host=db-1:5432),
	// up to a space or a closing delimiter. The key is kept.
	{regexp.MustCompile(`\b([A-Za-z_][\w.-]*)=[^\s,;)\]}>]+`), "${1}=<v>"},
}

var (
	hexRe = regexp.MustCompile(`\b(?:0[xX][0-9a-fA-F]+|[0-9a-fA-F]{6,})\b`)
	numRe = regexp.MustCompile(`\d+(?:\.\d+)?`)
	spRe  = regexp.MustCompile(`\s+`)
)

// Normalize replaces the volatile parts of a message (timestamps, UUIDs,
// quoted strings, bracketed thread names, paths, values of key=value pairs,
// hex values and numbers) with placeholders so that equivalent messages
// compare equal.
func Normalize(s string) string {
	if len(s) > maxLineBytes {
		s = s[:maxLineBytes]
	}
	for _, n := range normalizers {
		s = n.re.ReplaceAllString(s, n.repl)
	}
	s = hexRe.ReplaceAllStringFunc(s, func(m string) string {
		// Plain words made of a-f (such as "decade") are not hex values.
		if strings.ContainsAny(m, "0123456789") {
			return "<hex>"
		}
		return m
	})
	s = numRe.ReplaceAllString(s, "<n>")
	return strings.TrimSpace(spRe.ReplaceAllString(s, " "))
}
