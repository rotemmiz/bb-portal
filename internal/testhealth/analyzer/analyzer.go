// Package analyzer runs the test health analyzer: a background job that
// claims finished invocations, rolls up their test results into daily
// per-label statistics and, optionally, scans their test logs for error
// fingerprints.
//
// # Claiming
//
// The analyzer never locks bazel_invocations rows: ingestion takes FOR SHARE
// on them and must never wait for a scan. Instead an invocation is claimed
// by inserting a running test_health_scans row (ClaimTestHealthScan, a
// single autocommitted statement). Logs are read outside any transaction.
// All rollups of an invocation are then written in one transaction together
// with CompleteTestHealthScan, which marks the claim done; if the claim was
// taken over in the meantime, Complete updates nothing and the transaction
// is rolled back, so an invocation is never counted twice. A claim that is
// still running after staleClaimAge is considered abandoned and may be
// taken over by any analyzer.
//
// Rollups are written in a fixed lock order (see store.WriteInvocation), so
// that analyzers do not deadlock each other. Should the database still
// report a deadlock, the write is retried once.
//
// # Listing
//
// Invocations are listed newest first, a few at a time. Walking past the
// invocations that are already done on every batch would make a backfill
// cost time quadratic in the backlog, so the analyzer sweeps the backfill
// window instead:
//
//   - It keeps a cursor: the start time of the oldest invocation of its
//     last full batch. The next batch continues below it.
//   - Each query is limited to a slice of sweepSlice (6 hours) of start
//     times below the cursor; a batch that a slice does not fill continues
//     in the next slice down. The cost of one query is therefore bounded
//     by the invocations of one slice, whatever plan the database picks.
//   - A batch comes back short only when the sweep reached the end of the
//     window. The next batch starts a new sweep from the newest invocation.
//     A sweep also restarts at the latest scan_interval after it started,
//     so that new invocations do not wait behind a long backfill.
//
// A backfill therefore walks each invocation of the window about once per
// sweep, and an idle poll walks the window once, at most once per
// scan_interval. Invocations that started at the same time as the oldest
// one of a full batch, but were not listed in it, wait for the next sweep.
//
// staleClaimAge also bounds how long the processing of one invocation may
// take: a scan still running after it may be taken over by another
// analyzer. That is safe (only one of them can complete the claim) but
// wastes work, so logReadTimeout times the number of logs per worker
// (max_logs_per_invocation / concurrency) should stay well below it.
//
// # Failures and backoff
//
// When processing an invocation fails, its claim is deliberately left in
// the running state. It is therefore not listed again until the claim
// becomes stale, which gives a fixed backoff of staleClaimAge (30 minutes)
// between attempts.
//
//   - Database errors are retried this way until the invocation leaves the
//     backfill window, after which it is never scanned.
//   - Transient storage errors while reading a log (Unavailable, Aborted,
//     DeadlineExceeded or Canceled) fail the invocation only while it ended
//     less than transientRetryWindow (2 hours) ago, which allows about four
//     attempts. After that they are treated as permanent, so that the
//     rollups, which do not depend on logs, are not withheld by an outage.
//   - Permanent errors do not fail the invocation: a missing log, a read
//     that exceeds logReadTimeout, ResourceExhausted (which is also what a
//     too large message gives) and any other error are counted in
//     read_errors, and the remaining logs are scanned.
//   - If every log of an invocation failed to read, and none of them was
//     simply missing, the log reader itself is taken to be broken (for
//     example misconfigured, unreachable or unauthorized), whatever the
//     age of the invocation. The invocation fails as for a transient
//     error, and is logged at error level. Otherwise a broken reader would
//     mark the whole backfill done without log findings, and findings of
//     an invocation that is done are never recomputed.
//   - After readerFailureThreshold invocations whose log reads all failed,
//     with no invocation completed in between, the analyzer backs off: it
//     stops the batch and waits scan_interval, doubling up to
//     staleClaimAge. Any completed invocation, whether or not it had logs
//     to read, resets the count, so the analyzer resumes at full speed as
//     soon as it makes progress again.
package analyzer

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	remoteexecution "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/buildbarn/bb-portal/internal/database"
	"github.com/buildbarn/bb-portal/internal/database/dbauthservice"
	"github.com/buildbarn/bb-portal/internal/database/sqlc"
	"github.com/buildbarn/bb-portal/internal/testhealth/extract"
	"github.com/buildbarn/bb-portal/internal/testhealth/logreader"
	"github.com/buildbarn/bb-portal/internal/testhealth/store"
	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/program"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	grpccodes "google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"golang.org/x/sync/errgroup"
)

