// Package extract finds errors, exceptions and crashes in test logs and
// groups them into stable fingerprints. It is a pure, streaming, line-oriented
// function of its input. Besides the current line (at most 8 KiB) and the
// current stack block (at most 40 excerpt lines), it holds the distinct
// fingerprints found so far, each with an excerpt of at most 4 KiB and a
// message of at most 8 KiB, up to 1000 or 20 times Options.MaxFingerprints,
// whichever is more; further distinct fingerprints are dropped. With the
// defaults that bounds the memory of one Extract call to about 12 MiB in the
// worst case, and usually far less, as messages are short.
//
// Terminal escape sequences (colours) are removed from each line before it is
// looked at. An error line immediately followed by the exception it logs
// gives one finding, the exception, with the error line kept at the start of
// its excerpt.
package extract

import (
	"bufio"
	"crypto/md5"
	"errors"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Options configure Extract.
type Options struct {
	// IgnorePatterns drop findings whose normalized text matches.
	IgnorePatterns []*regexp.Regexp
	// FrameworkPrefixes are stack frame prefixes skipped when choosing the
	// top frame of an exception.
	FrameworkPrefixes []string
	// ExtraBadTypes are additional exception types that indicate a bug.
	ExtraBadTypes []string
	// ExtraPatterns are additional line patterns producing findings.
	ExtraPatterns []Pattern
	// MaxFingerprints bounds the number of findings returned (the most
	// frequent are kept). Zero or less means no bound.
	MaxFingerprints int
}

// DefaultOptions returns the built-in configuration.
func DefaultOptions() Options {
	return Options{
		FrameworkPrefixes: append([]string(nil), defaultFrameworkPrefixes...),
		MaxFingerprints:   50,
	}
}

// Finding is one fingerprint found in a log.
type Finding struct {
	Hash          [16]byte
	Kind          Kind
	ExceptionType string
	// Message is the normalized message.
	Message  string
	TopFrame string
	// Bad is true for exception types that indicate a bug.
	Bad   bool
	Count int
	// RetryLines counts retry-like lines next to occurrences.
	RetryLines int
	// Excerpt is the first occurrence, at most 40 lines and 4 KiB.
	Excerpt string
}

// Result is the outcome of Extract.
type Result struct {
	Findings []Finding
	// ErrorLines counts error-level lines (not ignored), except those
	// immediately followed by the exception they log, which count as that
	// exception.
	ErrorLines int
	// Exceptions counts exception and panic occurrences (not ignored).
	Exceptions int
	// Crash is set when a crash marker or native crash report was seen.
	Crash     bool
	LinesRead int
	// Truncated is set when at least one line exceeded the line limit.
	Truncated bool
}

type entry struct {
	Finding
	seq int
}

// block is a multi-line construct being accumulated.
type block struct {
	lang      string // "at" (Java, Node), "py", "go", "cpp"
	kind      Kind
	typ, msg  string
	top       string
	frames    int
	start     int
	last      int
	excerpt   []string
	sawGo     bool   // go: goroutine header seen
	goFunc    string // go: function of the pending frame
	valid     bool
	cppSanitz bool
	// context is the error line that immediately preceded the block and
	// is recorded as part of it, or on its own if the block turns out not
	// to be an exception.
	context *pendingError
}

// pendingError is an error line whose recording waits for the next line,
// which may start the exception it logs.
type pendingError struct {
	line, msg string
	lineNo    int
}

type extractor struct {
	opts  Options
	res   Result
	found map[[16]byte]*entry
	seq   int
	line  int
	cur   *block
	// pending is the error line of the previous line, if any.
	pending *pendingError
	// Retry bookkeeping.
	lastRetry int
	retryUsed bool
	last      *entry
	lastEnd   int
}

// Extract reads r until EOF and returns the findings. The caller enforces the
// byte cap.
func Extract(r io.Reader, opts Options) (Result, error) {
	e := &extractor{opts: opts, found: map[[16]byte]*entry{}}
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, trunc, err := readLine(br)
		if len(line) > 0 || trunc || err == nil {
			e.line++
			e.res.LinesRead++
			if trunc {
				e.res.Truncated = true
			}
			e.processLine(line)
		}
		if err != nil {
			e.flush()
			e.recordPending()
			if errors.Is(err, io.EOF) {
				break
			}
			return e.finish(), err
		}
	}
	return e.finish(), nil
}

// readLine returns the next line truncated to maxLineBytes, discarding the
// rest. The error is non-nil with a possibly non-empty final line at EOF.
func readLine(br *bufio.Reader) (string, bool, error) {
	var buf []byte
	trunc := false
	for {
		chunk, err := br.ReadSlice('\n')
		room := maxLineBytes - len(buf)
		if len(chunk) > room {
			chunk = chunk[:room]
			trunc = true
		}
		buf = append(buf, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(buf) >= maxLineBytes {
				trunc = true
				// Discard the remainder of the line.
				for {
					_, derr := br.ReadSlice('\n')
					if !errors.Is(derr, bufio.ErrBufferFull) {
						if derr != nil {
							return clean(buf), trunc, derr
						}
						break
					}
				}
				return clean(buf), trunc, nil
			}
			continue
		}
		return clean(buf), trunc, err
	}
}

