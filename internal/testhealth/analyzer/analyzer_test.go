package analyzer_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	remoteexecution "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/buildbarn/bb-portal/ent/gen/ent"
	"github.com/buildbarn/bb-portal/ent/gen/ent/invocationtarget"
	"github.com/buildbarn/bb-portal/internal/database"
	"github.com/buildbarn/bb-portal/internal/database/dbauthservice"
	"github.com/buildbarn/bb-portal/internal/database/embedded"
	"github.com/buildbarn/bb-portal/internal/database/sqlc"
	"github.com/buildbarn/bb-portal/internal/testhealth/analyzer"
	"github.com/buildbarn/bb-portal/internal/testhealth/logreader"
	"github.com/buildbarn/bb-portal/internal/testhealth/sources"
	"github.com/buildbarn/bb-portal/test/testutils"
	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/genproto/googleapis/bytestream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	_ "github.com/buildbarn/bb-portal/ent/gen/ent/runtime"
)

var dbProvider *embedded.DatabaseProvider

func TestMain(m *testing.M) {
	var err error
	dbProvider, err = embedded.NewDatabaseProvider(os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Could not start embedded DB: %v\n", err)
		os.Exit(1)
	}
	code := m.Run()
	dbProvider.Cleanup()
	os.Exit(code)
}

const javaLog = `INFO starting
Exception in thread "main" java.lang.NullPointerException: x is null
	at com.example.Foo.bar(Foo.java:12)
	at com.example.Main.main(Main.java:5)
INFO done
`

// fakeByteStream serves blobs by hex hash and counts reads per hash.
type fakeByteStream struct {
	bytestream.UnimplementedByteStreamServer
	mu    sync.Mutex
	blobs map[string]string
	reads map[string]int
	// errFor returns an error to fail a read of the given hash with.
	errFor func(ctx context.Context, hash string) error
}

func newFakeByteStream() *fakeByteStream {
	return &fakeByteStream{blobs: map[string]string{}, reads: map[string]int{}}
}

func (f *fakeByteStream) Read(req *bytestream.ReadRequest, st bytestream.ByteStream_ReadServer) error {
	parts := strings.Split(req.ResourceName, "/")
	hash := parts[len(parts)-2]
	f.mu.Lock()
	f.reads[hash]++
	content, ok := f.blobs[hash]
	errFor := f.errFor
	f.mu.Unlock()
	if errFor != nil {
		if err := errFor(st.Context(), hash); err != nil {
			return err
		}
	}
	if !ok {
		return status.Error(codes.NotFound, "blob not found")
	}
	return st.Send(&bytestream.ReadResponse{Data: []byte(content)})
}

func (f *fakeByteStream) readCount(content string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads[hashOf(content)]
}

func (f *fakeByteStream) totalReads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.reads {
		n += c
	}
	return n
}

func hashOf(content string) string {
	h := sha256.Sum256([]byte(content))
	return hex.EncodeToString(h[:])
}

func startByteStream(t *testing.T, srv *fakeByteStream) logreader.Reader {
	lis := bufconn.Listen(1 << 20)
	s := grpc.NewServer()
	bytestream.RegisterByteStreamServer(s, srv)
	go s.Serve(lis)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(); s.Stop() })
	return logreader.NewByteStreamReader(conn)
}

