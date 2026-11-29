package store_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/buildbarn/bb-portal/internal/database/dbauthservice"
	"github.com/buildbarn/bb-portal/internal/database/embedded"
	"github.com/buildbarn/bb-portal/internal/database/sqlc"
	"github.com/buildbarn/bb-portal/test/testutils"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/require"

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
	defer dbProvider.Cleanup()
	m.Run()
}

func ts(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t, Valid: true}
}

func date(t time.Time) pgtype.Date {
	return pgtype.Date{Time: t, Valid: true}
}

func TestUpserts(t *testing.T) {
	ctx := dbauthservice.NewContextWithDbAuthServiceBypass(context.Background())
	db := testutils.SetupTestDB(t, dbProvider)
	q := db.Sqlc()
	instance := testutils.CreateInstanceName(ctx, t, db.Ent(), "instance")
	day := time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC)

	t.Run("Daily", func(t *testing.T) {
		params := sqlc.UpsertTestHealthDailyParams{
			InstanceNameID:    instance.ID,
			Source:            "main",
			Label:             "//foo:bar_test",
			Day:               date(day),
			UncachedRuns:      3,
			Passed:            1,
			Failed:            1,
			Flaky:             1,
			Timeouts:          1,
			Crashes:           1,
			DurationSumMs:     1000,
			DurationHistogram: []byte("[1, 0, 2]"),
			LogsScanned:       2,
			ErrorLines:        5,
			Exceptions:        1,
		}
		require.NoError(t, q.UpsertTestHealthDaily(ctx, params))
		require.NoError(t, q.UpsertTestHealthDaily(ctx, params))

		rows, err := q.ListTestHealthDaily(ctx, sqlc.ListTestHealthDailyParams{
			InstanceNames: []string{"instance"},
			FromDay:       date(day),
			ToDay:         date(day),
		})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		row := rows[0]
		require.EqualValues(t, 6, row.UncachedRuns)
		require.EqualValues(t, 2, row.Passed)
		require.EqualValues(t, 2, row.Failed)
		require.EqualValues(t, 2, row.Flaky)
		require.EqualValues(t, 2, row.Timeouts)
		require.EqualValues(t, 2, row.Crashes)
		require.EqualValues(t, 2000, row.DurationSumMs)
		require.JSONEq(t, "[2, 0, 4]", string(row.DurationHistogram))
		require.EqualValues(t, 4, row.LogsScanned)
		require.EqualValues(t, 10, row.ErrorLines)
		require.EqualValues(t, 2, row.Exceptions)

		// ent can load the row, including the histogram.
		entRow := db.Ent().TestHealthDaily.Query().OnlyX(ctx)
		require.Equal(t, []int{2, 0, 4}, entRow.DurationHistogram)

		// A different source is a different row.
		params.Source = "branch"
		require.NoError(t, q.UpsertTestHealthDaily(ctx, params))
		rows, err = q.ListTestHealthDaily(ctx, sqlc.ListTestHealthDailyParams{
			InstanceNames: []string{"instance"},
			FromDay:       date(day),
			ToDay:         date(day),
			Source:        pgtype.Text{String: "branch", Valid: true},
		})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.EqualValues(t, 3, rows[0].UncachedRuns)
	})

	fingerprintParams := sqlc.UpsertTestHealthFingerprintParams{
		InstanceNameID:    instance.ID,
		Hash:              []byte("0123456789abcdef"),
		Kind:              "exception",
		ExceptionType:     "SomeException",
		NormalizedMessage: "failed to <N>",
		TopFrame:          "pkg.Class.method",
		Bad:               true,
		Excerpt:           "first excerpt",
		SeenAt:            ts(now),
	}

	var fingerprintID int64
	t.Run("Fingerprint", func(t *testing.T) {
		var err error
		fingerprintID, err = q.UpsertTestHealthFingerprint(ctx, fingerprintParams)
		require.NoError(t, err)

		later := fingerprintParams
		later.Excerpt = "second excerpt"
		later.SeenAt = ts(now.Add(time.Hour))
		secondID, err := q.UpsertTestHealthFingerprint(ctx, later)
		require.NoError(t, err)
		require.Equal(t, fingerprintID, secondID)

		// An earlier sighting must not move last_seen backwards.
		earlier := fingerprintParams
		earlier.SeenAt = ts(now.Add(-time.Hour))
		_, err = q.UpsertTestHealthFingerprint(ctx, earlier)
		require.NoError(t, err)

		fp := db.Ent().TestHealthFingerprint.GetX(ctx, fingerprintID)
		require.Equal(t, "first excerpt", fp.Excerpt)
		require.True(t, fp.LastSeen.Equal(now.Add(time.Hour)), fp.LastSeen)
		require.True(t, fp.FirstSeen.Equal(now.Add(-time.Hour)), fp.FirstSeen)
	})

	t.Run("TargetFingerprintDaily", func(t *testing.T) {
		exampleInvocation := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
		params := sqlc.UpsertTestHealthTargetFingerprintDailyParams{
			InstanceNameID:      instance.ID,
			Source:              "main",
			Label:               "//foo:bar_test",
			FingerprintID:       fingerprintID,
			Day:                 date(day),
			RunsWith:            1,
			Occurrences:         4,
			RetryLines:          2,
			ExampleInvocationID: exampleInvocation,
			ExampleLogDigest:    "first",
		}
		require.NoError(t, q.UpsertTestHealthTargetFingerprintDaily(ctx, params))
		params.ExampleInvocationID = pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
		params.ExampleLogDigest = "second"
		require.NoError(t, q.UpsertTestHealthTargetFingerprintDaily(ctx, params))

		rows, err := q.ListTestHealthFingerprintsByLabel(ctx, sqlc.ListTestHealthFingerprintsByLabelParams{
			InstanceNames: []string{"instance"},
			FromDay:       date(day),
			ToDay:         date(day),
		})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.EqualValues(t, 2, rows[0].RunsWith)
		require.EqualValues(t, 8, rows[0].Occurrences)
		require.EqualValues(t, 4, rows[0].RetryLines)
		require.Equal(t, exampleInvocation, rows[0].ExampleInvocationID)
		require.Equal(t, "first", rows[0].ExampleLogDigest)

		counts, err := q.ListTestHealthFingerprintLabelCounts(ctx, sqlc.ListTestHealthFingerprintLabelCountsParams{
			InstanceNames: []string{"instance"},
			FromDay:       date(day),
			ToDay:         date(day),
		})
		require.NoError(t, err)
		require.Len(t, counts, 1)
		require.EqualValues(t, 1, counts[0].LabelCount)
	})

	t.Run("DeleteExpired", func(t *testing.T) {
		// Nothing is older than the cutoff.
		deleted, err := q.DeleteExpiredTestHealth(ctx, date(day))
		require.NoError(t, err)
		require.EqualValues(t, 0, deleted)

		// Everything is: 2 daily rows, 1 target fingerprint row, 1
		// fingerprint.
		deleted, err = q.DeleteExpiredTestHealth(ctx, date(day.AddDate(0, 0, 10)))
		require.NoError(t, err)
		require.EqualValues(t, 4, deleted)
		require.Equal(t, 0, db.Ent().TestHealthDaily.Query().CountX(ctx))
		require.Equal(t, 0, db.Ent().TestHealthFingerprint.Query().CountX(ctx))
	})
}