const (
	// batchSize is the number of invocations listed per batch.
	batchSize = 4
	// staleClaimAge is how long a running claim is honoured, measured
	// with the database clock. It is also the backoff between attempts at
	// an invocation whose scan failed, and bounds the duration of a scan.
	staleClaimAge = 30 * time.Minute
	// transientRetryWindow is how long after an invocation ended a
	// transient log read error fails its scan (to be retried). Later,
	// such errors are counted as read errors and the scan completes.
	transientRetryWindow = 2 * time.Hour
	// retentionInterval is how often expired rollups are deleted.
	retentionInterval = 24 * time.Hour
	// sweepSlice is the range of start times one listing query covers.
	sweepSlice = 6 * time.Hour
	// readerFailureThreshold is the number of consecutive invocations
	// whose logs could not be read after which the analyzer backs off.
	readerFailureThreshold = 3
)

// errLostClaim is returned when another analyzer took over the claim of an
// invocation while it was being processed.
var errLostClaim = errors.New("claim was taken over by another analyzer")

// errAllLogReadsFailed is returned when every log of an invocation failed
// to read and none was missing: the log reader is likely broken.
var errAllLogReadsFailed = errors.New("test logs could not be read")

// Analyzer is the test health background job.
type Analyzer struct {
	db         database.Client
	reader     logreader.Reader
	cfg        Config
	clock      clock.Clock
	tracer     trace.Tracer
	store      store.Store
	claimedBy  string
	logSources map[string]bool

	// lastRetention is the time retention last ran, as Unix nanoseconds.
	lastRetention atomic.Int64

	mu sync.Mutex
	// cursor is the start time of the oldest invocation of the last full
	// batch of the current sweep; invalid at the start of a sweep.
	cursor pgtype.Timestamptz
	// sweepStart is when the current sweep started.
	sweepStart time.Time
	// readFailures counts invocations whose log reads all failed since
	// an invocation was last completed.
	readFailures int
}

// New creates an Analyzer. A nil reader disables log scanning; rollups are
// still written. Zero values in cfg are replaced by the defaults.
func New(db database.Client, reader logreader.Reader, cfg Config, clock clock.Clock, tp trace.TracerProvider) *Analyzer {
	cfg.applyDefaults()
	var logSources map[string]bool
	if len(cfg.LogSources) > 0 {
		logSources = map[string]bool{}
		for _, s := range cfg.LogSources {
			logSources[s] = true
		}
	}
	return &Analyzer{
		db:         db,
		reader:     reader,
		cfg:        cfg,
		clock:      clock,
		tracer:     tp.Tracer("github.com/buildbarn/bb-portal/internal/testhealth/analyzer"),
		claimedBy:  newClaimID(),
		logSources: logSources,
	}
}

// newClaimID identifies this analyzer instance in claims: host name,
// process id and a random suffix, so that two analyzers in one process
// (or a restarted process reusing a pid) never share an id.
func newClaimID() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "unknown"
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s:%d:%s", host, os.Getpid(), hex.EncodeToString(b[:]))
}

// Start runs the analyzer in group until its context is cancelled. Full
// batches are followed by the next batch right away, so a backlog is worked
// off without waiting for the scan interval.
func (a *Analyzer) Start(ctx context.Context, group program.Group) {
	group.Go(func(ctx context.Context, siblingsGroup, dependenciesGroup program.Group) error {
		ctx = dbauthservice.NewContextWithDbAuthServiceBypass(ctx)
		for {
			b, err := a.runBatch(ctx)
			if err != nil && ctx.Err() == nil {
				slog.Warn("Test health analyzer batch failed", "err", err)
			}
			// Keep going while there is a backlog. The cursor moves
			// past every listed invocation, so a full batch whose
			// claims all failed does not list the same invocations
			// again. Invocations that failed keep their claim and so
			// back off on their own; they need not slow down the
			// others, unless the log reader seems broken.
			wait := a.cfg.ScanInterval
			switch {
			case b.backoff > 0:
				wait = b.backoff
			case b.listed == batchSize:
				wait = 0
			}
			timer, ch := a.clock.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-ch:
			}
		}
	})
}

