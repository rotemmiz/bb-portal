package store

import "math"

// Histogram is a fixed log-scale duration histogram. Bucket i covers
// [100ms*1.25^i, 100ms*1.25^(i+1)). Bucket 0 also takes everything below
// 100 ms and the last bucket everything above its lower bound.
type Histogram [HistogramBuckets]int32

const (
	// HistogramBuckets is the number of buckets of a Histogram.
	HistogramBuckets = 40

	histogramBaseMs = 100.0
	histogramFactor = 1.25
)

// bucketLowerMs[i] is the inclusive lower bound of bucket i in milliseconds.
var bucketLowerMs = func() (b [HistogramBuckets]float64) {
	for i := range b {
		b[i] = histogramBaseMs * math.Pow(histogramFactor, float64(i))
	}
	return b
}()

// Add counts one duration.
func (h *Histogram) Add(ms int64) {
	i := HistogramBuckets - 1
	for i > 0 && float64(ms) < bucketLowerMs[i] {
		i--
	}
	h[i]++
}

// Median returns the geometric midpoint of the bucket holding the 50th
// percentile. ok is false if the histogram is empty.
func (h Histogram) Median() (ms float64, ok bool) {
	var total int64
	for _, c := range h {
		total += int64(c)
	}
	if total == 0 {
		return 0, false
	}
	target := (total + 1) / 2
	var cum int64
	for i, c := range h {
		cum += int64(c)
		if cum >= target {
			return histogramBaseMs * math.Pow(histogramFactor, float64(i)+0.5), true
		}
	}
	return 0, false
}

// Merge adds histograms element-wise.
func Merge(hs ...Histogram) Histogram {
	var out Histogram
	for _, h := range hs {
		for i, c := range h {
			out[i] += c
		}
	}
	return out
}
