package extract

import (
	"io"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

func run(t *testing.T, in string, opts Options) Result {
	t.Helper()
	res, err := Extract(strings.NewReader(in), opts)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func runFile(t *testing.T, name string) Result {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return run(t, string(b), DefaultOptions())
}

func find(res Result, kind Kind) []Finding {
	var out []Finding
	for _, f := range res.Findings {
		if f.Kind == kind {
			out = append(out, f)
		}
	}
	return out
}

func TestJavaException(t *testing.T) {
	res := runFile(t, "java_npe.log")
	fs := find(res, KindException)
	if len(fs) != 1 {
		t.Fatalf("want 1 exception finding, got %+v", res.Findings)
	}
	f := fs[0]
	if f.ExceptionType != "java.lang.NullPointerException" || f.TopFrame != "com.example.Foo.bar" || !f.Bad {
		t.Errorf("unexpected finding %+v", f)
	}
	if res.Exceptions != 1 {
		t.Errorf("Exceptions = %d", res.Exceptions)
	}
}

func TestPythonTraceback(t *testing.T) {
	f := runFile(t, "python_tb.log").Findings
	if len(f) != 1 || f[0].Kind != KindException || f[0].ExceptionType != "KeyError" ||
		f[0].TopFrame != "service.py:handle" || !f[0].Bad {
		t.Fatalf("unexpected %+v", f)
	}
}

func TestGoPanic(t *testing.T) {
	f := runFile(t, "go_panic.log").Findings
	if len(f) != 1 || f[0].Kind != KindException || !f[0].Bad ||
		f[0].TopFrame != "example.com/app/pkg.(*Server).Handle" ||
		!strings.Contains(f[0].Message, "nil pointer dereference") {
		t.Fatalf("unexpected %+v", f)
	}
}

func TestNodeError(t *testing.T) {
	f := runFile(t, "node_error.log").Findings
	if len(f) != 1 || f[0].ExceptionType != "TypeError" || f[0].TopFrame != "handler" || !f[0].Bad {
		t.Fatalf("unexpected %+v", f)
	}
}

func TestCppSanitizer(t *testing.T) {
	res := runFile(t, "cpp_sanitizer.log")
	if !res.Crash {
		t.Error("Crash not set")
	}
	cr := find(res, KindCrash)
	if len(cr) != 2 {
		t.Fatalf("want 2 crash findings, got %+v", res.Findings)
	}
	if cr[0].ExceptionType != "AddressSanitizer" || cr[0].TopFrame != "foo(int*)" {
		t.Errorf("unexpected sanitizer finding %+v", cr[0])
	}
	if cr[1].ExceptionType != "std::runtime_error" || cr[1].Message != "bad thing happened" {
		t.Errorf("unexpected terminate finding %+v", cr[1])
	}
}

func TestErrorLineFormats(t *testing.T) {
	in := strings.Join([]string{
		"2026-01-02 03:04:05,678 ERROR [main] com.example.Foo [] - log failure",
		"03:04:05.678 [main] ERROR c.e.Bar - logback style failure",
		"ERROR:root:python plain failure",
		"2026-01-02 03:04:05,678 - app - ERROR - python timestamped failure",
		"E1127 03:04:05.678901   1234 server.cc:42] glog failure",
		"2026-01-02 03:04:05,678 INFO [main] com.example.Foo [] - fine",
		"2026-01-02 03:04:05,678 WARN [main] com.example.Foo [] - also fine",
		"INFO: ERROR is in the text only",
	}, "\n")
	res := run(t, in, DefaultOptions())
	want := []string{"log failure", "logback style failure", "python plain failure", "python timestamped failure", "glog failure"}
	if res.ErrorLines != len(want) || len(res.Findings) != len(want) {
		t.Fatalf("got %+v", res)
	}
	for i, w := range want {
		if res.Findings[i].Kind != KindError || res.Findings[i].Message != w {
			t.Errorf("finding %d = %+v, want message %q", i, res.Findings[i], w)
		}
	}
}

func TestFrameworkFramesSkipped(t *testing.T) {
	in := "java.lang.IllegalStateException: boom\n" +
		"\tat java.base/java.util.Foo.a(Foo.java:1)\n" +
		"\tat sun.reflect.X.b(X.java:1)\n" +
		"\tat jdk.internal.Y.c(Y.java:1)\n" +
		"\tat org.junit.Runner.d(Runner.java:1)\n" +
		"\tat org.springframework.Z.e(Z.java:1)\n" +
		"\tat com.example.App.run(App.java:9)\n"
	f := run(t, in, DefaultOptions()).Findings
	if len(f) != 1 || f[0].TopFrame != "com.example.App.run" {
		t.Fatalf("unexpected %+v", f)
	}
	py := "Traceback (most recent call last):\n  File \"/usr/lib/python3.11/a.py\", line 1, in a\n    x\nValueError: v\n"
	if f := run(t, py, DefaultOptions()).Findings; len(f) != 1 || f[0].TopFrame != "" {
		t.Errorf("python stdlib frame not skipped: %+v", f)
	}
	node := "Error: x\n    at foo (node:internal/modules/cjs:1:1)\n    at bar (/w/a.js:1:1)\n"
	if f := run(t, node, DefaultOptions()).Findings; len(f) != 1 || f[0].TopFrame != "bar" {
		t.Errorf("node internal frame not skipped: %+v", f)
	}
	opts := DefaultOptions()
	opts.FrameworkPrefixes = append(opts.FrameworkPrefixes, "com.example.")
	in += "\tat com.other.Q.q(Q.java:1)\n"
	if f := run(t, in, opts).Findings; len(f) != 1 || f[0].TopFrame != "com.other.Q.q" {
		t.Errorf("custom prefix ignored: %+v", f)
	}
}

func TestCrashMarkers(t *testing.T) {
	markers := []string{
		"java.lang.OutOfMemoryError: Java heap space",
		"# A fatal error has been detected by the Java Runtime Environment:",
		"# An error report file is saved as: /tmp/hs_err_pid1234.log",
		"fatal error: all goroutines are asleep - deadlock!",
		"Segmentation fault (core dumped)",
		"Aborted (core dumped)",
		"Killed",
		"==1==ERROR: AddressSanitizer: stack-overflow",
	}
	for _, m := range markers {
		res := run(t, "ok\n"+m+"\nok\n", DefaultOptions())
		if !res.Crash || len(find(res, KindCrash)) != 1 {
			t.Errorf("marker %q: Crash=%v findings=%+v", m, res.Crash, res.Findings)
		}
	}
	if res := run(t, "Skilled\nunkilled\n", DefaultOptions()); res.Crash {
		t.Errorf("false positive: %+v", res.Findings)
	}
}

func TestIgnorePatterns(t *testing.T) {
	opts := DefaultOptions()
	opts.IgnorePatterns = []*regexp.Regexp{regexp.MustCompile(`^expected failure`)}
	in := "ERROR expected failure 123\nERROR real failure\n"
	res := run(t, in, opts)
	if res.ErrorLines != 1 || len(res.Findings) != 1 || res.Findings[0].Message != "real failure" {
		t.Fatalf("unexpected %+v", res)
	}
}

func TestRetryLinesCounted(t *testing.T) {
	in := "ERROR connect failed\nWARN retrying in 5s\nWARN attempt 2 of 5\nINFO unrelated\nINFO unrelated\nINFO unrelated\nINFO unrelated\nWARN retry far away\n"
	res := run(t, in, DefaultOptions())
	if len(res.Findings) != 1 || res.Findings[0].RetryLines != 2 {
		t.Fatalf("unexpected %+v", res.Findings)
	}
	// A retry line just before the error counts too.
	res = run(t, "WARN retrying\nERROR connect failed\n", DefaultOptions())
	if res.Findings[0].RetryLines != 1 {
		t.Fatalf("unexpected %+v", res.Findings)
	}
}

func TestMaxFingerprints(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 60; i++ {
		name := strings.Repeat("x", i+1) // distinct after normalization
		for j := 0; j <= i; j++ {
			sb.WriteString("ERROR failure " + name + "\n")
		}
	}
	opts := DefaultOptions()
	opts.MaxFingerprints = 50
	res := run(t, sb.String(), opts)
	if len(res.Findings) != 50 {
		t.Fatalf("got %d findings", len(res.Findings))
	}
	if res.Findings[0].Count != 60 || res.Findings[49].Count != 11 {
		t.Errorf("not the most frequent: first=%d last=%d", res.Findings[0].Count, res.Findings[49].Count)
	}
}

type zeroReader struct{ n int }

func (z *zeroReader) Read(p []byte) (int, error) {
	if z.n <= 0 {
		return 0, io.EOF
	}
	if len(p) > z.n {
		p = p[:z.n]
	}
	for i := range p {
		p[i] = 'a'
	}
	z.n -= len(p)
	return len(p), nil
}

func TestHugeSingleLine(t *testing.T) {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	res, err := Extract(&zeroReader{n: 50 << 20}, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if !res.Truncated || res.LinesRead != 1 {
		t.Errorf("Truncated=%v LinesRead=%d", res.Truncated, res.LinesRead)
	}
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 64<<20 {
		t.Errorf("allocated %d bytes", grown)
	}
}

func TestExcerptCap(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("java.lang.RuntimeException: " + strings.Repeat("m", 3000) + "\n")
	for i := 0; i < 100; i++ {
		sb.WriteString("\tat com.example.Deep.f(Deep.java:" + strings.Repeat("1", 100) + ")\n")
	}
	f := run(t, sb.String(), DefaultOptions()).Findings
	if len(f) != 1 {
		t.Fatalf("got %+v", f)
	}
	if n := strings.Count(f[0].Excerpt, "\n") + 1; n > 40 || len(f[0].Excerpt) > 4096 {
		t.Errorf("excerpt %d lines, %d bytes", n, len(f[0].Excerpt))
	}
}

func TestExtraPatternsAndBadTypes(t *testing.T) {
	opts := DefaultOptions()
	opts.ExtraPatterns = []Pattern{{Kind: KindError, Re: regexp.MustCompile(`^FAILED: (.*)$`)}}
	opts.ExtraBadTypes = []string{"CustomBugException"}
	in := "FAILED: step 7 broke\nx.CustomBugException: y\n\tat a.B.c(B.java:1)\n"
	res := run(t, in, opts)
	if len(res.Findings) != 2 || res.Findings[0].Message != "step <n> broke" || !res.Findings[1].Bad {
		t.Fatalf("unexpected %+v", res.Findings)
	}
}

func TestSameFingerprintAcrossOccurrences(t *testing.T) {
	in := "ERROR [t-1] x - Failed to get host 'a-1'\nERROR [t-2] x - Failed to get host 'b-2'\n"
	res := run(t, in, DefaultOptions())
	if len(res.Findings) != 1 || res.Findings[0].Count != 2 {
		t.Fatalf("unexpected %+v", res.Findings)
	}
}

func TestOutputIsValidTextForStorage(t *testing.T) {
	// Invalid byte early in an excerpt longer than 4 KiB keeps the excerpt.
	var sb strings.Builder
	sb.WriteString("java.lang.RuntimeException: bad\xff\x00msg\n")
	for i := 0; i < 100; i++ {
		sb.WriteString("\tat com.example.Deep.f(Deep.java:" + strings.Repeat("é", 40) + ")\n")
	}
	f := run(t, sb.String(), DefaultOptions()).Findings
	if len(f) != 1 {
		t.Fatalf("got %+v", f)
	}
	x := f[0]
	if !utf8.ValidString(x.Excerpt) || !utf8.ValidString(x.Message) ||
		strings.ContainsRune(x.Excerpt, 0) || strings.ContainsRune(x.Message, 0) {
		t.Errorf("unsafe output: %q / %q", x.Excerpt, x.Message)
	}
	if len(x.Excerpt) < 4000 || len(x.Excerpt) > 4096 {
		t.Errorf("excerpt len %d", len(x.Excerpt))
	}
	if !strings.Contains(x.Message, "msg") {
		t.Errorf("message %q", x.Message)
	}
}

func TestBareErrorMessageKeptIntact(t *testing.T) {
	res := run(t, "ERROR: cannot open db - timeout\nERROR: cannot write cache - timeout\n", DefaultOptions())
	if len(res.Findings) != 2 || res.Findings[0].Message != "cannot open db - timeout" {
		t.Fatalf("unexpected %+v", res.Findings)
	}
}

func TestFatalErrorMarkerAnchored(t *testing.T) {
	// A test that prints the phrase, or a compiler diagnostic, is no crash.
	for _, line := range []string{
		`--- PASS: TestParse (0.00s): input "fatal error: x" handled`,
		"foo.c:1:10: fatal error: bar.h: No such file or directory",
	} {
		if res := run(t, line+"\n", DefaultOptions()); res.Crash {
			t.Errorf("%q: false crash %+v", line, res.Findings)
		}
	}
	if res := run(t, "fatal error: concurrent map writes\n", DefaultOptions()); !res.Crash {
		t.Error("Go runtime fatal error not detected")
	}
}

func TestANSIColoursStripped(t *testing.T) {
	in := "\x1b[31mERROR\x1b[0m connect failed\n" +
		"\x1b[1;31m2025-01-02 03:04:05 ERROR\x1b[0m [main] app.Server - bind failed\n" +
		"\x1b[31mfatal error: all goroutines are asleep - deadlock!\x1b[0m\n"
	res := run(t, in, DefaultOptions())
	if res.ErrorLines != 2 || !res.Crash {
		t.Fatalf("unexpected %+v", res)
	}
	for _, f := range res.Findings {
		if strings.Contains(f.Message, "\x1b") || strings.Contains(f.Excerpt, "\x1b") {
			t.Errorf("escape code kept in %+v", f)
		}
	}
}

func TestErrorLineFollowedByItsException(t *testing.T) {
	in := "INFO start\n" +
		"2025-01-02 03:04:05 ERROR [main] com.example.Handler - Request failed\n" +
		"java.lang.IllegalStateException: not ready\n" +
		"\tat com.example.Handler.handle(Handler.java:10)\n" +
		"\tat com.example.Main.main(Main.java:5)\n" +
		"INFO next\n"
	res := run(t, in, DefaultOptions())
	if len(res.Findings) != 1 {
		t.Fatalf("want one finding, got %+v", res.Findings)
	}
	f := res.Findings[0]
	if f.Kind != KindException || f.ExceptionType != "java.lang.IllegalStateException" {
		t.Fatalf("unexpected %+v", f)
	}
	if !strings.HasPrefix(f.Excerpt, "2025-01-02 03:04:05 ERROR [main] com.example.Handler - Request failed\njava.lang.IllegalStateException") {
		t.Errorf("error line not kept as context: %q", f.Excerpt)
	}
	if res.Exceptions != 1 || res.ErrorLines != 0 {
		t.Errorf("Exceptions=%d ErrorLines=%d", res.Exceptions, res.ErrorLines)
	}

	// Python's logging.exception.
	py := "ERROR:root:Request failed\nTraceback (most recent call last):\n  File \"svc.py\", line 3, in handle\n    d[k]\nKeyError: 'k'\n"
	res = run(t, py, DefaultOptions())
	if len(res.Findings) != 1 || res.Findings[0].ExceptionType != "KeyError" {
		t.Fatalf("unexpected %+v", res.Findings)
	}

	// A Go panic.
	goPanic := "2025-01-02 03:04:05 ERROR handler crashed\n" +
		"panic: runtime error: index out of range [3] with length 2\n" +
		"\n" +
		"goroutine 1 [running]:\n" +
		"example.com/svc.handle(...)\n" +
		"\t/src/svc/handle.go:12 +0x1d\n" +
		"main.main()\n" +
		"\t/src/main.go:5 +0x25\n" +
		"\n"
	res = run(t, goPanic, DefaultOptions())
	if len(res.Findings) != 1 || res.Findings[0].Kind != KindException || res.Findings[0].ExceptionType != "panic" {
		t.Fatalf("unexpected %+v", res.Findings)
	}
	if !strings.HasPrefix(res.Findings[0].Excerpt, "2025-01-02 03:04:05 ERROR handler crashed\npanic: ") {
		t.Errorf("error line not kept as context: %q", res.Findings[0].Excerpt)
	}
	if res.ErrorLines != 0 || res.Exceptions != 1 {
		t.Errorf("ErrorLines=%d Exceptions=%d", res.ErrorLines, res.Exceptions)
	}

	// Not immediately followed, or followed by something that turns out
	// not to be an exception: the error line stays a finding.
	for _, in := range []string{
		"ERROR Request failed\nINFO between\njava.lang.IllegalStateException: x\n\tat a.B.c(B.java:1)\n",
		"ERROR Request failed\njava.lang.IllegalStateException: no frames follow\nINFO done\n",
		"ERROR Request failed\n",
	} {
		res = run(t, in, DefaultOptions())
		if len(find(res, KindError)) != 1 || res.ErrorLines != 1 {
			t.Errorf("%q: unexpected %+v", in, res)
		}
	}
}