// fakeClock is the system clock with an adjustable current time.
type fakeClock struct {
	clock.Clock
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type fixture struct {
	t     *testing.T
	ctx   context.Context
	db    database.Client
	conn  *sql.DB
	inst  *ent.InstanceName
	bs    *fakeByteStream
	now   time.Time
	clock *fakeClock

	filePath *ent.FilePath
	digests  map[string]*ent.File
	targets  map[string]*ent.Target
}

func newFixture(t *testing.T) *fixture {
	ctx := dbauthservice.NewContextWithDbAuthServiceBypass(context.Background())
	db, conn := testutils.SetupTestDBWithConn(t, dbProvider)
	conn.SetMaxOpenConns(8)
	inst := testutils.CreateInstanceName(ctx, t, db.Ent(), "instance")
	now := time.Now().Truncate(time.Second)
	f := &fixture{
		t:       t,
		ctx:     ctx,
		db:      db,
		conn:    conn,
		inst:    inst,
		bs:      newFakeByteStream(),
		now:     now,
		clock:   &fakeClock{Clock: clock.SystemClock, now: now},
		digests: map[string]*ent.File{},
		targets: map[string]*ent.Target{},
	}
	f.filePath = db.Ent().FilePath.Create().SetBepInstanceNameID(inst.ID).SetPath("test.log").SaveX(ctx)
	return f
}

func (*fixture) config() analyzer.Config {
	return analyzer.Config{
		Classifier: sources.Classifier{
			Rules:   []sources.Rule{{Name: "ci", Field: "username", Re: regexp.MustCompile(`^ci-bot$`)}},
			Default: "local",
		},
	}
}

func (f *fixture) analyzer(cfg analyzer.Config, withLogs bool) *analyzer.Analyzer {
	var reader logreader.Reader
	if withLogs {
		reader = startByteStream(f.t, f.bs)
	}
	return analyzer.New(f.db, reader, cfg, f.clock, noop.NewTracerProvider())
}

type inv struct {
	startedAgo   time.Duration
	endedAgo     time.Duration // zero: not ended
	exitCode     string
	bepCompleted bool
	username     string
}

// finished is a typical invocation that is ready to be scanned.
func finished(startedAgo time.Duration) inv {
	return inv{startedAgo: startedAgo, endedAgo: startedAgo - time.Minute, exitCode: "SUCCESS", username: "ci-bot"}
}

func (f *fixture) invocation(i inv) *ent.BazelInvocation {
	c := testutils.StartCreateInvocation(f.db.Ent(), f.inst).
		SetStartedAt(f.now.Add(-i.startedAgo)).
		SetBepCompleted(i.bepCompleted)
	if i.endedAgo != 0 {
		c.SetEndedAt(f.now.Add(-i.endedAgo))
	}
	if i.exitCode != "" {
		c.SetExitCodeName(i.exitCode)
	}
	if i.username != "" {
		c.SetUsername(i.username)
	}
	return c.SaveX(f.ctx)
}

type attempt struct {
	status   string
	exitCode int32
	ms       int64
	cached   bool
	// log is the content of the test.log. Empty means no log.
	log string
	// missing logs are referenced but not stored in the CAS.
	missing bool
}

func passed(log string) attempt { return attempt{status: "PASSED", ms: 1000, log: log} }

func (f *fixture) logFile(content string) *ent.File {
	if file, ok := f.digests[content]; ok {
		return file
	}
	h := sha256.Sum256([]byte(content))
	d := f.db.Ent().Digest.Create().
		SetRev2InstanceName("").
		SetDigestFunction(1). // SHA256
		SetHash(h[:]).
		SetSizeBytes(int64(len(content))).
		SaveX(f.ctx)
	file := f.db.Ent().File.Create().SetDigestID(d.ID).SetFilePathID(f.filePath.ID).SaveX(f.ctx)
	f.digests[content] = file
	return file
}

// test adds a test summary with the given attempts to an invocation.
func (f *fixture) test(bi *ent.BazelInvocation, label, overall string, attempts ...attempt) {
	e := f.db.Ent()
	target, ok := f.targets[label]
	if !ok {
		target = e.Target.Create().SetLabel(label).SetAspect("").SetTargetKind("go_test rule").SetInstanceName(f.inst).SaveX(f.ctx)
		f.targets[label] = target
	}
	it := e.InvocationTarget.Create().
		SetBazelInvocation(bi).
		SetTarget(target).
		SetAbortReason(invocationtarget.AbortReasonNONE).
		SaveX(f.ctx)
	ts := e.TestSummary.Create().SetInvocationTarget(it).SetOverallStatus(overall).SaveX(f.ctx)
	for n, a := range attempts {
		tr := e.TestResult.Create().
			SetTestSummary(ts).
			SetRun(1).
			SetShard(0).
			SetAttempt(int32(n + 1)).
			SetStatus(a.status).
			SetExitCode(a.exitCode).
			SetTestAttemptDurationInMs(a.ms).
			SetCachedRemotely(a.cached).
			SaveX(f.ctx)
		if a.log != "" {
			file := f.logFile(a.log)
			e.TestActionOutput.Create().SetTestResultID(tr.ID).SetFileID(file.ID).SaveX(f.ctx)
			if !a.missing {
				f.bs.mu.Lock()
				f.bs.blobs[hashOf(a.log)] = a.log
				f.bs.mu.Unlock()
			}
		}
	}
}

func (f *fixture) daily() map[string]sqlc.ListTestHealthDailyRow {
	rows, err := f.db.Sqlc().ListTestHealthDaily(f.ctx, sqlc.ListTestHealthDailyParams{
		InstanceNames: []string{"instance"},
		FromDay:       pgtype.Date{Time: f.now.AddDate(0, 0, -400), Valid: true},
		ToDay:         pgtype.Date{Time: f.now.AddDate(0, 0, 1), Valid: true},
	})
	require.NoError(f.t, err)
	out := map[string]sqlc.ListTestHealthDailyRow{}
	for _, r := range rows {
		k := r.Source + " " + r.Label
		if prev, ok := out[k]; ok {
			// Several days: sum the counters that tests look at.
			prev.UncachedRuns += r.UncachedRuns
			prev.Passed += r.Passed
			prev.Failed += r.Failed
			prev.LogsScanned += r.LogsScanned
			prev.Exceptions += r.Exceptions
			r = prev
		}
		out[k] = r
	}
	return out
}

// backdateClaims makes all claims older by d, using the database clock.
func (f *fixture) backdateClaims(d time.Duration) {
	_, err := f.conn.ExecContext(f.ctx, "UPDATE test_health_scans SET claimed_at = claimed_at - $1::bigint * interval '1 second'", int64(d/time.Second))
	require.NoError(f.t, err)
}

// scan returns the scan record of an invocation, or nil.
func (f *fixture) scan(bi *ent.BazelInvocation) *ent.TestHealthScan {
	s, err := bi.QueryTestHealthScan().Only(f.ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	require.NoError(f.t, err)
	return s
}

func TestRunOnceScansFinishedOnly(t *testing.T) {
	f := newFixture(t)
	ready := f.invocation(finished(time.Hour))
	bepDone := f.invocation(inv{startedAgo: time.Hour, bepCompleted: true, username: "ci-bot"})
	running := f.invocation(inv{startedAgo: time.Hour, username: "ci-bot"})
	inGrace := f.invocation(inv{startedAgo: time.Hour, endedAgo: 30 * time.Second, exitCode: "SUCCESS", username: "ci-bot"})
	tooOld := f.invocation(finished(8 * 24 * time.Hour))
	for _, bi := range []*ent.BazelInvocation{ready, bepDone, running, inGrace, tooOld} {
		f.test(bi, "//pkg:a_test", "PASSED", passed(""))
	}

	n, err := f.analyzer(f.config(), false).RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	for _, bi := range []*ent.BazelInvocation{ready, bepDone} {
		s := f.scan(bi)
		require.NotNil(t, s)
		require.Equal(t, "done", s.State.String())
	}
	for _, bi := range []*ent.BazelInvocation{running, inGrace, tooOld} {
		require.Nil(t, f.scan(bi))
	}
	require.EqualValues(t, 2, f.daily()["ci //pkg:a_test"].UncachedRuns)
}

func TestNewestFirst(t *testing.T) {
	f := newFixture(t)
	var invs []*ent.BazelInvocation
	for i := 1; i <= 6; i++ {
		// invs[0] is the newest.
		invs = append(invs, f.invocation(finished(time.Duration(i)*time.Hour)))
	}
	a := f.analyzer(f.config(), false)
	n, err := a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 4, n)
	for i, bi := range invs {
		require.Equal(t, i < 4, f.scan(bi) != nil, "invocation %d", i)
	}
	n, err = a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 2, n)
}

