package store

import (
	"bytes"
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

	// Locks are taken in one global order, so that concurrent writers
	// (several analyzers) cannot deadlock: first all fingerprints, sorted
	// by instance name and hash across all labels, then the
	// target-fingerprint rows sorted by label and hash, then the daily
	// rows sorted by label. Fingerprints shared by many labels are the
	// rows writers most often meet on; taking them first means that a
	// writer waiting for one holds no label row.
	labels := make([]string, 0, len(rollups))
	for l := range rollups {
		labels = append(labels, l)
	}
	sort.Strings(labels)

	type agg struct {
		f                                 extract.Finding
		digest                            string
		runsWith, occurrences, retryLines int64
	}
	type fpKey struct {
		instanceID int64
		hash       [16]byte
	}
	type tfdRow struct {
		label      string
		instanceID int64
		hash       [16]byte
		a          *agg
	}
	labelInstance := map[string]int64{}
	fingerprints := map[fpKey]extract.Finding{}
	var tfds []tfdRow
	for _, label := range labels {
		id, err := instanceID(rollups[label].InstanceName)
		if err != nil {
			return err
		}
		labelInstance[label] = id
		byHash := map[[16]byte]*agg{}
		for _, lf := range findings[label] {
			inLog := map[[16]byte]bool{}
			for _, f := range lf.Findings {
				a := byHash[f.Hash]
				if a == nil {
					a = &agg{f: f, digest: lf.Digest}
					byHash[f.Hash] = a
					tfds = append(tfds, tfdRow{label: label, instanceID: id, hash: f.Hash, a: a})
					// The first label (in label order) supplies the
					// fingerprint's text.
					k := fpKey{id, f.Hash}
					if _, ok := fingerprints[k]; !ok {
						fingerprints[k] = f
					}
				}
				if !inLog[f.Hash] {
					inLog[f.Hash] = true
					a.runsWith++
				}
				a.occurrences += int64(f.Count)
				a.retryLines += int64(f.RetryLines)
			}
		}
	}

	// Phase 1: fingerprints.
	fpKeys := make([]fpKey, 0, len(fingerprints))
	for k := range fingerprints {
		fpKeys = append(fpKeys, k)
	}
	sort.Slice(fpKeys, func(i, j int) bool {
		if fpKeys[i].instanceID != fpKeys[j].instanceID {
			return fpKeys[i].instanceID < fpKeys[j].instanceID
		}
		return bytes.Compare(fpKeys[i].hash[:], fpKeys[j].hash[:]) < 0
	})
	fpIDs := make(map[fpKey]int64, len(fpKeys))
	for _, k := range fpKeys {
		f := fingerprints[k]
		fpID, err := q.UpsertTestHealthFingerprint(ctx, sqlc.UpsertTestHealthFingerprintParams{
			InstanceNameID:    k.instanceID,
			Hash:              k.hash[:],
			Kind:              string(f.Kind),
			ExceptionType:     f.ExceptionType,
			NormalizedMessage: f.Message,
			TopFrame:          f.TopFrame,
			Bad:               f.Bad,
			Excerpt:           f.Excerpt,
			SeenAt:            seenAt,
		})
		if err != nil {
			return fmt.Errorf("upsert fingerprint: %w", err)
		}
		fpIDs[k] = fpID
	}

	// Phase 2: target-fingerprint rows, by label and hash.
	sort.Slice(tfds, func(i, j int) bool {
		if tfds[i].label != tfds[j].label {
			return tfds[i].label < tfds[j].label
		}
		return bytes.Compare(tfds[i].hash[:], tfds[j].hash[:]) < 0
	})
	for _, r := range tfds {
		if err := q.UpsertTestHealthTargetFingerprintDaily(ctx, sqlc.UpsertTestHealthTargetFingerprintDailyParams{
			InstanceNameID:      r.instanceID,
			Source:              source,
			Label:               r.label,
			FingerprintID:       fpIDs[fpKey{r.instanceID, r.hash}],
			Day:                 pgDay,
			RunsWith:            r.a.runsWith,
			Occurrences:         r.a.occurrences,
			RetryLines:          r.a.retryLines,
			ExampleInvocationID: example,
			ExampleLogDigest:    r.a.digest,
		}); err != nil {
			return fmt.Errorf("upsert target fingerprint: %w", err)
		}
	}

	// Phase 3: daily rows, by label.
	for _, label := range labels {
		r := rollups[label]
		hist, err := json.Marshal(r.Hist[:])
		if err != nil {
			return err
		}
		if err := q.UpsertTestHealthDaily(ctx, sqlc.UpsertTestHealthDailyParams{
			InstanceNameID:    labelInstance[label],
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
	}
	return nil
}