func TestScanClaims(t *testing.T) {
	ctx := dbauthservice.NewContextWithDbAuthServiceBypass(context.Background())
	db := testutils.SetupTestDB(t, dbProvider)
	q := db.Sqlc()
	instance := testutils.CreateInstanceName(ctx, t, db.Ent(), "instance")

	now := time.Now()
	inv := testutils.StartCreateInvocation(db.Ent(), instance).
		SetStartedAt(now.Add(-time.Hour)).
		SetEndedAt(now.Add(-50 * time.Minute)).
		SetExitCodeName("SUCCESS").
		SaveX(ctx)
	// Not finished: must never be listed.
	testutils.StartCreateInvocation(db.Ent(), instance).
		SetStartedAt(now.Add(-time.Hour)).
		SaveX(ctx)
	// Finished, but too old for the backfill window.
	testutils.StartCreateInvocation(db.Ent(), instance).
		SetStartedAt(now.Add(-100 * time.Hour)).
		SetEndedAt(now.Add(-99 * time.Hour)).
		SetBepCompleted(true).
		SaveX(ctx)
	// Finished a moment ago: inside the grace period.
	testutils.StartCreateInvocation(db.Ent(), instance).
		SetStartedAt(now.Add(-time.Minute)).
		SetEndedAt(now).
		SetExitCodeName("SUCCESS").
		SaveX(ctx)

	// staleAfter is the claim age (database clock) after which a running
	// claim may be taken over.
	list := func(staleAfter time.Duration) []sqlc.ListInvocationsReadyToScanRow {
		rows, err := q.ListInvocationsReadyToScan(ctx, sqlc.ListInvocationsReadyToScanParams{
			GraceCutoff:       ts(now.Add(-2 * time.Minute)),
			StartedFrom:       ts(now.Add(-24 * time.Hour)),
			StaleAfterSeconds: int64(staleAfter.Seconds()),
			Lim:               10,
		})
		require.NoError(t, err)
		return rows
	}
	claim := func(by string, staleAfter time.Duration) bool {
		n, err := q.ClaimTestHealthScan(ctx, sqlc.ClaimTestHealthScanParams{
			BazelInvocationID: inv.ID,
			ClaimedBy:         by,
			StaleAfterSeconds: int64(staleAfter.Seconds()),
		})
		require.NoError(t, err)
		return n == 1
	}
	complete := func(by string) int64 {
		n, err := q.CompleteTestHealthScan(ctx, sqlc.CompleteTestHealthScanParams{
			BazelInvocationID: inv.ID,
			ClaimedBy:         by,
			LogsScanned:       3,
			BytesRead:         100,
			ReadErrors:        1,
		})
		require.NoError(t, err)
		return n
	}
	// A claim younger than an hour is fresh.
	freshAge := time.Hour

	rows := list(freshAge)
	require.Len(t, rows, 1)
	require.Equal(t, inv.ID, rows[0].ID)

	// The second claim loses against a fresh one.
	require.True(t, claim("a", freshAge))
	require.False(t, claim("b", freshAge))
	require.Empty(t, list(freshAge))

	// A stale running claim can be taken over, and is listed again.
	// A negative age makes every running claim stale.
	staleAge := -time.Hour
	require.Len(t, list(staleAge), 1)
	require.True(t, claim("b", staleAge))

	// The previous owner can no longer complete it.
	require.EqualValues(t, 0, complete("a"))
	require.EqualValues(t, 1, complete("b"))
	scan := db.Ent().TestHealthScan.Query().OnlyX(ctx)
	require.EqualValues(t, "done", scan.State)
	require.NotNil(t, scan.CompletedAt)
	require.EqualValues(t, 3, scan.LogsScanned)
	require.EqualValues(t, 100, scan.BytesRead)
	require.EqualValues(t, 1, scan.ReadErrors)
	require.Equal(t, "b", scan.ClaimedBy)

	// Done scans are neither listed, claimed nor completed again.
	require.Empty(t, list(staleAge))
	require.False(t, claim("c", staleAge))
	require.EqualValues(t, 0, complete("b"))

	// Scans go away with their invocation.
	db.Ent().BazelInvocation.DeleteOneID(inv.ID).ExecX(ctx)
	require.Equal(t, 0, db.Ent().TestHealthScan.Query().CountX(ctx))
}

