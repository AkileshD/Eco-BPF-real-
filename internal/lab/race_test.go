package lab

import (
	"math"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/loadgen/load"
)

func TestCountAt(t *testing.T) {
	t0 := time.Date(2027, 2, 1, 9, 0, 0, 0, time.UTC)
	at := func(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }
	counts := []count{{at(1), 10}, {at(2), 20}, {at(4), 60}}
	for s, want := range map[float64]float64{0: 10, 1: 10, 1.5: 15, 2: 20, 3: 40, 4: 60, 9: 60} {
		if got := countAt(counts, at(s)); math.Abs(got-want) > 1e-9 {
			t.Errorf("at %v s: %v, want %v", s, got, want)
		}
	}
	if countAt(nil, t0) != 0 {
		t.Error("nothing counted is not 0")
	}
}

func TestMean(t *testing.T) {
	stats := func(n uint64, mean time.Duration) load.Stats {
		return load.Stats{Requests: n, Actions: []load.ActionStats{{Requests: n, Mean: mean}}}
	}
	// 10 requests of 2 ms, then 10 of 4 ms: the mean of all is 3 ms.
	if got := mean(stats(10, 2*time.Millisecond), stats(20, 3*time.Millisecond)); math.Abs(got-4) > 1e-9 {
		t.Errorf("mean of the last 10: %v ms, want 4", got)
	}
}

func TestSaving(t *testing.T) {
	r := Result{Original: Lap{JPerRequest: 0.4}, Patched: Lap{JPerRequest: 0.1}}
	if got := r.Saving(); math.Abs(got-75) > 1e-9 {
		t.Errorf("saving %v%%, want 75", got)
	}
	if (Result{}).Saving() != 0 {
		t.Error("no joules, no saving")
	}
}