func TestScanIdempotent(t *testing.T) {
	f := newFixture(t)
	bi := f.invocation(finished(time.Hour))
	f.test(bi, "//pkg:a_test", "FAILED", attempt{status: "FAILED", exitCode: 1, ms: 500, log: javaLog})
	f.test(bi, "//pkg:b_test", "PASSED", passed(""))
	a := f.analyzer(f.config(), true)

	n, err := a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	first := f.daily()
	require.Len(t, first, 2)
	require.EqualValues(t, 1, first["ci //pkg:a_test"].Failed)
	require.EqualValues(t, 1, first["ci //pkg:a_test"].LogsScanned)
	require.EqualValues(t, 1, first["ci //pkg:a_test"].Exceptions)

	n, err = a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 0, n)
	// A second analyzer does not pick it up either.
	n, err = f.analyzer(f.config(), true).RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 0, n)
	require.Equal(t, first, f.daily())
	require.Equal(t, 1, f.bs.totalReads())
}

func TestTwoAnalyzersNoDoubleCount(t *testing.T) {
	f := newFixture(t)
	const invocations = 12
	for i := 0; i < invocations; i++ {
		bi := f.invocation(finished(time.Duration(i+1) * time.Minute * 10))
		f.test(bi, "//pkg:a_test", "PASSED", passed(fmt.Sprintf("%s\nrun %d\n", javaLog, i)))
	}
	analyzers := []*analyzer.Analyzer{f.analyzer(f.config(), true), f.analyzer(f.config(), true)}

	var wg sync.WaitGroup
	totals := make([]int, len(analyzers))
	errs := make([]error, len(analyzers))
	for i, a := range analyzers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				n, err := a.RunOnce(f.ctx)
				if err != nil {
					errs[i] = err
					return
				}
				if n == 0 {
					return
				}
				totals[i] += n
			}
		}()
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])

	// Whatever is left (if both stopped early) is swept up here.
	rest, err := f.analyzer(f.config(), true).RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, invocations, totals[0]+totals[1]+rest)

	row := f.daily()["ci //pkg:a_test"]
	require.EqualValues(t, invocations, row.UncachedRuns)
	require.EqualValues(t, invocations, row.Passed)
	require.EqualValues(t, invocations, row.LogsScanned)
	require.EqualValues(t, invocations, row.Exceptions)
	require.Equal(t, invocations, f.bs.totalReads())
}

