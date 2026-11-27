package testinsights

import (
	"container/list"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"sync"

	"github.com/buildbarn/bb-portal/internal/database/sqlc"
	"github.com/buildbarn/bb-portal/internal/graphql/helpers"
	"github.com/buildbarn/bb-portal/internal/graphql/model"
)

// baselineCacheBudget bounds the baseline cache by the number of tests it
// holds across all invocations. A cached test takes a cachedBaseline (32
// bytes) and at most BaselineRuns cachedRuns (8 bytes each), so at most
// ~200 bytes; the budget therefore caps the cache at ~100 MB. It fits ~20
// invocations of 25k tests, or many more smaller ones.
const baselineCacheBudget = 500_000

// baselineEntry holds the baselines of all tests of one invocation in a
// compact form; model objects are built per response.
type baselineEntry struct {
	// final is set when the invocation had completed when the entry was
	// computed or last checked, so no test summaries can be missing.
	final bool
	// tests is sorted by test summary ID.
	tests []cachedBaseline
	// runs holds the recent runs of all tests, oldest to newest per test.
	runs []cachedRun
	// statuses interns the status names referenced by cachedRun.status.
	statuses []string
}

type cachedBaseline struct {
	testSummaryID int64
	medianMs      float64
	hasMedian     bool
	runCount      int32
	// runsStart and runsEnd delimit the recent runs of the test in
	// baselineEntry.runs.
	runsStart, runsEnd int32
}

type cachedRun struct {
	durationMs int32
	status     uint16
}

// newBaselineEntry converts the rows of the baselines query.
func newBaselineEntry(rows []sqlc.ListInvocationTestBaselinesRow, final bool) (*baselineEntry, error) {
	entry := &baselineEntry{
		final: final,
		tests: make([]cachedBaseline, 0, len(rows)),
	}
	statusIndex := map[string]uint16{}
	for _, row := range rows {
		var pairs [][2]json.RawMessage
		if err := json.Unmarshal(row.Recent, &pairs); err != nil {
			return nil, fmt.Errorf("recent runs of test summary %d: %w", row.TestSummaryID, err)
		}
		test := cachedBaseline{
			testSummaryID: row.TestSummaryID,
			medianMs:      row.MedianMs.Float64,
			hasMedian:     row.MedianMs.Valid,
			runCount:      int32(row.RunCount),
			runsStart:     int32(len(entry.runs)),
		}
		for _, pair := range pairs {
			var durationMs int64
			var status string
			if err := json.Unmarshal(pair[0], &durationMs); err != nil {
				return nil, fmt.Errorf("recent runs of test summary %d: %w", row.TestSummaryID, err)
			}
			if err := json.Unmarshal(pair[1], &status); err != nil {
				return nil, fmt.Errorf("recent runs of test summary %d: %w", row.TestSummaryID, err)
			}
			index, ok := statusIndex[status]
			if !ok {
				if len(entry.statuses) > math.MaxUint16 {
					return nil, fmt.Errorf("too many distinct test statuses")
				}
				index = uint16(len(entry.statuses))
				statusIndex[status] = index
				entry.statuses = append(entry.statuses, status)
			}
			entry.runs = append(entry.runs, cachedRun{
				durationMs: int32(min(max(durationMs, 0), math.MaxInt32)),
				status:     index,
			})
		}
		test.runsEnd = int32(len(entry.runs))
		entry.tests = append(entry.tests, test)
	}
	sort.Slice(entry.tests, func(i, j int) bool {
		return entry.tests[i].testSummaryID < entry.tests[j].testSummaryID
	})
	return entry, nil
}

// covers reports whether the entry has a baseline for every one of the
// given test summary IDs.
func (e *baselineEntry) covers(testSummaryIDs []int64) bool {
	for _, id := range testSummaryIDs {
		i := sort.Search(len(e.tests), func(i int) bool { return e.tests[i].testSummaryID >= id })
		if i == len(e.tests) || e.tests[i].testSummaryID != id {
			return false
		}
	}
	return true
}

// toModel builds the response, ordered by test summary ID.
func (e *baselineEntry) toModel() []*model.TestBaseline {
	baselines := make([]*model.TestBaseline, 0, len(e.tests))
	runs := make([]model.BaselineRun, len(e.runs))
	for i, run := range e.runs {
		runs[i] = model.BaselineRun{DurationMs: int(run.durationMs), Status: e.statuses[run.status]}
	}
	for i := range e.tests {
		test := &e.tests[i]
		baseline := &model.TestBaseline{
			TestSummaryID: helpers.GraphQLIDFromTypeAndID("TestSummary", test.testSummaryID),
			RunCount:      int(test.runCount),
			Recent:        make([]*model.BaselineRun, 0, test.runsEnd-test.runsStart),
		}
		if test.hasMedian {
			// Copied: the entry is shared by all readers of the cache.
			medianMs := test.medianMs
			baseline.MedianMs = &medianMs
		}
		for j := test.runsStart; j < test.runsEnd; j++ {
			baseline.Recent = append(baseline.Recent, &runs[j])
		}
		baselines = append(baselines, baseline)
	}
	return baselines
}

// weight is the cost of an entry against baselineCacheBudget. Empty
// entries still count, so they cannot accumulate without bound.
func (e *baselineEntry) weight() int {
	return len(e.tests) + 1
}

// baselineCache is an LRU of baseline entries keyed by invocation
// database ID, bounded by the total weight of its entries.
type baselineCache struct {
	mu     sync.Mutex
	budget int
	weight int
	order  *list.List // of *baselineCacheItem, most recently used first
	items  map[int64]*list.Element
}

type baselineCacheItem struct {
	key   int64
	entry *baselineEntry
}

func newBaselineCache(budget int) *baselineCache {
	return &baselineCache{
		budget: budget,
		order:  list.New(),
		items:  map[int64]*list.Element{},
	}
}

func (c *baselineCache) get(key int64) (*baselineEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(element)
	return element.Value.(*baselineCacheItem).entry, true
}

// add stores an entry, replacing any entry for the same key and evicting
// the least recently used entries to stay within the budget. Entries are
// never modified once added, so readers can use them without locking.
func (c *baselineCache) add(key int64, entry *baselineEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if element, ok := c.items[key]; ok {
		c.remove(element)
	}
	if entry.weight() > c.budget {
		return
	}
	c.items[key] = c.order.PushFront(&baselineCacheItem{key: key, entry: entry})
	c.weight += entry.weight()
	for c.weight > c.budget {
		c.remove(c.order.Back())
	}
}

func (c *baselineCache) remove(element *list.Element) {
	item := c.order.Remove(element).(*baselineCacheItem)
	delete(c.items, item.key)
	c.weight -= item.entry.weight()
}
