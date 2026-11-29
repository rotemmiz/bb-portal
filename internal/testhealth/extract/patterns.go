package extract

import "regexp"

// Kind classifies a finding.
type Kind string

const (
	// KindException is an exception or panic with a stack trace.
	KindException Kind = "exception"
	// KindError is a log line at ERROR, FATAL or SEVERE level.
	KindError Kind = "error"
	// KindCrash is a crash marker or a native crash report.
	KindCrash Kind = "crash"
)

// Pattern is a deployment-supplied line pattern. If Re has a capture group,
// the first group is used as the message, otherwise the whole line is.
type Pattern struct {
	Kind Kind
	Re   *regexp.Regexp
}

const (
	// maxLineBytes is the longest line prefix that is looked at.
	maxLineBytes = 8 << 10
	// maxFrames is the number of stack frames kept per block.
	maxFrames = 200
	// maxExcerptLines and maxExcerptBytes cap a finding's excerpt.
	maxExcerptLines = 40
	maxExcerptBytes = 4096
	// minFingerprintCap is a safety bound on distinct fingerprints held in
	// memory while reading, independent of MaxFingerprints.
	minFingerprintCap = 1000
)

var defaultFrameworkPrefixes = []string{
	"java.", "sun.", "jdk.", "org.junit.", "org.springframework.",
	"/usr/lib/python", "runtime/", "node:internal",
}

// badSimpleTypes are exception types (simple names) that indicate a bug.
var badSimpleTypes = map[string]bool{
	"NullPointerException":            true,
	"ClassCastException":              true,
	"ConcurrentModificationException": true,
	"IllegalStateException":           true,
	"AttributeError":                  true,
	"KeyError":                        true,
	"TypeError":                       true,
	"IndexError":                      true,
	"NameError":                       true,
	"ReferenceError":                  true,
}

// badSimplePrefixes are simple-name prefixes that indicate a bug.
var badSimplePrefixes = []string{"IndexOutOfBounds", "ArrayIndexOutOfBounds"}

// badGoMessages are substrings of a Go panic message that indicate a bug.
var badGoMessages = []string{"nil pointer dereference", "index out of range"}

// crashMarker is a text that marks a crashed process.
type crashMarker struct {
	text string
	// atStart requires the text to start the line.
	atStart bool
}

// crashMarkers are texts that mark a crashed process. "fatal error:" is
// how the Go runtime reports a fatal error, at the start of a line;
// elsewhere (compiler diagnostics, test output) it is no crash.
var crashMarkers = []crashMarker{
	{text: "java.lang.OutOfMemoryError"},
	{text: "# A fatal error has been detected by the Java Runtime"},
	{text: "hs_err_pid"},
	{text: "fatal error:", atStart: true},
	{text: "Segmentation fault"},
	{text: "Aborted (core dumped)"},
}

var (
	// javaHeader matches "Type: msg", optionally prefixed by a thread or
	// "Caused by:". The type must end in Exception, Error or Throwable.
	javaHeader = regexp.MustCompile(`^(?:Exception in thread "[^"]*" |Caused by: )?([A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)*)(?::\s?(.*))?$`)
	atFrame    = regexp.MustCompile(`^\s+at\s+(\S.*)$`)
	moreFrames = regexp.MustCompile(`^\s*(?:\.\.\. \d+ (?:more|common frames omitted)|Suppressed: )`)

	pyFrame  = regexp.MustCompile(`^\s+File "([^"]*)", line \d+, in (.*)$`)
	pyHeader = regexp.MustCompile(`^([A-Za-z_][\w.]*)(?::\s?(.*))?$`)

	goPanic     = regexp.MustCompile(`^panic: (.*)$`)
	goGoroutine = regexp.MustCompile(`^goroutine \d+ \[[^\]]*\]:$`)

	sanitizer   = regexp.MustCompile(`^(?:==\d+==)?ERROR: (AddressSanitizer|LeakSanitizer|ThreadSanitizer|MemorySanitizer|UndefinedBehaviorSanitizer)\b:? ?(.*)$`)
	cppFrame    = regexp.MustCompile(`^\s+#\d+ 0x[0-9a-fA-F]+ in (\S+)`)
	cppTerminat = regexp.MustCompile(`^terminate called after throwing an instance of '([^']*)'`)
	cppWhat     = regexp.MustCompile(`^\s+what\(\):\s*(.*)$`)

	// Error-line formats.
	javaLog = regexp.MustCompile(`^(?:\[[^\]]{0,40}\]\s+)?(?:\d{4}-\d\d-\d\d[T ])?(?:\d\d:\d\d:\d\d(?:[.,]\d+)?(?:Z|[+-]\d\d:?\d\d)?\s+)?(?:\[[^\]]{0,80}\]\s+)?(?:ERROR|FATAL|SEVERE|CRITICAL)(?:[:\s]\s*(.*))?$`)
	pyLog1  = regexp.MustCompile(`^(?:ERROR|CRITICAL):[^:\s]+:(.*)$`)
	pyLog2  = regexp.MustCompile(`^\d{4}-\d\d-\d\d[ T][\d:,.]+ - \S+ - (?:ERROR|CRITICAL) - (.*)$`)
	glog    = regexp.MustCompile(`^[EF]\d{4} \d\d:\d\d:\d\d\.\d+\s+\d+\s+\S+:\d+\]\s*(.*)$`)

	loggerPrefix = regexp.MustCompile(`^(?:\[[^\]]*\]\s*)*[\w.$]+(?:\s+\[[^\]]*\])?$`)

	// ansiEscape matches terminal escape sequences (colours, cursor
	// movement) that coloured CI output puts around log levels.
	ansiEscape = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

	retryWord = regexp.MustCompile(`(?i)\b(?:retry|retrying|retried|retries|backoff|back-off)\b|\battempt\s+\d+\s+of\s+\d+\b`)
)