func TestScanContinuesOnReadError(t *testing.T) {
	f := newFixture(t)
	bi := f.invocation(finished(time.Hour))
	f.test(bi, "//pkg:a_test", "PASSED", passed(javaLog+"a\n"))
	f.test(bi, "//pkg:b_test", "PASSED", attempt{status: "PASSED", ms: 1000, log: javaLog + "b\n", missing: true})
	f.test(bi, "//pkg:c_test", "PASSED", passed(javaLog+"c\n"))
	// Attempts without a log are neither read nor read errors.
	f.test(bi, "//pkg:d_test", "PASSED", passed(""))

	n, err := f.analyzer(f.config(), true).RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	s := f.scan(bi)
	require.Equal(t, "done", s.State.String())
	require.EqualValues(t, 1, s.ReadErrors)
	require.EqualValues(t, 2, s.LogsScanned)
	require.EqualValues(t, 2*len(javaLog+"a\n"), s.BytesRead)

	d := f.daily()
	require.EqualValues(t, 1, d["ci //pkg:a_test"].LogsScanned)
	require.EqualValues(t, 0, d["ci //pkg:b_test"].LogsScanned)
	require.EqualValues(t, 1, d["ci //pkg:b_test"].UncachedRuns)
	require.EqualValues(t, 1, d["ci //pkg:c_test"].LogsScanned)
	require.EqualValues(t, 0, d["ci //pkg:d_test"].LogsScanned)
}

func TestTransientReadErrorRetriesLater(t *testing.T) {
	f := newFixture(t)
	bi := f.invocation(finished(time.Hour))
	f.test(bi, "//pkg:a_test", "PASSED", passed(javaLog))
	f.bs.errFor = func(context.Context, string) error { return status.Error(codes.Unavailable, "storage is down") }

	n, err := f.analyzer(f.config(), true).RunOnce(f.ctx)
	require.Error(t, err)
	require.Equal(t, 0, n)
	// The claim stays running and nothing is written.
	require.Equal(t, "running", f.scan(bi).State.String())
	require.Empty(t, f.daily())

	// Another analyzer leaves the fresh claim alone...
	f.bs.mu.Lock()
	f.bs.errFor = nil
	f.bs.mu.Unlock()
	a := f.analyzer(f.config(), true)
	n, err = a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 0, n)

	// ...until it is stale by the database clock.
	f.backdateClaims(31 * time.Minute)
	n, err = a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, "done", f.scan(bi).State.String())
	require.EqualValues(t, 1, f.daily()["ci //pkg:a_test"].LogsScanned)
}

