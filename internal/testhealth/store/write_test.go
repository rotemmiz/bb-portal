package store_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/buildbarn/bb-portal/internal/database"
	"github.com/buildbarn/bb-portal/internal/database/dbauthservice"
	"github.com/buildbarn/bb-portal/internal/database/sqlc"
	"github.com/buildbarn/bb-portal/internal/testhealth/extract"
	"github.com/buildbarn/bb-portal/internal/testhealth/store"
	"github.com/buildbarn/bb-portal/test/testutils"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"
)

func TestWriteInvocationAddsUp(t *testing.T) {
	ctx := dbauthservice.NewContextWithDbAuthServiceBypass(context.Background())
	db := testutils.SetupTestDB(t, dbProvider)
	testutils.CreateInstanceName(ctx, t, db.Ent(), "instance")
	day := time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)
	s := &store.Store{}
	label := "//foo:bar_test"

	finding := func(count int) extract.Finding {
		return extract.Finding{
			Hash:          [16]byte{1, 2, 3},
			Kind:          extract.KindException,
			ExceptionType: "SomeException",
			Message:       "failed to <N>",
			TopFrame:      "pkg.Class.method",
			Bad:           true,
			Count:         count,
			RetryLines:    1,
			Excerpt:       "excerpt",
		}
	}
	write := func(source string, attempts []attempt, findings map[string][]store.LogFindings, inv uuid.UUID) {
		rollups := store.BuildRollups(attempts)
		for _, r := range rollups {
			r.AddLog(attempts[0], extract.Result{ErrorLines: 2, Exceptions: 1})
		}
		require.NoError(t, s.WriteInvocation(ctx, db, day, source, rollups, findings, inv))
	}
	pass := attempt{Label: label, InstanceName: "instance", SummaryID: 1, OverallStatus: "PASSED", Status: "PASSED", DurationMs: 1000}
	fail := attempt{Label: label, InstanceName: "instance", SummaryID: 2, OverallStatus: "FAILED", Status: "FAILED", ExitCode: 1, DurationMs: 2000}

	inv1, inv2 := uuid.New(), uuid.New()
	// Source A sees the label pass and fail, source B only fails.
	write("a", []attempt{pass, fail}, map[string][]store.LogFindings{label: {{Digest: "d1-10", Findings: []extract.Finding{finding(3)}}, {Digest: "d2-20", Findings: []extract.Finding{finding(2)}}}}, inv1)
	write("a", []attempt{pass}, map[string][]store.LogFindings{label: {{Digest: "d3-30", Findings: []extract.Finding{finding(1)}}}}, inv2)
	write("b", []attempt{fail}, nil, inv2)

	list := func(source string) sqlc.ListTestHealthDailyRow {
		rows, err := db.Sqlc().ListTestHealthDaily(ctx, sqlc.ListTestHealthDailyParams{
			InstanceNames: []string{"instance"},
			FromDay:       date(day),
			ToDay:         date(day),
			Source:        text(source),
		})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0]
	}
	a := list("a")
	require.EqualValues(t, 3, a.UncachedRuns)
	require.EqualValues(t, 2, a.Passed)
	require.EqualValues(t, 1, a.Failed)
	require.EqualValues(t, 4000, a.DurationSumMs)
	require.EqualValues(t, 2, a.LogsScanned)
	require.EqualValues(t, 4, a.ErrorLines)
	require.EqualValues(t, 2, a.Exceptions)
	var hist []int
	require.NoError(t, json.Unmarshal(a.DurationHistogram, &hist))
	require.Len(t, hist, 40)
	// 1000ms and 1000ms land in one bucket, 2000ms in another.
	var sum int
	for _, c := range hist {
		sum += c
	}
	require.Equal(t, 3, sum)
	var h store.Histogram
	h.Add(1000)
	require.Equal(t, 2, hist[indexOf(h)])

	// Derived flakiness is per source.
	b := list("b")
	require.True(t, a.Passed > 0 && a.Failed > 0)
	require.False(t, b.Passed > 0 && b.Failed > 0)
	require.EqualValues(t, 1, b.Failed)

	fps, err := db.Sqlc().ListTestHealthFingerprintsByLabel(ctx, sqlc.ListTestHealthFingerprintsByLabelParams{
		InstanceNames: []string{"instance"},
		FromDay:       date(day),
		ToDay:         date(day),
		Source:        text("a"),
	})
	require.NoError(t, err)
	require.Len(t, fps, 1)
	require.EqualValues(t, 3, fps[0].RunsWith)
	require.EqualValues(t, 6, fps[0].Occurrences)
	require.EqualValues(t, 3, fps[0].RetryLines)
	require.Equal(t, inv1[:], fps[0].ExampleInvocationID.Bytes[:])
	require.Equal(t, "d1-10", fps[0].ExampleLogDigest)
	require.Equal(t, 1, db.Ent().TestHealthFingerprint.Query().CountX(ctx))
}

