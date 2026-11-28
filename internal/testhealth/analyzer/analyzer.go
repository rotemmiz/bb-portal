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
// # Failures and backoff
//
// When processing an invocation fails (a database error, or a transient
// storage error while reading logs), its claim is deliberately left in the
// running state. It is therefore not listed again until the claim becomes
// stale, which gives a fixed backoff of staleClaimAge (30 minutes) between
// attempts. Attempts continue until the invocation leaves the backfill
// window, after which it is never scanned. A log that does not exist, or
// cannot be read for a non-transient reason, does not fail the invocation:
// it is counted in read_errors and the remaining logs are scanned.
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
	// staleClaimAge is how long a running claim is honoured. It is also
	// the backoff between attempts at an invocation whose scan failed.
	staleClaimAge = 30 * time.Minute
	// retentionInterval is how often expired rollups are deleted.
	retentionInterval = 24 * time.Hour
)

// errLostClaim is returned when another analyzer took over the claim of an
// invocation while it was being processed.
var errLostClaim = errors.New("claim was taken over by another analyzer")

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
			listed, _, err := a.runBatch(ctx)
			if err != nil && ctx.Err() == nil {
				slog.Warn("Test health analyzer batch failed", "err", err)
			}
			wait := a.cfg.ScanInterval
			if err == nil && listed == batchSize {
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
	_, scanned, err := a.runBatch(ctx)
	return scanned, err
}

func (a *Analyzer) runBatch(ctx context.Context) (listed, scanned int, err error) {
	ctx, span := a.tracer.Start(ctx, "TestHealthAnalyzer.RunOnce")
	defer span.End()

	now := a.clock.Now()
	var errs []error
	if err := a.maybeRunRetention(ctx, now); err != nil {
		errs = append(errs, err)
	}

	rows, err := a.db.Sqlc().ListInvocationsReadyToScan(ctx, sqlc.ListInvocationsReadyToScanParams{
		BackfillCutoff: timestamptz(now.Add(-a.cfg.BackfillWindow)),
		GraceCutoff:    timestamptz(now.Add(-a.cfg.GracePeriod)),
		StaleCutoff:    timestamptz(now.Add(-staleClaimAge)),
		Lim:            batchSize,
	})
	if err != nil {
		errs = append(errs, fmt.Errorf("list invocations: %w", err))
		return 0, 0, a.finishSpan(span, errors.Join(errs...))
	}

	for _, row := range rows {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		claimed, err := a.db.Sqlc().ClaimTestHealthScan(ctx, sqlc.ClaimTestHealthScanParams{
			BazelInvocationID: row.ID,
			ClaimedBy:         a.claimedBy,
			StaleCutoff:       timestamptz(a.clock.Now().Add(-staleClaimAge)),
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("claim invocation %d: %w", row.ID, err))
			continue
		}
		if claimed == 0 {
			// Claimed or completed by another analyzer since listing.
			continue
		}
		start := a.clock.Now()
		result, err := a.scanInvocation(ctx, row)
		scanDuration.Observe(a.clock.Now().Sub(start).Seconds())
		invocationsScanned.WithLabelValues(result).Inc()
		switch {
		case errors.Is(err, errLostClaim):
			slog.Info("Test health scan lost its claim", "invocation", uuid.UUID(row.InvocationID.Bytes))
		case err != nil:
			// The claim stays running and is retried once stale.
			errs = append(errs, fmt.Errorf("scan invocation %s: %w", uuid.UUID(row.InvocationID.Bytes), err))
		default:
			scanned++
		}
	}
	span.SetAttributes(attribute.Int("listed", len(rows)), attribute.Int("scanned", scanned))
	return len(rows), scanned, a.finishSpan(span, errors.Join(errs...))
}

func (a *Analyzer) finishSpan(span trace.Span, err error) error {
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
		if err := a.complete(ctx, row, "", nil, nil, scanStats{}); err != nil {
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
		findings, stats, err = a.scanLogs(ctx, attempts, rollups)
		if err != nil {
			return resultFailed, a.finishSpan(span, err)
		}
	}
	span.SetAttributes(
		attribute.Int64("logs_scanned", stats.logsScanned),
		attribute.Int64("bytes_read", stats.bytesRead),
		attribute.Int64("read_errors", stats.readErrors))

	if err := a.complete(ctx, row, source, rollups, findings, stats); err != nil {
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
// label, with one entry per (label, digest).
func (a *Analyzer) scanLogs(ctx context.Context, attempts []sqlc.ListInvocationTestAttemptsRow, rollups map[string]*store.LabelRollup) (map[string][]store.LogFindings, scanStats, error) {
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
	var errCount atomic.Int64
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(a.cfg.Concurrency)
	for _, j := range jobs {
		g.Go(func() error {
			err := a.readLog(gctx, j)
			switch {
			case err == nil:
				return nil
			case isTransient(gctx, err):
				return fmt.Errorf("read log %s: %w", j.digest(), err)
			default:
				errCount.Add(1)
				readErrors.Inc()
				slog.Debug("Test health could not read log", "digest", j.digest(), "err", err)
				return nil
			}
		})
	}
	if err := g.Wait(); err != nil {
		return nil, scanStats{}, err
	}
	stats.readErrors = errCount.Load()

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

// readLog reads and extracts one log, up to the byte cap.
func (a *Analyzer) readLog(ctx context.Context, j *logJob) error {
	rc, err := a.reader.Open(ctx, j.instance, j.fn, j.hash, j.size)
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

// isTransient reports whether a log read error should fail the scan of the
// invocation (to be retried later) rather than be counted as a read error.
func isTransient(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if errors.Is(err, logreader.ErrNotFound) {
		return false
	}
	switch status.Code(err) {
	case grpccodes.Unavailable, grpccodes.ResourceExhausted, grpccodes.DeadlineExceeded, grpccodes.Aborted, grpccodes.Canceled:
		return true
	}
	return false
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