func TestTransientReadErrorOnOldInvocationCompletes(t *testing.T) {
	f := newFixture(t)
	// Ended more than two hours ago: transient errors are no longer
	// retried.
	bi := f.invocation(finished(3 * time.Hour))
	f.test(bi, "//pkg:a_test", "FAILED", attempt{status: "FAILED", exitCode: 1, ms: 1000, log: javaLog + "a\n"})
	f.test(bi, "//pkg:b_test", "PASSED", passed(javaLog+"b\n"))
	unavailable := hashOf(javaLog + "a\n")
	f.bs.errFor = func(_ context.Context, hash string) error {
		if hash == unavailable {
			return status.Error(codes.Unavailable, "storage is down")
		}
		return nil
	}

	n, err := f.analyzer(f.config(), true).RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	s := f.scan(bi)
	require.Equal(t, "done", s.State.String())
	require.EqualValues(t, 1, s.ReadErrors)
	require.EqualValues(t, 1, s.LogsScanned)
	d := f.daily()
	require.EqualValues(t, 1, d["ci //pkg:a_test"].Failed)
	require.EqualValues(t, 0, d["ci //pkg:a_test"].LogsScanned)
	require.EqualValues(t, 1, d["ci //pkg:b_test"].LogsScanned)
}

func TestResourceExhaustedIsPermanent(t *testing.T) {
	f := newFixture(t)
	bi := f.invocation(finished(time.Hour))
	f.test(bi, "//pkg:a_test", "PASSED", passed(javaLog))
	// Another log reads fine, so the reader is not taken to be broken.
	f.test(bi, "//pkg:b_test", "PASSED", passed(javaLog+"b\n"))
	tooLarge := hashOf(javaLog)
	f.bs.errFor = func(_ context.Context, hash string) error {
		if hash == tooLarge {
			return status.Error(codes.ResourceExhausted, "message larger than max")
		}
		return nil
	}

	n, err := f.analyzer(f.config(), true).RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	s := f.scan(bi)
	require.Equal(t, "done", s.State.String())
	require.EqualValues(t, 1, s.ReadErrors)
	require.EqualValues(t, 1, f.daily()["ci //pkg:a_test"].UncachedRuns)
}

func TestLogReadTimeout(t *testing.T) {
	f := newFixture(t)
	bi := f.invocation(finished(time.Hour))
	f.test(bi, "//pkg:a_test", "PASSED", passed(javaLog+"stalls\n"))
	f.test(bi, "//pkg:b_test", "PASSED", passed(javaLog+"b\n"))
	stalls := hashOf(javaLog + "stalls\n")
	f.bs.errFor = func(ctx context.Context, hash string) error {
		if hash == stalls {
			// Accept the stream, then never send anything.
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	cfg := f.config()
	cfg.LogReadTimeout = 300 * time.Millisecond
	cfg.Concurrency = 1 // The other log is read after the stalled one.

	start := time.Now()
	n, err := f.analyzer(cfg, true).RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Less(t, time.Since(start), 10*time.Second)
	s := f.scan(bi)
	require.Equal(t, "done", s.State.String())
	require.EqualValues(t, 1, s.ReadErrors)
	require.EqualValues(t, 1, s.LogsScanned)
	d := f.daily()
	require.EqualValues(t, 0, d["ci //pkg:a_test"].LogsScanned)
	require.EqualValues(t, 1, d["ci //pkg:b_test"].LogsScanned)
}

// stealingReader takes over the claim of the invocation being scanned, as
// an analyzer would after the claim went stale.
type stealingReader struct {
	logreader.Reader
	steal func()
}

func (r *stealingReader) Open(ctx context.Context, instanceName string, fn remoteexecution.DigestFunction_Value, hash []byte, size int64) (io.ReadCloser, error) {
	r.steal()
	return r.Reader.Open(ctx, instanceName, fn, hash, size)
}

func TestLostClaimWritesNothing(t *testing.T) {
	f := newFixture(t)
	bi := f.invocation(finished(time.Hour))
	f.test(bi, "//pkg:a_test", "PASSED", passed(javaLog))
	reader := &stealingReader{Reader: startByteStream(t, f.bs), steal: func() {
		f.db.Ent().TestHealthScan.Update().SetClaimedBy("someone-else").ExecX(f.ctx)
	}}

	n, err := analyzer.New(f.db, reader, f.config(), f.clock, noop.NewTracerProvider()).RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 0, n)
	require.Empty(t, f.daily())
	s := f.scan(bi)
	require.Equal(t, "running", s.State.String())
	require.Equal(t, "someone-else", s.ClaimedBy)
}

func TestLogsOnlyForConfiguredSources(t *testing.T) {
	f := newFixture(t)
	ci := f.invocation(finished(time.Hour))
	local := f.invocation(inv{startedAgo: 2 * time.Hour, endedAgo: time.Hour, exitCode: "SUCCESS", username: "alice"})
	f.test(ci, "//pkg:a_test", "PASSED", passed(javaLog+"ci\n"))
	f.test(local, "//pkg:a_test", "PASSED", passed(javaLog+"local\n"))

	cfg := f.config()
	cfg.LogSources = []string{"ci"}
	n, err := f.analyzer(cfg, true).RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 2, n)

	d := f.daily()
	require.EqualValues(t, 1, d["ci //pkg:a_test"].LogsScanned)
	require.EqualValues(t, 1, d["local //pkg:a_test"].UncachedRuns)
	require.EqualValues(t, 0, d["local //pkg:a_test"].LogsScanned)
	require.Equal(t, 1, f.bs.readCount(javaLog+"ci\n"))
	require.Equal(t, 0, f.bs.readCount(javaLog+"local\n"))
}