func clean(b []byte) string {
	return strings.TrimRight(string(b), "\r\n")
}

func (e *extractor) processLine(line string) {
	if strings.IndexByte(line, '\x1b') >= 0 {
		line = ansiEscape.ReplaceAllString(line, "")
	}
	// e.pending is only set between a line that has no block and the
	// next one.
	if e.cur != nil {
		if e.consume(line) {
			return
		}
		e.flush()
	}
	if e.startBlock(line) {
		if p := e.pending; p != nil && e.cur.kind == KindException {
			// The exception logged by the preceding error line.
			e.pending = nil
			e.cur.context = p
			e.cur.excerpt = append([]string{p.line}, e.cur.excerpt...)
		}
		e.recordPending()
		e.markers(line)
		return
	}
	e.recordPending()
	started := e.markers(line)
	if e.errorLine(line) || e.extraPatterns(line) || started {
		return
	}
	if retryWord.MatchString(line) {
		e.retryLine()
	}
}

// ---- Crash markers ----

func (e *extractor) markers(line string) bool {
	found := false
	for _, m := range crashMarkers {
		i := strings.Index(line, m.text)
		if i < 0 || (m.atStart && i != 0) {
			continue
		}
		msg := line[i:]
		if m.text == "hs_err_pid" {
			msg = m.text
		}
		e.record(KindCrash, "", msg, "", false, []string{line}, e.line, e.line)
		found = true
	}
	if t := strings.TrimSpace(line); strings.HasPrefix(t, "Killed") &&
		(len(t) == 6 || t[6] == ' ' || t[6] == ':') {
		e.record(KindCrash, "", "Killed", "", false, []string{line}, e.line, e.line)
		found = true
	}
	return found
}

// ---- Block recognizers ----

func (e *extractor) startBlock(line string) bool {
	switch {
	case strings.HasPrefix(line, "Traceback (most recent call last):"):
		e.cur = &block{lang: "py", kind: KindException, start: e.line, last: e.line, excerpt: []string{line}}
		return true
	case strings.HasPrefix(line, "panic: "):
		m := goPanic.FindStringSubmatch(line)
		e.cur = &block{lang: "go", kind: KindException, typ: "panic", msg: m[1], start: e.line, last: e.line, excerpt: []string{line}, valid: true}
		return true
	}
	if m := sanitizer.FindStringSubmatch(line); m != nil {
		e.cur = &block{lang: "cpp", kind: KindCrash, typ: m[1], msg: m[2], start: e.line, last: e.line, excerpt: []string{line}, valid: true, cppSanitz: true}
		return true
	}
	if m := cppTerminat.FindStringSubmatch(line); m != nil {
		e.cur = &block{lang: "cpp", kind: KindCrash, typ: m[1], start: e.line, last: e.line, excerpt: []string{line}, valid: true}
		return true
	}
	if m := javaHeader.FindStringSubmatch(line); m != nil && !strings.HasPrefix(line, "Caused by: ") && isThrowableName(m[1]) {
		e.cur = &block{lang: "at", kind: KindException, typ: m[1], msg: m[2], start: e.line, last: e.line, excerpt: []string{line}}
		return true
	}
	return false
}

func isThrowableName(t string) bool {
	simple := t[strings.LastIndexByte(t, '.')+1:]
	return strings.HasSuffix(simple, "Exception") || strings.HasSuffix(simple, "Error") || strings.HasSuffix(simple, "Throwable")
}

func (b *block) addExcerpt(line string) {
	if len(b.excerpt) < maxExcerptLines {
		b.excerpt = append(b.excerpt, line)
	}
}

