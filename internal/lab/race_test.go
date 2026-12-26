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

func TestRuns(t *testing.T) {
	laps := func(js ...float64) (out []Lap) {
		for i, j := range js {
			out = append(out, Lap{JPerRequest: j, Requests: float64(i)})
		}
		return out
	}
	for _, tc := range []struct {
		original, patched []Lap
		clear, known      bool
	}{
		{laps(5, 5.2, 4.9, 5.1), laps(4, 4.8, 4.2, 4.4), true, true},
		{laps(4, 4.8, 4.2, 4.4), laps(5, 5.2, 4.9, 5.1), true, true}, // the patch is worse
		{laps(5, 5.2, 4.9, 5.1), laps(4, 5, 4.2, 4.4), false, true},
		{laps(5, 5.2, 4.9), laps(1, 1, 1), false, false},
	} {
		if clear, known := (Runs{tc.original, tc.patched}).Clear(); clear != tc.clear || known != tc.known {
			t.Errorf("%v, %v: clear %v, known %v", tc.original, tc.patched, clear, known)
		}
	}
	all := laps(5, 1, 4, 2, 3)
	if m := middle(all); m.JPerRequest != 3 || m.Requests != 4 || all[0].JPerRequest != 5 {
		t.Errorf("the middle one is %+v, and the runs are now %v", m, all)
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

func TestCrash(t *testing.T) {
	got := crash("2026/12/26 http: panic serving 127.0.0.1:4: runtime error: index out of range [12]\ngoroutine 34 [running]:\nnet/http.f()\n\t/go/net/http/server.go:19 +0x1\nx/demo/app/search.rankNaive(0x1)\n\t/tmp/a/demo/app/search/rank_naive.go:31 +0x2\n")
	if want := "panic serving 127.0.0.1:4: runtime error: index out of range [12]\n/tmp/a/demo/app/search/rank_naive.go:31 +0x2"; got != want {
		t.Errorf("got %q", got)
	}
	if got := crash("listening"); got != "it did not say why" {
		t.Errorf("got %q", got)
	}
}
