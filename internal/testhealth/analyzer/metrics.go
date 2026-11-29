package analyzer

import "github.com/prometheus/client_golang/prometheus"

var (
	invocationsScanned = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "buildbarn",
		Subsystem: "portal",
		Name:      "test_health_invocations_scanned_total",
		Help:      "Number of invocations processed by the test health analyzer, by result.",
	}, []string{"result"})

	logsRead = prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: "buildbarn",
		Subsystem: "portal",
		Name:      "test_health_logs_read_total",
		Help:      "Number of test logs read by the test health analyzer.",
	})

	bytesRead = prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: "buildbarn",
		Subsystem: "portal",
		Name:      "test_health_log_bytes_read_total",
		Help:      "Number of test log bytes read by the test health analyzer.",
	})

	readErrors = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "buildbarn",
		Subsystem: "portal",
		Name:      "test_health_log_read_errors_total",
		Help:      "Number of test logs the test health analyzer could not read, by reason. transient_expired counts transient errors no longer retried because the invocation is too old. If every log of an invocation fails, the invocation is retried later rather than completed.",
	}, []string{"reason"})

	scanDuration = prometheus.NewHistogram(prometheus.HistogramOpts{
		Namespace: "buildbarn",
		Subsystem: "portal",
		Name:      "test_health_scan_duration_seconds",
		Help:      "Time spent processing one invocation in the test health analyzer.",
		Buckets:   prometheus.ExponentialBuckets(0.01, 2, 16),
	})
)

// Values of the result label of invocationsScanned.
const (
	resultDone    = "done"
	resultSkipped = "skipped"
	resultLost    = "lost_claim"
	resultFailed  = "failed"
)

func init() {
	prometheus.MustRegister(invocationsScanned, logsRead, bytesRead, readErrors, scanDuration)
}
