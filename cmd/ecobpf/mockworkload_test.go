package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/export"
)

// heavyRing attributes the heavy workload for n 1 s intervals at 15 W and keeps them,
// the way serve does.
func heavyRing(t testing.TB, n int) []export.Interval {
	s, sym, who := mockWorkloadOf(workloadHeavy)
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	var ivs []export.Interval
	for i := 1; i <= n; i++ {
		b, err := s.Read()
		if err != nil {
			t.Fatal(err)
		}
		end := t0.Add(time.Duration(i) * time.Second)
		res := energy.Compute(energy.Input{Start: end.Add(-time.Second), End: end, PackageUJ: 15_000_000, IdleWatts: 5, Samples: b.Samples()}, sym, who.comm, energy.Options{})
		if !res.InvariantOK {
			t.Fatalf("interval %d: invariant off by %v µJ", i, res.InvariantErrUJ)
		}
		ivs = append(ivs, export.NewInterval(export.Meta{Seq: uint64(i), End: end, Dt: time.Second, Event: "cycles", Services: who.services}, res))
	}
	return ivs
}

// M1: the heavy workload has the sizes the dashboard stress test needs, is the same on
// every run, and keeps the invariant over a 10 s window.
func TestHeavyWorkload(t *testing.T) {
	ivs := heavyRing(t, 10)
	fr := export.Functions(ivs, export.Last(10*time.Second), api.Filter{}, nil, 0)
	flame := export.Flame(ivs, export.Last(10*time.Second), api.Filter{})
	procs := export.Processes(ivs, export.Last(10*time.Second), api.Filter{}, 0)
	if services := export.Services(ivs, export.Last(10*time.Second), api.Filter{}, 0); services.Count != 31 || services.Window.ShownJ != fr.Window.ShownJ {
		t.Errorf("%d services, want 30 with one process each and batch.service", services.Count)
	}
	if fr.Count < 500 || flame.Count < 3000 || procs.Count < 30 {
		t.Errorf("too small: %d functions, %d stacks, %d processes", fr.Count, flame.Count, procs.Count)
	}
	if !fr.Window.InvariantOK || fr.Window.Intervals != 10 {
		t.Errorf("window: %+v", fr.Window)
	}
	deep := 0
	for _, s := range flame.Stacks {
		deep = max(deep, len(s.Frames))
	}
	if deep < 20 {
		t.Errorf("deepest stack %d frames, want >= 20", deep)
	}
	// Deterministic: a second build gives the same answer.
	again := export.Functions(heavyRing(t, 10), export.Last(10*time.Second), api.Filter{}, nil, 0)
	a, _ := json.Marshal(fr.Functions)
	b, _ := json.Marshal(again.Functions)
	if string(a) != string(b) {
		t.Error("heavy workload is not deterministic")
	}
	fj, _ := json.Marshal(fr)
	sj, _ := json.Marshal(flame)
	t.Logf("heavy: %d processes, %d functions (%d KB JSON at n=0), %d stacks (%d KB JSON), deepest %d frames",
		procs.Count, fr.Count, len(fj)/1024, flame.Count, len(sj)/1024, deep)
}

// Prometheus' page stays small on it: 2 x 50 rows and [other] per table at most.
func TestHeavyMetrics(t *testing.T) {
	s, sym, who := mockWorkloadOf(workloadHeavy)
	m := export.NewMetrics("n", defaultMetricsTop)
	end := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	for range 5 {
		b, err := s.Read()
		if err != nil {
			t.Fatal(err)
		}
		end = end.Add(time.Minute)
		res := energy.Compute(energy.Input{Start: end.Add(-time.Minute), End: end, PackageUJ: 15_000_000, Samples: b.Samples()}, sym, who.comm, energy.Options{})
		if err := m.Export(export.Meta{End: end, Dt: time.Minute, Source: "mock", Services: who.services}, res); err != nil {
			t.Fatal(err)
		}
	}
	w := httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	page := w.Body.String()
	rows := map[string]int{}
	for _, l := range strings.Split(page, "\n") {
		if name, _, ok := strings.Cut(l, "{"); ok {
			rows[name]++
		}
	}
	t.Logf("%v, %d KB", rows, len(page)/1024)
	if rows["ecobpf_function_self_joules_total"] != 51 || rows["ecobpf_program_joules_total"] != 41 || rows["ecobpf_service_joules_total"] != 32 {
		t.Errorf("rows: %v, want 50 functions, 40 programs and 31 services, and [other] for each", rows)
	}
}

// The agent's side of a dashboard refresh on the heavy workload, with a 300-interval
// ring (serve's default keep): attribution of one interval, then the requests a Live
// and a Functions (n=0) refresh make.
func BenchmarkHeavyRefresh(b *testing.B) {
	ivs := heavyRing(b, 300)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		export.Functions(ivs, export.Last(10*time.Second), api.Filter{}, nil, 10)
		export.Functions(ivs, export.Last(time.Second), api.Filter{}, nil, 500)
		export.Functions(ivs, export.Last(10*time.Second), api.Filter{}, nil, 0)
		export.Flame(ivs, export.Last(10*time.Second), api.Filter{})
	}
}

func TestMockWorkloadFlag(t *testing.T) {
	energyEnv(t, nil, nil) // no eBPF: -mock-watts uses the fake workload
	checkCLI(t, cliCase{"made-up work, real watts", []string{"energy", "-mock-workload", "heavy"}, 2, "", "needs -mock-watts"})
	checkCLI(t, cliCase{"unknown workload", []string{"energy", "-mock-watts", "15", "-mock-workload", "huge"}, 2, "", "want small, heavy or campus"})
	checkCLI(t, cliCase{"heavy", []string{"energy", "-interval", "100ms", "-mock-watts", "15", "-idle-watts", "5", "-mock-workload", "heavy", "-count", "1", "-n", "3"},
		0, "svc", "fake workload"})
}