// RunOnce processes one batch of invocations that are ready to be scanned,
// newest first, and runs retention if it is due. It returns the number of
// invocations completed by this analyzer.
func (a *Analyzer) RunOnce(ctx context.Context) (int, error) {
	b, err := a.runBatch(ctx)
	return b.scanned, err
}

// batchResult counts the invocations of one batch.
type batchResult struct {
	listed, claimed, scanned int
	// backoff, if set, is how long to wait before the next batch
	// because the log reader seems broken.
	backoff time.Duration
}

// readerBackoff returns how long to wait after failures consecutive
// invocations whose logs could not be read, or zero.
func (a *Analyzer) readerBackoff(failures int) time.Duration {
	if failures < readerFailureThreshold {
		return 0
	}
	d := a.cfg.ScanInterval
	for i := readerFailureThreshold; i < failures && d < staleClaimAge; i++ {
		d *= 2
	}
	return min(d, staleClaimAge)
}

func (a *Analyzer) runBatch(ctx context.Context) (b batchResult, err error) {
	ctx, span := a.tracer.Start(ctx, "TestHealthAnalyzer.RunOnce")
	defer span.End()

	now := a.clock.Now()
	var errs []error
	if err := a.maybeRunRetention(ctx, now); err != nil {
		errs = append(errs, err)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cursor.Valid && now.Sub(a.sweepStart) >= a.cfg.ScanInterval {
		// Look at new invocations before continuing the backfill.
		a.cursor = pgtype.Timestamptz{}
	}
	if !a.cursor.Valid {
		a.sweepStart = now
	}
	backfillCutoff := now.Add(-a.cfg.BackfillWindow)
	var rows []sqlc.ListInvocationsReadyToScanRow
	before := a.cursor
	var nextCursor pgtype.Timestamptz
	for {
		upper := now
		if before.Valid {
			upper = before.Time
		}
		from := upper.Add(-sweepSlice)
		if !from.After(backfillCutoff) {
			from = backfillCutoff
		}
		slice, err := a.db.Sqlc().ListInvocationsReadyToScan(ctx, sqlc.ListInvocationsReadyToScanParams{
			StartedFrom:       timestamptz(from),
			Before:            before,
			GraceCutoff:       timestamptz(now.Add(-a.cfg.GracePeriod)),
			StaleAfterSeconds: int64(staleClaimAge / time.Second),
			Lim:               int32(batchSize - len(rows)),
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("list invocations: %w", err))
			return b, a.finishSpan(span, errors.Join(errs...))
		}
		rows = append(rows, slice...)
		if len(rows) == batchSize {
			// Continue below the oldest listed invocation.
			nextCursor = timestamptz(rows[len(rows)-1].StartedAt.Time)
			break
		}
		if from.Equal(backfillCutoff) {
			// The sweep is complete; the next one starts at the top.
			break
		}
		// Everything of this slice was listed: continue below it.
		before = timestamptz(from)
	}
	b.listed = len(rows)

	for _, row := range rows {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		claimed, err := a.db.Sqlc().ClaimTestHealthScan(ctx, sqlc.ClaimTestHealthScanParams{
			BazelInvocationID: row.ID,
			ClaimedBy:         a.claimedBy,
			StaleAfterSeconds: int64(staleClaimAge / time.Second),
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("claim invocation %d: %w", row.ID, err))
			continue
		}
		if claimed == 0 {
			// Claimed or completed by another analyzer since listing.
			continue
		}
		b.claimed++
		start := a.clock.Now()
		result, err := a.scanInvocation(ctx, row)
		scanDuration.Observe(a.clock.Now().Sub(start).Seconds())
		invocationsScanned.WithLabelValues(result).Inc()
		switch {
		case errors.Is(err, errLostClaim):
			slog.Info("Test health scan lost its claim", "invocation", uuid.UUID(row.InvocationID.Bytes))
		case errors.Is(err, errAllLogReadsFailed):
			// The claim stays running and is retried once stale.
			a.readFailures++
			slog.Error("Test health analyzer could not read the test logs of an invocation; it is retried later",
				"invocation", uuid.UUID(row.InvocationID.Bytes), "consecutive_failures", a.readFailures, "err", err)
			errs = append(errs, fmt.Errorf("scan invocation %s: %w", uuid.UUID(row.InvocationID.Bytes), err))
			if b.backoff = a.readerBackoff(a.readFailures); b.backoff > 0 {
				// Keep the cursor, so that the invocations not tried
				// yet are listed again after the backoff.
				nextCursor = a.cursor
				slog.Error("Test health analyzer backs off: the test log reader seems broken",
					"consecutive_failures", a.readFailures, "backoff", b.backoff)
			}
		case err != nil:
			// The claim stays running and is retried once stale.
			errs = append(errs, fmt.Errorf("scan invocation %s: %w", uuid.UUID(row.InvocationID.Bytes), err))
		default:
			// Any completed invocation, with logs or not, shows that
			// the analyzer makes progress.
			b.scanned++
			a.readFailures = 0
		}
		if b.backoff > 0 {
			break
		}
	}
	a.cursor = nextCursor
	span.SetAttributes(attribute.Int("listed", b.listed), attribute.Int("scanned", b.scanned))
	return b, a.finishSpan(span, errors.Join(errs...))
}

func (*Analyzer) finishSpan(span trace.Span, err error) error {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "test health analyzer batch failed")
	}
	return err
}