// consume feeds a line to the current block, returning false when the block
// has ended and the line is not part of it.
func (e *extractor) consume(line string) bool {
	b := e.cur
	switch b.lang {
	case "at":
		if m := atFrame.FindStringSubmatch(line); m != nil {
			b.frames++
			b.valid = true
			if b.frames <= maxFrames && b.top == "" {
				b.top = e.atFrameName(m[1])
			}
		} else if m := javaHeader.FindStringSubmatch(line); m != nil && strings.HasPrefix(line, "Caused by: ") && isThrowableName(m[1]) {
			// Chain element: keep accumulating.
		} else if !moreFrames.MatchString(line) {
			return false
		}
	case "py":
		if m := pyFrame.FindStringSubmatch(line); m != nil {
			b.frames++
			if b.frames <= maxFrames && !e.isFramework(m[1]) {
				b.top = path.Base(m[1]) + ":" + m[2]
			}
		} else if line != "" && (line[0] == ' ' || line[0] == '\t') {
			// Source line or caret marker.
		} else if h := pyHeader.FindStringSubmatch(line); h != nil && b.typ == "" {
			b.typ, b.msg, b.valid = h[1], h[2], true
			b.last = e.line
			b.addExcerpt(line)
			e.flush()
			return true
		} else {
			return false
		}
	case "go":
		switch {
		case goGoroutine.MatchString(line):
			if b.sawGo {
				return false
			}
			b.sawGo = true
		case b.sawGo && strings.HasPrefix(line, "\t"):
			file := strings.TrimSpace(line)
			if b.top == "" && b.goFunc != "" && b.frames <= maxFrames &&
				!e.isFramework(b.goFunc) && !e.isFramework(file) {
				b.top = b.goFunc
			}
			b.goFunc = ""
		case b.sawGo && line == "":
			b.last = e.line
			e.flush()
			return true
		case b.sawGo && strings.HasPrefix(line, "created by "):
		case b.sawGo && strings.HasSuffix(line, ")"):
			b.frames++
			b.goFunc = line[:strings.LastIndexByte(line, '(')]
		case !b.sawGo && (line == "" || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "[")):
		default:
			return false
		}
	case "cpp":
		if m := cppFrame.FindStringSubmatch(line); m != nil {
			b.frames++
			if b.top == "" && !e.isFramework(m[1]) {
				b.top = m[1]
			}
		} else if w := cppWhat.FindStringSubmatch(line); w != nil && !b.cppSanitz && b.msg == "" {
			b.msg = w[1]
		} else if b.frames > 0 || (b.cppSanitz && e.line-b.start > 8) || (!b.cppSanitz && e.line-b.start > 1) {
			return false
		}
	}
	b.last = e.line
	b.addExcerpt(line)
	return true
}

func (e *extractor) atFrameName(s string) string {
	// Java: "pkg.Class.method(File.java:12)"; Node: "fn (path:1:2)" or
	// "path:1:2".
	if i := strings.Index(s, " ("); i >= 0 && strings.HasSuffix(s, ")") {
		loc := s[i+2 : len(s)-1]
		if e.isFramework(loc) {
			return ""
		}
		return s[:i]
	}
	if i := strings.IndexByte(s, '('); i >= 0 {
		name := s[:i]
		// Modern JDKs prefix frames with the module: "java.base/java.util...".
		if j := strings.IndexByte(name, '/'); j >= 0 {
			name = name[j+1:]
		}
		if e.isFramework(name) {
			return ""
		}
		return name
	}
	if e.isFramework(s) {
		return ""
	}
	return s
}

func (e *extractor) prefixes() []string {
	if e.opts.FrameworkPrefixes == nil {
		return defaultFrameworkPrefixes
	}
	return e.opts.FrameworkPrefixes
}

func (e *extractor) isFramework(s string) bool {
	for _, p := range e.prefixes() {
		if strings.HasPrefix(s, p) {
			return true
		}
		if strings.HasSuffix(p, "/") && strings.Contains(s, "/"+p) {
			return true
		}
	}
	return false
}

// flush records the current block, if it is complete.
func (e *extractor) flush() {
	b := e.cur
	e.cur = nil
	if b == nil {
		return
	}
	if !b.valid {
		if b.context != nil {
			e.pending = b.context
			e.recordPending()
		}
		return
	}
	start := b.start
	if b.context != nil {
		start = b.context.lineNo
	}
	bad := false
	switch b.lang {
	case "at", "py":
		bad = e.isBadType(b.typ)
	case "go":
		for _, s := range badGoMessages {
			if strings.Contains(b.msg, s) {
				bad = true
			}
		}
	}
	e.record(b.kind, b.typ, b.msg, b.top, bad, b.excerpt, start, b.last)
}

func (e *extractor) isBadType(t string) bool {
	simple := t[strings.LastIndexByte(t, '.')+1:]
	if badSimpleTypes[simple] {
		return true
	}
	for _, p := range badSimplePrefixes {
		if strings.HasPrefix(simple, p) {
			return true
		}
	}
	for _, x := range e.opts.ExtraBadTypes {
		if x == t || x == simple {
			return true
		}
	}
	return false
}

// ---- Error lines ----