func TestUnmatchedSourceSkipped(t *testing.T) {
	f := newFixture(t)
	bi := f.invocation(inv{startedAgo: 2 * time.Hour, endedAgo: time.Hour, exitCode: "SUCCESS", username: "alice"})
	f.test(bi, "//pkg:a_test", "PASSED", passed(javaLog))
	cfg := f.config()
	cfg.Classifier.Default = ""

	n, err := f.analyzer(cfg, true).RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, "done", f.scan(bi).State.String())
	require.Empty(t, f.daily())
	require.Equal(t, 0, f.bs.totalReads())
}

func TestDedupByDigest(t *testing.T) {
	f := newFixture(t)
	bi := f.invocation(finished(time.Hour))
	// One log shared by two attempts of a and one attempt of b; a cached
	// attempt with the same log is not counted.
	f.test(bi, "//pkg:a_test", "FLAKY",
		attempt{status: "FAILED", exitCode: 1, ms: 1000, log: javaLog},
		passed(javaLog))
	f.test(bi, "//pkg:b_test", "PASSED", passed(javaLog))
	f.test(bi, "//pkg:c_test", "PASSED", attempt{status: "PASSED", ms: 1000, cached: true, log: javaLog})
	// Logs of cached attempts are never read.
	f.test(bi, "//pkg:d_test", "PASSED", attempt{status: "PASSED", ms: 1000, cached: true, log: javaLog + "cached\n"})

	n, err := f.analyzer(f.config(), true).RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, 1, f.bs.readCount(javaLog))
	require.Equal(t, 1, f.bs.totalReads())
	require.EqualValues(t, 1, f.scan(bi).LogsScanned)

	d := f.daily()
	require.EqualValues(t, 2, d["ci //pkg:a_test"].LogsScanned)
	require.EqualValues(t, 1, d["ci //pkg:b_test"].LogsScanned)
	_, ok := d["ci //pkg:c_test"]
	require.False(t, ok)

	fps, err := f.db.Sqlc().ListTestHealthFingerprintsByLabel(f.ctx, sqlc.ListTestHealthFingerprintsByLabelParams{
		InstanceNames: []string{"instance"},
		FromDay:       pgtype.Date{Time: f.now.AddDate(0, 0, -1), Valid: true},
		ToDay:         pgtype.Date{Time: f.now.AddDate(0, 0, 1), Valid: true},
	})
	require.NoError(t, err)
	require.NotEmpty(t, fps)
	h := sha256.Sum256([]byte(javaLog))
	for _, fp := range fps {
		// One run with the fingerprint per (label, digest).
		require.EqualValues(t, 1, fp.RunsWith, fp.Label)
		require.Equal(t, fmt.Sprintf("%s-%d", hex.EncodeToString(h[:]), len(javaLog)), fp.ExampleLogDigest)
		require.Equal(t, bi.InvocationID[:], fp.ExampleInvocationID.Bytes[:])
	}
}

func TestRetentionDeletes(t *testing.T) {
	f := newFixture(t)
	insert := func(daysAgo int) {
		require.NoError(t, f.db.Sqlc().UpsertTestHealthDaily(f.ctx, sqlc.UpsertTestHealthDailyParams{
			InstanceNameID:    f.inst.ID,
			Source:            "ci",
			Label:             fmt.Sprintf("//pkg:%d_test", daysAgo),
			Day:               pgtype.Date{Time: f.now.UTC().AddDate(0, 0, -daysAgo), Valid: true},
			UncachedRuns:      1,
			DurationHistogram: []byte("[]"),
		}))
	}
	insert(40)
	insert(1)
	a := f.analyzer(f.config(), false)
	_, err := a.RunOnce(f.ctx)
	require.NoError(t, err)
	d := f.daily()
	require.Len(t, d, 1)
	require.Contains(t, d, "ci //pkg:1_test")

	// Retention runs at most once a day.
	insert(41)
	_, err = a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Contains(t, f.daily(), "ci //pkg:41_test")

	f.clock.advance(25 * time.Hour)
	_, err = a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.NotContains(t, f.daily(), "ci //pkg:41_test")
}