// maybeRunRetention deletes expired rollups if retention has not run in the
// last retentionInterval. The first run happens right away.
func (a *Analyzer) maybeRunRetention(ctx context.Context, now time.Time) error {
	last := a.lastRetention.Load()
	if last != 0 && now.Sub(time.Unix(0, last)) < retentionInterval {
		return nil
	}
	if !a.lastRetention.CompareAndSwap(last, now.UnixNano()) {
		return nil
	}
	cutoff := now.Add(-a.cfg.RollupRetention).UTC()
	deleted, err := a.db.Sqlc().DeleteExpiredTestHealth(ctx, pgtype.Date{
		Time:  time.Date(cutoff.Year(), cutoff.Month(), cutoff.Day(), 0, 0, 0, 0, time.UTC),
		Valid: true,
	})
	if err != nil {
		// Retry on the next batch rather than in 24 hours.
		a.lastRetention.CompareAndSwap(now.UnixNano(), last)
		return fmt.Errorf("delete expired test health rollups: %w", err)
	}
	slog.Debug("Test health retention ran", "deleted", deleted)
	return nil
}

// scanStats are the counters stored with a completed scan.
type scanStats struct {
	logsScanned, bytesRead, readErrors int64
}

// scanInvocation processes one claimed invocation and returns the metric
// result label.
func (a *Analyzer) scanInvocation(ctx context.Context, row sqlc.ListInvocationsReadyToScanRow) (string, error) {
	ctx, span := a.tracer.Start(ctx, "TestHealthAnalyzer.scanInvocation",
		trace.WithAttributes(attribute.String("invocation_id", uuid.UUID(row.InvocationID.Bytes).String())))
	defer span.End()

	q := a.db.Sqlc()
	inputs, err := q.GetInvocationSourceInputs(ctx, row.ID)
	if err != nil {
		return resultFailed, a.finishSpan(span, fmt.Errorf("get source inputs: %w", err))
	}
	source, ok := a.cfg.Classifier.Source(inputs)
	if !ok {
		// No source: mark the invocation done without rolling it up.
		if err := a.completeRetrying(ctx, row, "", nil, nil, scanStats{}); err != nil {
			return outcome(err), a.finishSpan(span, err)
		}
		return resultSkipped, nil
	}
	span.SetAttributes(attribute.String("source", source))

	attempts, err := q.ListInvocationTestAttempts(ctx, row.ID)
	if err != nil {
		return resultFailed, a.finishSpan(span, fmt.Errorf("list test attempts: %w", err))
	}
	rollups := store.BuildRollups(attempts)

	var findings map[string][]store.LogFindings
	var stats scanStats
	if a.reader != nil && (a.logSources == nil || a.logSources[source]) {
		// Retry transient read errors only for recent invocations.
		ended := row.StartedAt.Time
		if row.EndedAt.Valid {
			ended = row.EndedAt.Time
		}
		retryTransient := a.clock.Now().Sub(ended) < transientRetryWindow
		findings, stats, err = a.scanLogs(ctx, attempts, rollups, retryTransient)
		if err != nil {
			return resultFailed, a.finishSpan(span, err)
		}
	}
	span.SetAttributes(
		attribute.Int64("logs_scanned", stats.logsScanned),
		attribute.Int64("bytes_read", stats.bytesRead),
		attribute.Int64("read_errors", stats.readErrors),
	)

	if err := a.completeRetrying(ctx, row, source, rollups, findings, stats); err != nil {
		return outcome(err), a.finishSpan(span, err)
	}
	return resultDone, nil
}

