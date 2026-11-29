package analyzer

import (
	"context"
	"time"
)

// RunBatchForTest is runBatch for tests: it returns the number of
// invocations completed and the backoff the run loop would wait.
func (a *Analyzer) RunBatchForTest(ctx context.Context) (int, time.Duration, error) {
	b, err := a.runBatch(ctx)
	return b.scanned, b.backoff, err
}