func TestNilReaderSkipsLogs(t *testing.T) {
	f := newFixture(t)
	bi := f.invocation(finished(time.Hour))
	f.test(bi, "//pkg:a_test", "FAILED", attempt{status: "TIMEOUT", exitCode: 142, ms: 60000, log: javaLog})

	n, err := f.analyzer(f.config(), false).RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	row := f.daily()["ci //pkg:a_test"]
	require.EqualValues(t, 1, row.UncachedRuns)
	require.EqualValues(t, 1, row.Failed)
	require.EqualValues(t, 1, row.Timeouts)
	require.EqualValues(t, 1, row.Crashes)
	require.EqualValues(t, 0, row.LogsScanned)
	s := f.scan(bi)
	require.Equal(t, "done", s.State.String())
	require.EqualValues(t, 0, s.LogsScanned)
	require.Equal(t, 0, f.bs.totalReads())
}

func TestBrokenReaderDoesNotCompleteOldInvocations(t *testing.T) {
	f := newFixture(t)
	// Old enough that transient errors are no longer retried.
	bi := f.invocation(finished(3 * time.Hour))
	f.test(bi, "//pkg:a_test", "PASSED", passed(javaLog+"a\n"))
	f.test(bi, "//pkg:b_test", "PASSED", passed(javaLog+"b\n"))
	f.bs.errFor = func(context.Context, string) error {
		return status.Error(codes.PermissionDenied, "wrong credentials")
	}

	n, err := f.analyzer(f.config(), true).RunOnce(f.ctx)
	require.Error(t, err)
	require.Contains(t, err.Error(), "test logs could not be read")
	require.Equal(t, 0, n)
	// Not done: once the reader is fixed, the logs are scanned.
	require.Equal(t, "running", f.scan(bi).State.String())
	require.Empty(t, f.daily())

	f.bs.mu.Lock()
	f.bs.errFor = nil
	f.bs.mu.Unlock()
	f.backdateClaims(31 * time.Minute)
	n, err = f.analyzer(f.config(), true).RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.EqualValues(t, 1, f.daily()["ci //pkg:a_test"].LogsScanned)
}

func TestAllLogsMissingCompletes(t *testing.T) {
	f := newFixture(t)
	bi := f.invocation(finished(3 * time.Hour))
	// Missing logs prove that the reader works: they were evicted.
	f.test(bi, "//pkg:a_test", "PASSED", attempt{status: "PASSED", ms: 1000, log: javaLog, missing: true})

	n, err := f.analyzer(f.config(), true).RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	s := f.scan(bi)
	require.Equal(t, "done", s.State.String())
	require.EqualValues(t, 1, s.ReadErrors)
	require.EqualValues(t, 1, f.daily()["ci //pkg:a_test"].UncachedRuns)
}

func TestBrokenReaderBacksOff(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 4; i++ {
		bi := f.invocation(finished(time.Duration(i+3) * time.Hour))
		f.test(bi, "//pkg:a_test", "PASSED", passed(fmt.Sprintf("%srun %d\n", javaLog, i)))
	}
	f.bs.errFor = func(context.Context, string) error {
		return status.Error(codes.Unauthenticated, "no credentials")
	}

	_, err := f.analyzer(f.config(), true).RunOnce(f.ctx)
	require.Error(t, err)
	// The batch stops after three failed invocations; the fourth is
	// not claimed.
	require.Equal(t, 3, f.db.Ent().TestHealthScan.Query().CountX(f.ctx))
}

func TestCursorContinuesBelowFullBatch(t *testing.T) {
	f := newFixture(t)
	var invs []*ent.BazelInvocation
	for i := 1; i <= 9; i++ {
		// invs[0] is the newest.
		invs = append(invs, f.invocation(finished(time.Duration(i)*time.Hour)))
	}
	a := f.analyzer(f.config(), false)
	n, err := a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 4, n)

	// A newer invocation arrives. The sweep continues below the last
	// full batch rather than walking down from the newest again.
	newer := f.invocation(finished(30 * time.Minute))
	n, err = a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 4, n)
	require.Nil(t, f.scan(newer))
	for i, bi := range invs[:8] {
		require.NotNil(t, f.scan(bi), "invocation %d", i)
	}
	require.Nil(t, f.scan(invs[8]))

	// The rest of the sweep comes back short, and the next sweep
	// starts from the newest invocation.
	n, err = a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.NotNil(t, f.scan(invs[8]))
	n, err = a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.NotNil(t, f.scan(newer))
}

