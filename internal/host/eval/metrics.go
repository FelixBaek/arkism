package eval

import (
	"math"
	"sort"
)

// RecallAtK is the share of expected ids found in the first k ranked ids (k <= 0: the whole list).
// Repeated ids count once. With no expected ids there is nothing to find and the answer is 0.
func RecallAtK(ranked, expected []string, k int) float64 {
	want := set(expected)
	if len(want) == 0 {
		return 0
	}
	found := map[string]bool{}
	for _, id := range top(ranked, k) {
		if want[id] {
			found[id] = true
		}
	}
	return float64(len(found)) / float64(len(want))
}

// ReciprocalRank is 1/rank of the first expected id within the first k ranked ids, 0 when none is there.
// Its mean over queries is MRR@K.
func ReciprocalRank(ranked, expected []string, k int) float64 {
	want := set(expected)
	for i, id := range top(ranked, k) {
		if want[id] {
			return 1 / float64(i+1)
		}
	}
	return 0
}

// Percentile is the nearest-rank percentile p (0..100) of values, the same rule as
// evaluation/skill-route-v1/route_eval.py so the two reports agree. ok is false with no values.
func Percentile(values []float64, p float64) (v float64, ok bool) {
	if len(values) == 0 {
		return 0, false
	}
	ordered := append([]float64(nil), values...)
	sort.Float64s(ordered)
	i := int(math.RoundToEven(p / 100 * float64(len(ordered)-1)))
	return ordered[max(0, min(len(ordered)-1, i))], true
}

// Mean is the arithmetic mean; ok is false with no values.
func Mean(values []float64) (v float64, ok bool) {
	if len(values) == 0 {
		return 0, false
	}
	sum := 0.0
	for _, x := range values {
		sum += x
	}
	return sum / float64(len(values)), true
}

func top(ranked []string, k int) []string {
	if k > 0 && len(ranked) > k {
		return ranked[:k]
	}
	return ranked
}

func set(ids []string) map[string]bool {
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out
}