func (e *extractor) errorLine(line string) bool {
	var msg string
	var m []string
	switch {
	case strings.Contains(line, "ERROR") || strings.Contains(line, "FATAL") ||
		strings.Contains(line, "SEVERE") || strings.Contains(line, "CRITICAL"):
		if m = pyLog1.FindStringSubmatch(line); m != nil {
			msg = m[1]
		} else if m = javaLog.FindStringSubmatch(line); m != nil {
			msg = messageAfterLogger(m[1])
		} else if m = pyLog2.FindStringSubmatch(line); m != nil {
			msg = m[1]
		}
	}
	if m == nil && len(line) > 0 && (line[0] == 'E' || line[0] == 'F') {
		if m = glog.FindStringSubmatch(line); m != nil {
			msg = m[1]
		}
	}
	if m == nil {
		return false
	}
	// Recorded once the next line shows whether it starts the exception
	// this line logs.
	e.pending = &pendingError{line: line, msg: msg, lineNo: e.line}
	return true
}

// recordPending records the pending error line, if any, on its own.
func (e *extractor) recordPending() {
	p := e.pending
	if p == nil {
		return
	}
	e.pending = nil
	e.record(KindError, "", p.msg, "", false, []string{p.line}, p.lineNo, p.lineNo)
}

// messageAfterLogger drops "[thread] logger [] - " style prefixes that follow
// the level, keeping the free-text message.
func messageAfterLogger(rest string) string {
	head := rest
	if len(head) > 300 {
		head = head[:300]
	}
	if i := strings.Index(head, " - "); i >= 0 && loggerPrefix.MatchString(head[:i]) {
		return rest[i+3:]
	}
	return rest
}

func (e *extractor) extraPatterns(line string) bool {
	for _, p := range e.opts.ExtraPatterns {
		m := p.Re.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		msg := m[0]
		if len(m) > 1 {
			msg = m[1]
		}
		e.record(p.Kind, "", msg, "", false, []string{line}, e.line, e.line)
		return true
	}
	return false
}

// ---- Recording ----

func (e *extractor) record(kind Kind, typ, rawMsg, top string, bad bool, excerpt []string, start, end int) {
	typ, rawMsg, top = sanitize(typ), sanitize(rawMsg), sanitize(top)
	msg := Normalize(rawMsg)
	text := msg
	if typ != "" {
		text = typ + ": " + msg
	}
	for _, re := range e.opts.IgnorePatterns {
		if re.MatchString(text) || re.MatchString(msg) {
			return
		}
	}
	switch kind {
	case KindError:
		e.res.ErrorLines++
	case KindException:
		e.res.Exceptions++
	case KindCrash:
		e.res.Crash = true
	}
	h := md5.New()
	for _, s := range []string{string(kind), typ, msg, top} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	var key [16]byte
	copy(key[:], h.Sum(nil))
	en, ok := e.found[key]
	if ok {
		en.Count++
	} else {
		limit := minFingerprintCap
		if l := 20 * e.opts.MaxFingerprints; l > limit {
			limit = l
		}
		if len(e.found) >= limit {
			return
		}
		e.seq++
		en = &entry{seq: e.seq, Finding: Finding{
			Hash: key, Kind: kind, ExceptionType: typ, Message: msg,
			TopFrame: top, Bad: bad, Count: 1, Excerpt: capExcerpt(excerpt),
		}}
		e.found[key] = en
	}
	if e.lastRetry > 0 && !e.retryUsed && start-e.lastRetry <= 3 {
		en.RetryLines++
		e.retryUsed = true
	}
	e.last, e.lastEnd = en, end
}

func (e *extractor) retryLine() {
	if e.last != nil && e.line-e.lastEnd <= 3 {
		e.last.RetryLines++
		e.lastEnd = e.line
		e.retryUsed = true
		return
	}
	e.lastRetry, e.retryUsed = e.line, false
}

// sanitize makes s safe for text columns: no NUL bytes, valid UTF-8.
func sanitize(s string) string {
	if strings.IndexByte(s, 0) >= 0 {
		s = strings.ReplaceAll(s, "\x00", "")
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}

func capExcerpt(lines []string) string {
	if len(lines) > maxExcerptLines {
		lines = lines[:maxExcerptLines]
	}
	s := sanitize(strings.Join(lines, "\n"))
	if len(s) > maxExcerptBytes {
		s = s[:maxExcerptBytes]
		// The cut can only leave a partial trailing rune.
		for i := 0; i < utf8.UTFMax && len(s) > 0; i++ {
			if r, n := utf8.DecodeLastRuneInString(s); r == utf8.RuneError && n <= 1 {
				s = s[:len(s)-1]
			} else {
				break
			}
		}
	}
	return s
}

func (e *extractor) finish() Result {
	all := make([]*entry, 0, len(e.found))
	for _, en := range e.found {
		all = append(all, en)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Count != all[j].Count {
			return all[i].Count > all[j].Count
		}
		return all[i].seq < all[j].seq
	})
	if m := e.opts.MaxFingerprints; m > 0 && len(all) > m {
		all = all[:m]
	}
	e.res.Findings = make([]Finding, len(all))
	for i, en := range all {
		e.res.Findings[i] = en.Finding
	}
	return e.res
}