func TestSweepRestartsAfterScanInterval(t *testing.T) {
	f := newFixture(t)
	for i := 1; i <= 9; i++ {
		f.invocation(finished(time.Duration(i) * time.Hour))
	}
	a := f.analyzer(f.config(), false)
	n, err := a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 4, n)

	newer := f.invocation(finished(30 * time.Minute))
	f.clock.advance(analyzer.DefaultScanInterval)
	_, err = a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.NotNil(t, f.scan(newer))
}

func TestTwoAnalyzersSharedFingerprintAcrossLabels(t *testing.T) {
	f := newFixture(t)
	const invocations = 12
	shared := javaLog
	for i := 0; i < invocations; i++ {
		bi := f.invocation(finished(time.Duration(i+1) * time.Minute * 10))
		// Each label has the shared exception plus one of its own,
		// and labels overlap between invocations.
		for _, l := range []string{"a", "m", "z"}[i%2:] {
			own := fmt.Sprintf("ERROR only in %s\n", l)
			f.test(bi, "//pkg:"+l+"_test", "PASSED", passed(fmt.Sprintf("%s%srun %d\n", shared, own, i)))
		}
	}
	analyzers := []*analyzer.Analyzer{f.analyzer(f.config(), true), f.analyzer(f.config(), true)}
	var wg sync.WaitGroup
	errs := make([]error, len(analyzers))
	for i, a := range analyzers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				n, err := a.RunOnce(f.ctx)
				if err != nil {
					errs[i] = err
					return
				}
				if n == 0 {
					return
				}
			}
		}()
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	for {
		n, err := f.analyzer(f.config(), true).RunOnce(f.ctx)
		require.NoError(t, err)
		if n == 0 {
			break
		}
	}

	d := f.daily()
	require.EqualValues(t, invocations/2, d["ci //pkg:a_test"].UncachedRuns)
	require.EqualValues(t, invocations, d["ci //pkg:m_test"].Exceptions)
	require.EqualValues(t, invocations, d["ci //pkg:z_test"].LogsScanned)
	require.Equal(t, invocations, f.db.Ent().TestHealthScan.Query().CountX(f.ctx))
}

func TestSweepCoversWindowInSlices(t *testing.T) {
	f := newFixture(t)
	// Spread over six days, with gaps of more than a slice.
	const invocations = 20
	for i := 0; i < invocations; i++ {
		f.invocation(finished(time.Duration(i)*7*time.Hour + time.Hour))
	}
	a := f.analyzer(f.config(), false)
	for i := 0; i < invocations/4; i++ {
		n, err := a.RunOnce(f.ctx)
		require.NoError(t, err)
		require.Equal(t, 4, n, "batch %d", i)
	}
	n, err := a.RunOnce(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 0, n)
	require.Equal(t, invocations, f.db.Ent().TestHealthScan.Query().CountX(f.ctx))
}

func TestReaderBackoffRecovers(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 4; i++ {
		bi := f.invocation(finished(time.Duration(i+10) * time.Hour))
		f.test(bi, "//pkg:a_test", "PASSED", passed(fmt.Sprintf("%srun %d\n", javaLog, i)))
	}
	f.bs.errFor = func(context.Context, string) error {
		return status.Error(codes.Unauthenticated, "no credentials")
	}
	a := f.analyzer(f.config(), true)
	_, backoff, err := a.RunBatchForTest(f.ctx)
	require.Error(t, err)
	require.Positive(t, backoff)

	// The reader is fixed. Newer invocations have no logs to read (build
	// only, cached or from an unscanned source): completing them proves
	// the analyzer works, so it must not stay throttled.
	f.bs.mu.Lock()
	f.bs.errFor = nil
	f.bs.mu.Unlock()
	for i := 0; i < 4; i++ {
		bi := f.invocation(finished(time.Duration(i+1) * time.Hour))
		f.test(bi, "//pkg:b_test", "PASSED", passed(""))
	}
	n, backoff, err := a.RunBatchForTest(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 4, n)
	require.Zero(t, backoff)
}