func text(s string) pgtype.Text {
	return pgtype.Text{String: s, Valid: true}
}

func indexOf(h store.Histogram) int {
	for i, c := range h {
		if c > 0 {
			return i
		}
	}
	return -1
}

// TestWriteInvocationLockOrder checks that writers of overlapping labels
// sharing a fingerprint cannot deadlock: WriteInvocation takes the
// fingerprint locks before any label lock, so a writer waiting for a
// fingerprint holds no label row that another writer could need.
func TestWriteInvocationLockOrder(t *testing.T) {
	ctx := dbauthservice.NewContextWithDbAuthServiceBypass(context.Background())
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	db, conn := testutils.SetupTestDBWithConn(t, dbProvider)
	conn.SetMaxOpenConns(4)
	testutils.CreateInstanceName(ctx, t, db.Ent(), "instance")
	day := time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)
	s := &store.Store{}

	shared := extract.Finding{Hash: [16]byte{1}, Kind: extract.KindError, Message: "shared", Count: 1}
	other := extract.Finding{Hash: [16]byte{2}, Kind: extract.KindError, Message: "other", Count: 1}
	write := func(h database.Handle, findings map[string][]extract.Finding) error {
		rollups := map[string]*store.LabelRollup{}
		byLabel := map[string][]store.LogFindings{}
		for label, fs := range findings {
			rollups[label] = &store.LabelRollup{InstanceName: "instance", Label: label, Runs: 1}
			byLabel[label] = []store.LogFindings{{Digest: "d-1", Findings: fs}}
		}
		return s.WriteInvocation(ctx, h, day, "ci", rollups, byLabel, uuid.New())
	}
	// Rows exist already, so that the upserts below update (and lock)
	// them.
	require.NoError(t, write(db, map[string][]extract.Finding{
		"//a:test": {shared, other},
		"//m:test": {shared},
	}))

	// Writer A holds the label //m:test and the shared fingerprint.
	txA, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer txA.Rollback()
	require.NoError(t, write(txA, map[string][]extract.Finding{"//m:test": {shared}}))

	// Writer B, with labels //a:test and //m:test, blocks on the shared
	// fingerprint.
	txB, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer txB.Rollback()
	errB := make(chan error, 1)
	go func() {
		errB <- write(txB, map[string][]extract.Finding{"//a:test": {shared}, "//m:test": {shared}})
	}()
	require.Eventually(t, func() bool {
		var waiting int
		require.NoError(t, conn.QueryRowContext(ctx, "SELECT count(*) FROM pg_locks WHERE NOT granted").Scan(&waiting))
		return waiting > 0
	}, 10*time.Second, 10*time.Millisecond)

	// Writer A now needs the label //a:test. Had B locked it before
	// waiting, this would be a deadlock and one of them would abort.
	require.NoError(t, write(txA, map[string][]extract.Finding{"//a:test": {other}}))
	require.NoError(t, txA.Commit())
	require.NoError(t, <-errB)
	require.NoError(t, txB.Commit())
}
