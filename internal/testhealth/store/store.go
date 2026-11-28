package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/buildbarn/bb-portal/ent/gen/ent/instancename"
	"github.com/buildbarn/bb-portal/internal/database"
	"github.com/buildbarn/bb-portal/internal/database/sqlc"
	"github.com/buildbarn/bb-portal/internal/testhealth/extract"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// LogFindings are the findings of one scanned log.
type LogFindings struct {
	// Digest identifies the log blob as "<hex hash>-<size bytes>".
	Digest   string
	Findings []extract.Finding
}

// Store writes test health rollups.
type Store struct{}

// WriteInvocation adds the rollups and findings of one invocation to the
// daily tables. The caller owns the transaction: h should be a transaction so
// that an invocation is either counted fully or not at all.
//
// day is the UTC date of the invocation's start. findings are keyed by label
// and hold one entry per scanned log; entries with the same hash are summed,
// and each entry containing the hash counts as one run with it. The digest of
// the first entry containing a hash is its example log digest. Findings of labels
// without a rollup are ignored. exampleInvocation is recorded as an example
// for new target-fingerprint rows.
func (*Store) WriteInvocation(
	ctx context.Context,
	h database.Handle,
	day time.Time,
	source string,
	rollups map[string]*LabelRollup,
	findings map[string][]LogFindings,
	exampleInvocation uuid.UUID,
) error {
	q := h.Sqlc()
	pgDay := pgtype.Date{Time: day.UTC(), Valid: true}
	pgDay.Time = time.Date(pgDay.Time.Year(), pgDay.Time.Month(), pgDay.Time.Day(), 0, 0, 0, 0, time.UTC)
	seenAt := pgtype.Timestamptz{Time: day, Valid: true}
	example := pgtype.UUID{Bytes: exampleInvocation, Valid: exampleInvocation != uuid.Nil}

	instanceIDs := map[string]int64{}
	instanceID := func(name string) (int64, error) {
		if id, ok := instanceIDs[name]; ok {
			return id, nil
		}
		id, err := h.Ent().InstanceName.Query().Where(instancename.Name(name)).OnlyID(ctx)
		if err != nil {
			return 0, fmt.Errorf("instance name %q: %w", name, err)
		}
		instanceIDs[name] = id
		return id, nil
	}

	// Deterministic order avoids lock-order deadlocks between writers.
	labels := make([]string, 0, len(rollups))
	for l := range rollups {
		labels = append(labels, l)
	}
	sort.Strings(labels)

	for _, label := range labels {
		r := rollups[label]
		id, err := instanceID(r.InstanceName)
		if err != nil {
			return err
		}
		hist, err := json.Marshal(r.Hist[:])
		if err != nil {
			return err
		}
		if err := q.UpsertTestHealthDaily(ctx, sqlc.UpsertTestHealthDailyParams{
			InstanceNameID:    id,
			Source:            source,
			Label:             label,
			Day:               pgDay,
			UncachedRuns:      int64(r.Runs),
			Passed:            int64(r.Passed),
			Failed:            int64(r.Failed),
			Flaky:             int64(r.Flaky),
			Timeouts:          int64(r.Timeouts),
			Crashes:           int64(r.Crashes),
			DurationSumMs:     r.DurationSumMs,
			DurationHistogram: hist,
			LogsScanned:       int64(r.LogsScanned),
			ErrorLines:        int64(r.ErrorLines),
			Exceptions:        int64(r.Exceptions),
		}); err != nil {
			return fmt.Errorf("upsert daily %s: %w", label, err)
		}

		type agg struct {
			f                                 extract.Finding
			digest                            string
			runsWith, occurrences, retryLines int64
		}
		byHash := map[[16]byte]*agg{}
		var order [][16]byte
		for _, lf := range findings[label] {
			inLog := map[[16]byte]bool{}
			for _, f := range lf.Findings {
				a := byHash[f.Hash]
				if a == nil {
					a = &agg{f: f, digest: lf.Digest}
					byHash[f.Hash] = a
					order = append(order, f.Hash)
				}
				if !inLog[f.Hash] {
					inLog[f.Hash] = true
					a.runsWith++
				}
				a.occurrences += int64(f.Count)
				a.retryLines += int64(f.RetryLines)
			}
		}
		sort.Slice(order, func(i, j int) bool { return string(order[i][:]) < string(order[j][:]) })
		for _, hash := range order {
			a := byHash[hash]
			fpID, err := q.UpsertTestHealthFingerprint(ctx, sqlc.UpsertTestHealthFingerprintParams{
				InstanceNameID:    id,
				Hash:              hash[:],
				Kind:              string(a.f.Kind),
				ExceptionType:     a.f.ExceptionType,
				NormalizedMessage: a.f.Message,
				TopFrame:          a.f.TopFrame,
				Bad:               a.f.Bad,
				Excerpt:           a.f.Excerpt,
				SeenAt:            seenAt,
			})
			if err != nil {
				return fmt.Errorf("upsert fingerprint: %w", err)
			}
			if err := q.UpsertTestHealthTargetFingerprintDaily(ctx, sqlc.UpsertTestHealthTargetFingerprintDailyParams{
				InstanceNameID:      id,
				Source:              source,
				Label:               label,
				FingerprintID:       fpID,
				Day:                 pgDay,
				RunsWith:            a.runsWith,
				Occurrences:         a.occurrences,
				RetryLines:          a.retryLines,
				ExampleInvocationID: example,
				ExampleLogDigest:    a.digest,
			}); err != nil {
				return fmt.Errorf("upsert target fingerprint: %w", err)
			}
		}
	}
	return nil
}
