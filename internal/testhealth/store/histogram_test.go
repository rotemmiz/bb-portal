package store_test

import (
	"testing"

	"github.com/buildbarn/bb-portal/internal/testhealth/store"
	"github.com/stretchr/testify/require"
)

func TestHistogramBuckets(t *testing.T) {
	bucketOf := func(ms int64) int {
		var h store.Histogram
		h.Add(ms)
		for i, c := range h {
			if c == 1 {
				return i
			}
		}
		return -1
	}
	require.Equal(t, 0, bucketOf(0))
	require.Equal(t, 0, bucketOf(50))
	require.Equal(t, 0, bucketOf(100))
	require.Equal(t, 0, bucketOf(124))
	require.Equal(t, 1, bucketOf(125))
	require.Equal(t, 39, bucketOf(10*3600*1000))

	var h store.Histogram
	for _, ms := range []int64{1000, 2000, 3000} {
		h.Add(ms)
	}
	median, ok := h.Median()
	require.True(t, ok)
	require.InDelta(t, 2000, median, 2000*0.125)

	_, ok = store.Histogram{}.Median()
	require.False(t, ok)

	var a, b store.Histogram
	a.Add(50)
	b.Add(50)
	b.Add(125)
	m := store.Merge(a, b)
	require.EqualValues(t, 2, m[0])
	require.EqualValues(t, 1, m[1])
}