func outcome(err error) string {
	if errors.Is(err, errLostClaim) {
		return resultLost
	}
	return resultFailed
}

// completeRetrying is complete, retried once if the database aborted it to
// resolve a deadlock.
func (a *Analyzer) completeRetrying(
	ctx context.Context,
	row sqlc.ListInvocationsReadyToScanRow,
	source string,
	rollups map[string]*store.LabelRollup,
	findings map[string][]store.LogFindings,
	stats scanStats,
) error {
	err := a.complete(ctx, row, source, rollups, findings, stats)
	if isDeadlock(err) {
		slog.Info("Test health rollup write deadlocked; retrying", "invocation", uuid.UUID(row.InvocationID.Bytes))
		err = a.complete(ctx, row, source, rollups, findings, stats)
	}
	return err
}

// isDeadlock tells whether err is PostgreSQL's deadlock_detected error.
func isDeadlock(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "40P01"
}

// complete writes the rollups of an invocation and marks its scan done in
// one transaction. Nothing is written if the claim was lost.
func (a *Analyzer) complete(
	ctx context.Context,
	row sqlc.ListInvocationsReadyToScanRow,
	source string,
	rollups map[string]*store.LabelRollup,
	findings map[string][]store.LogFindings,
	stats scanStats,
) (err error) {
	tx, err := a.db.BeginTx(ctx, &sql.TxOptions{})
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if len(rollups) > 0 {
		if err := a.store.WriteInvocation(ctx, tx, row.StartedAt.Time.UTC(), source, rollups, findings, uuid.UUID(row.InvocationID.Bytes)); err != nil {
			return fmt.Errorf("write rollups: %w", err)
		}
	}
	n, err := tx.Sqlc().CompleteTestHealthScan(ctx, sqlc.CompleteTestHealthScanParams{
		LogsScanned:       stats.logsScanned,
		BytesRead:         stats.bytesRead,
		ReadErrors:        stats.readErrors,
		BazelInvocationID: row.ID,
		ClaimedBy:         a.claimedBy,
	})
	if err != nil {
		return fmt.Errorf("complete scan: %w", err)
	}
	if n == 0 {
		return errLostClaim
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// logJob is one distinct log of an invocation and the attempts sharing it.
type logJob struct {
	instance string
	fn       remoteexecution.DigestFunction_Value
	hash     []byte
	size     int64
	attempts []int

	ok    bool
	res   extract.Result
	bytes int64
}

func (j *logJob) digest() string {
	return fmt.Sprintf("%s-%d", hex.EncodeToString(j.hash), j.size)
}

// scanLogs reads the test logs of the uncached attempts, each distinct
// digest once, and adds the results to rollups. It returns the findings by
// label, with one entry per (label, digest). A transient read error fails
// the scan if retryTransient is set, and is counted as a read error
// otherwise. If every log failed to read and none was missing, the scan
// fails whatever retryTransient says: the reader is likely broken.
func (a *Analyzer) scanLogs(ctx context.Context, attempts []sqlc.ListInvocationTestAttemptsRow, rollups map[string]*store.LabelRollup, retryTransient bool) (map[string][]store.LogFindings, scanStats, error) {
	type key struct {
		instance string
		fn       int16
		hash     string
		size     int64
	}
	byKey := map[key]*logJob{}
	var jobs []*logJob
	for i, at := range attempts {
		// Attempts without a log are not read errors: there is nothing
		// to read.
		if at.Cached || len(at.LogHash) == 0 {
			continue
		}
		k := key{at.LogInstance, at.LogDigestFunction, string(at.LogHash), at.LogSize}
		j := byKey[k]
		if j == nil {
			if a.cfg.MaxLogsPerInvocation > 0 && len(jobs) >= a.cfg.MaxLogsPerInvocation {
				continue
			}
			j = &logJob{
				instance: at.LogInstance,
				fn:       remoteexecution.DigestFunction_Value(at.LogDigestFunction),
				hash:     at.LogHash,
				size:     at.LogSize,
			}
			byKey[k] = j
			jobs = append(jobs, j)
		}
		j.attempts = append(j.attempts, i)
	}

	var stats scanStats
	var errMu sync.Mutex
	var firstErr error
	var notFound int
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(a.cfg.Concurrency)
	for _, j := range jobs {
		g.Go(func() error {
			err := a.readLog(gctx, j)
			if err == nil {
				return nil
			}
			reason, transient := classifyReadError(gctx, err)
			if transient {
				if gctx.Err() != nil {
					return fmt.Errorf("read log %s: %w", j.digest(), err)
				}
				if retryTransient {
					return fmt.Errorf("read log %s: %w", j.digest(), err)
				}
				reason = reasonTransientExpired
			}
			readErrors.WithLabelValues(reason).Inc()
			errMu.Lock()
			if reason == reasonNotFound {
				notFound++
			}
			stats.readErrors++
			if firstErr == nil {
				firstErr = fmt.Errorf("read log %s: %w", j.digest(), err)
			}
			errMu.Unlock()
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, scanStats{}, err
	}
	if len(jobs) > 0 && stats.readErrors == int64(len(jobs)) && notFound == 0 {
		return nil, scanStats{}, fmt.Errorf("%w: all %d logs failed, first error: %w", errAllLogReadsFailed, len(jobs), firstErr)
	}
	if stats.readErrors > 0 {
		// One message per invocation rather than per log.
		slog.Warn("Test health analyzer could not read some test logs",
			"read_errors", stats.readErrors, "logs", len(jobs), "first_error", firstErr)
	}

	findings := map[string][]store.LogFindings{}
	for _, j := range jobs {
		if !j.ok {
			continue
		}
		stats.logsScanned++
		stats.bytesRead += j.bytes
		seenLabel := map[string]bool{}
		for _, i := range j.attempts {
			at := attempts[i]
			r := rollups[at.Label]
			if r == nil {
				continue
			}
			r.AddLog(at, j.res)
			if !seenLabel[at.Label] {
				seenLabel[at.Label] = true
				findings[at.Label] = append(findings[at.Label], store.LogFindings{Digest: j.digest(), Findings: j.res.Findings})
			}
		}
	}
	return findings, stats, nil
}

// errLogReadTimeout is returned when reading one log exceeds
// Config.LogReadTimeout.
var errLogReadTimeout = errors.New("log read timed out")

// readLog reads and extracts one log, up to the byte cap and within the
// per-log read timeout.
func (a *Analyzer) readLog(ctx context.Context, j *logJob) (err error) {
	logCtx, cancel := a.clock.NewContextWithTimeout(ctx, a.cfg.LogReadTimeout)
	defer cancel()
	defer func() {
		// Report the per-log deadline as such, not as whatever error
		// the cancelled stream produced.
		if err != nil && ctx.Err() == nil && errors.Is(logCtx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("%w after %s: %w", errLogReadTimeout, a.cfg.LogReadTimeout, err)
		}
	}()
	rc, err := a.reader.Open(logCtx, j.instance, j.fn, j.hash, j.size)
	if err != nil {
		return err
	}
	capped := logreader.Capped(rc, a.cfg.MaxLogBytes)
	defer capped.Close()
	cr := &countingReader{r: capped}
	res, err := extract.Extract(cr, a.cfg.Extract)
	bytesRead.Add(float64(cr.n))
	if err != nil {
		return err
	}
	logsRead.Inc()
	j.res, j.bytes, j.ok = res, cr.n, true
	return nil
}

// Values of the reason label of readErrors.
const (
	reasonNotFound         = "not_found"
	reasonTimeout          = "timeout"
	reasonTransientExpired = "transient_expired"
	reasonOther            = "other"
)

// classifyReadError returns the metric reason of a log read error, and
// whether it is transient: worth failing the scan of the invocation for,
// to be retried later. ctx is the scan's context; once it is done, every
// error is transient so that the scan stops.
func classifyReadError(ctx context.Context, err error) (string, bool) {
	switch {
	case ctx.Err() != nil:
		return reasonOther, true
	case errors.Is(err, errLogReadTimeout):
		return reasonTimeout, false
	case errors.Is(err, logreader.ErrNotFound):
		return reasonNotFound, false
	}
	switch status.Code(err) {
	case grpccodes.Unavailable, grpccodes.DeadlineExceeded, grpccodes.Aborted, grpccodes.Canceled:
		return reasonOther, true
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return reasonOther, true
	}
	return reasonOther, false
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func timestamptz(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t, Valid: true}
}