// TestDeleteExpiredFingerprintsInUTC checks that the fingerprint cutoff is
// midnight UTC, whatever the session time zone.
func TestDeleteExpiredFingerprintsInUTC(t *testing.T) {
	ctx := dbauthservice.NewContextWithDbAuthServiceBypass(context.Background())
	db, conn := testutils.SetupTestDBWithConn(t, dbProvider)
	inst := testutils.CreateInstanceName(ctx, t, db.Ent(), "instance")
	cutoff := time.Date(2025, 3, 10, 0, 0, 0, 0, time.UTC)
	upsert := func(hash byte, seen time.Time) {
		_, err := db.Sqlc().UpsertTestHealthFingerprint(ctx, sqlc.UpsertTestHealthFingerprintParams{
			InstanceNameID: inst.ID,
			Hash:           []byte{hash, 15: 0},
			Kind:           "error",
			SeenAt:         ts(seen),
		})
		require.NoError(t, err)
	}
	upsert(1, cutoff.Add(-time.Hour))   // before the cutoff: deleted
	upsert(2, cutoff.Add(6*time.Hour))  // on the cutoff day: kept
	// The test database has a single connection, so this applies to the
	// statement below. Midnight here is noon UTC.
	_, err := conn.ExecContext(ctx, "SET TIME ZONE 'Etc/GMT+12'")
	require.NoError(t, err)

	_, err = db.Sqlc().DeleteExpiredTestHealth(ctx, date(cutoff))
	require.NoError(t, err)
	left := db.Ent().TestHealthFingerprint.Query().AllX(ctx)
	require.Len(t, left, 1)
	require.Equal(t, byte(2), left[0].Hash[0])
}
