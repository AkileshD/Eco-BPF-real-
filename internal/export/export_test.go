package export

import (
	"math"
	"math/rand"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
	"github.com/AkileshD/Eco-BPF-real-/internal/endpoint"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/service"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// ---- ring buffer ----

func TestRing(t *testing.T) {
	r := NewRing[int](3)
	if r.Cap() != 3 || r.Len() != 0 || len(r.Snapshot()) != 0 {
		t.Fatalf("empty ring: cap %d len %d", r.Cap(), r.Len())
	}
	if _, ok := r.Last(); ok {
		t.Error("Last on empty ring returned ok")
	}
	want := [][]int{{1}, {1, 2}, {1, 2, 3}, {2, 3, 4}, {3, 4, 5}, {4, 5, 6}, {5, 6, 7}}
	for i, w := range want {
		r.Push(i + 1)
		got := r.Snapshot()
		if !equalInts(got, w) || r.Len() != len(w) {
			t.Errorf("after push %d: %v (len %d), want %v", i+1, got, r.Len(), w)
		}
		if last, ok := r.Last(); !ok || last != i+1 {
			t.Errorf("Last = %d %v, want %d", last, ok, i+1)
		}
	}
	// A snapshot is a copy.
	s := r.Snapshot()
	s[0] = 99
	if r.Snapshot()[0] != 5 {
		t.Error("Snapshot shares the ring's storage")
	}

	one := NewRing[string](1)
	one.Push("a")
	one.Push("b")
	if got := one.Snapshot(); len(got) != 1 || got[0] != "b" {
		t.Errorf("capacity 1: %v", got)
	}
}

func TestRingChange(t *testing.T) {
	r := NewRing[int](3)
	for v := range 5 {
		r.Push(v)
	}
	before := r.Snapshot()
	r.Change(func(v *int) { *v *= 10 })
	if got := r.Snapshot(); !equalInts(got, []int{20, 30, 40}) || !equalInts(before, []int{2, 3, 4}) {
		t.Errorf("changed %v into %v", before, got)
	}
}

func TestRingCapacityPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("NewRing(0) did not panic")
		}
	}()
	NewRing[int](0)
}

// TestRingConcurrent pushes from one goroutine while others read. Run with -race.
// Every snapshot must be consecutive values, oldest first.
func TestRingConcurrent(t *testing.T) {
	r := NewRing[int](16)
	const pushes = 5000
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; i <= pushes; i++ {
			r.Push(i)
		}
	}()
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 2000; i++ {
				s := r.Snapshot()
				for j := 1; j < len(s); j++ {
					if s[j] != s[j-1]+1 {
						t.Errorf("snapshot not consecutive: %v", s)
						return
					}
				}
				r.Last()
				r.Len()
			}
		}()
	}
	wg.Wait()
	if s := r.Snapshot(); len(s) != 16 || s[15] != pushes {
		t.Errorf("final snapshot %v", s)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ---- scripted pipeline ----

// Addresses of the scripted symbol table.
const (
	aHot, aWarm, aRound, aMain = 0x401000, 0x402000, 0x403000, 0x404000
	aHash, aHandler, aServe    = 0x601000, 0x602000, 0x603000
	aKern                      = 0xffffffff81000000
)

var scriptSym = symbol.NewStatic([]symbol.StaticSym{
	{Addr: aHot, Size: 0x100, Name: "main.hot", Module: "/bin/busyloop"},
	{Addr: aWarm, Size: 0x100, Name: "main.warm", Module: "/bin/busyloop"},
	{Addr: aRound, Size: 0x100, Name: "main.round", Module: "/bin/busyloop"},
	{Addr: aMain, Size: 0x100, Name: "main.main", Module: "/bin/busyloop"},
	{Addr: aHash, Size: 0x200, Name: "crypto/sha256.block", Module: "/bin/webapp"},
	{Addr: aHandler, Size: 0x100, Name: "main.handleLogin", Module: "/bin/webapp"},
	{Addr: aServe, Size: 0x100, Name: "net/http.HandlerFunc.ServeHTTP", Module: "/bin/webapp"},
})

func scriptComm(pid uint32) string {
	return map[uint32]string{42: "busyloop", 43: "webapp"}[pid]
}

func scriptFile(pid uint32) string {
	return map[uint32]string{42: "/bin/busyloop", 43: "/bin/webapp"}[pid]
}

// Cgroup numbers of the scripted services.
const cgBusy, cgWeb = 7, 8

func scriptServices(id uint64) service.Service {
	return map[uint64]service.Service{
		cgBusy: {Name: "busyloop.service", Kind: service.Systemd, Cgroup: "/system.slice/busyloop.service"},
		cgWeb:  {Name: "web", Kind: service.Container, Cgroup: "/docker/4f1c"},
	}[id]
}

var t0 = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

// scripted returns interval seq (1-based): 1 s long, package 10 + seq J, idle 2 W,
// busyloop hot:warm = 7:3 and a web service with some kernel time.
func scripted(seq int) Interval { return NewInterval(resultOf(scriptedInput(seq))) }

func scriptedInput(seq int) (_ int, pkgUJ uint64, idleW float64, samples []attrib.Sample) {
	samples = []attrib.Sample{
		{TGID: 42, PID: 42, CgroupID: cgBusy, User: []uint64{aHot + 0x10, aRound + 0x21, aMain + 0x31}, Weight: 700, Count: 7},
		{TGID: 42, PID: 42, CgroupID: cgBusy, User: []uint64{aWarm + 0x10, aRound + 0x41, aMain + 0x31}, Weight: 300, Count: 3},
		{TGID: 43, PID: 43, CgroupID: cgWeb, User: []uint64{aHash + 0x80, aHandler + 0x15, aServe + 0x22}, Weight: uint64(100 * seq), Count: uint64(seq)},
		{TGID: 43, PID: 44, CgroupID: cgWeb, User: []uint64{aHandler + 0x40, aServe + 0x22}, Kernel: []uint64{aKern}, Weight: 100, Count: 1},
	}
	return seq, uint64(10+seq) * 1_000_000, 2, samples
}

func intervalOf(seq int, pkgUJ uint64, idleW float64, samples []attrib.Sample) Interval {
	return NewInterval(resultOf(seq, pkgUJ, idleW, samples))
}

// resultOf is what the collector has after interval seq.
func resultOf(seq int, pkgUJ uint64, idleW float64, samples []attrib.Sample) (Meta, energy.Result) {
	end := t0.Add(time.Duration(seq) * time.Second)
	res := energy.Compute(energy.Input{
		Start: end.Add(-time.Second), End: end, PackageUJ: pkgUJ, IdleWatts: idleW, Samples: samples,
	}, scriptSym, scriptComm, energy.Options{})
	return Meta{
		Seq: uint64(seq), End: end, Dt: time.Second, Event: "cycles", Source: "script", CPUs: 2,
		IdleWatts: idleW, Health: api.Health{CPUSamples: 99, Idle: 1}, Services: scriptServices, File: scriptFile,
	}, res
}

func scriptedRun(n int) []Interval {
	ivs := make([]Interval, n)
	for i := range ivs {
		ivs[i] = scripted(i + 1)
	}
	return ivs
}

func near(a, b float64) bool { return math.Abs(a-b) <= 1e-9*math.Max(1, math.Abs(b)) }

// ---- NewInterval and Select ----

func TestNewInterval(t *testing.T) {
	iv := scripted(1) // package 11 J, idle 2 J, active 9 J over Σw = 1200
	if iv.Seq != 1 || iv.IntervalMS != 1000 || !iv.Start.Equal(t0) || !iv.Time.Equal(t0.Add(time.Second)) {
		t.Errorf("meta: %+v", iv.Interval)
	}
	if !near(iv.PackageJ, 11) || !near(iv.IdleJ, 2) || !near(iv.ActiveJ, 9) || !iv.InvariantOK || iv.Functions != 8 {
		t.Errorf("energy: %+v", iv.Interval)
	}
	if len(iv.Processes) != 2 || iv.Processes[0].Comm != "busyloop" || !near(iv.Processes[0].EnergyJ, 7.5) || !near(iv.Processes[0].Pct, 100*7.5/9) {
		t.Errorf("processes: %+v", iv.Processes)
	}
	if got := iv.byPID()[43]; got.Comm != "webapp" || service.Service(got.Service) != scriptServices(cgWeb) {
		t.Errorf("process 43: %+v", got)
	}
	if len(iv.Funcs) != 8 || iv.Funcs[0].Name != "main.hot" || iv.Funcs[0].Module != "/bin/busyloop" || !near(iv.Funcs[0].SelfJ, 5.25) {
		t.Errorf("funcs: %+v", iv.Funcs)
	}
	want := map[string]float64{
		"42 main.main;main.round;main.hot":                                       5.25,
		"42 main.main;main.round;main.warm":                                      2.25,
		"43 net/http.HandlerFunc.ServeHTTP;main.handleLogin;crypto/sha256.block": 0.75,
		"43 net/http.HandlerFunc.ServeHTTP;main.handleLogin;[kernel]":            0.75,
	}
	if len(iv.Stacks) != len(want) {
		t.Fatalf("stacks: %+v", iv.Stacks)
	}
	for _, s := range iv.Stacks {
		k := strings.Join(s.Frames, ";")
		if w, ok := want[strconv.Itoa(int(s.PID))+" "+k]; !ok || !near(s.EnergyJ, w) {
			t.Errorf("stack %d %s = %v", s.PID, k, s.EnergyJ)
		}
	}
}

func TestSelect(t *testing.T) {
	ivs := scriptedRun(20)
	for _, tc := range []struct {
		window   time.Duration
		first, n int
	}{
		{10 * time.Second, 11, 10},
		{time.Second, 20, 1},
		{1600 * time.Millisecond, 19, 2},
		{1500 * time.Millisecond, 20, 1}, // seq 19's midpoint is exactly on the cut: out
		{499 * time.Millisecond, 20, 0},  // newest midpoint is 500 ms before the end
		{time.Hour, 1, 20},
	} {
		sel := Select(ivs, Last(tc.window))
		if len(sel) != tc.n || (tc.n > 0 && int(sel[0].Seq) != tc.first) {
			t.Errorf("window %v: %d intervals from %v, want %d from %d", tc.window, len(sel), firstSeq(sel), tc.n, tc.first)
		}
	}
	if Select(nil, Last(time.Second)) != nil {
		t.Error("Select(nil) != nil")
	}

	// Jitter: intervals of 0.98–1.02 s still give ten in a 10 s window.
	var jit []Interval
	end := t0
	for i := 1; i <= 30; i++ {
		dt := time.Second + time.Duration(i%5-2)*10*time.Millisecond
		end = end.Add(dt)
		jit = append(jit, Interval{Interval: api.Interval{Seq: uint64(i), Time: end}, Start: end.Add(-dt)})
	}
	if n := len(Select(jit, Last(10*time.Second))); n != 10 {
		t.Errorf("jittered: %d intervals in 10 s, want 10", n)
	}
}

func firstSeq(s []Interval) any {
	if len(s) == 0 {
		return "-"
	}
	return s[0].Seq
}

// ---- window sums ----

func TestFunctionsWindow(t *testing.T) {
	ivs := scriptedRun(5)
	r := Functions(ivs, Last(2*time.Second), Pick{}, 0) // seq 4 and 5
	w := r.Window
	if w.Intervals != 2 || w.FirstSeq != 4 || w.LastSeq != 5 || !w.From.Equal(t0.Add(3*time.Second)) || !w.To.Equal(t0.Add(5*time.Second)) || w.Seconds != 2 {
		t.Errorf("window: %+v", w)
	}
	if !near(w.PackageJ, 29) || !near(w.IdleJ, 4) || !near(w.ActiveJ, 25) || !near(w.ShownJ, 25) || !w.InvariantOK {
		t.Errorf("window energy: %+v", w)
	}
	if r.Count != 8 || len(r.Functions) != 8 {
		t.Fatalf("count %d, rows %d", r.Count, len(r.Functions))
	}
	// seq 4: active 12 J over Σw 1500; seq 5: active 13 J over Σw 1600.
	hot := 12*700.0/1500 + 13*700.0/1600
	f := r.Functions[0]
	if f.Rank != 1 || f.Function != "main.hot" || f.Module != "/bin/busyloop" || f.Comm != "busyloop" || f.PID != 42 || f.Service.Name != "busyloop.service" ||
		!near(f.SelfJ, hot) || !near(f.TotalJ, hot) || !near(f.SelfPct, 100*hot/25) {
		t.Errorf("top row: %+v (want self %v)", f, hot)
	}
	// Weights sum over the window like joules (M1: the dashboard showed the interval's
	// sample count for every function).
	if f.SelfWeight != 1400 || f.TotalWeight != 1400 {
		t.Errorf("top row weights: self %d total %d, want 1400 1400", f.SelfWeight, f.TotalWeight)
	}
	var selfW uint64
	for _, f := range r.Functions {
		selfW += f.SelfWeight
	}
	if selfW != 1500+1600 {
		t.Errorf("Σ self weight = %d, want 3100 (Σw of seq 4 and 5)", selfW)
	}
	var self float64
	for i, f := range r.Functions {
		self += f.SelfJ
		if f.Rank != i+1 || f.SelfJ > f.TotalJ+1e-12 {
			t.Errorf("row %d: %+v", i, f)
		}
		if f.Function == "main.main" && (!near(f.TotalJ, hot+12*300.0/1500+13*300.0/1600) || f.SelfJ != 0) {
			t.Errorf("main.main: %+v", f)
		}
	}
	if !near(self+w.UnattributedJ, w.ActiveJ) {
		t.Errorf("Σ self %v + unattributed %v != active %v", self, w.UnattributedJ, w.ActiveJ)
	}

	// n cut keeps Count; filters change rows and percentages, not the split.
	r = Functions(ivs, Last(2*time.Second), Pick{Filter: api.Filter{Comm: "webapp"}}, 2)
	if r.Count != 4 || len(r.Functions) != 2 || r.Functions[0].PID != 43 || r.Window.Filter.Comm != "webapp" {
		t.Errorf("webapp: count %d rows %+v", r.Count, r.Functions)
	}
	if !near(r.Window.ActiveJ, 25) || !near(r.Window.ShownJ, 12*500.0/1500+13*600.0/1600) || !r.Window.InvariantOK {
		t.Errorf("webapp window: %+v", r.Window)
	}
	var pct float64
	for _, f := range Functions(ivs, Last(2*time.Second), Pick{Filter: api.Filter{PID: 43}}, 0).Functions {
		pct += f.SelfPct
	}
	if !near(pct, 100) {
		t.Errorf("pid 43 self%% sums to %v", pct)
	}
	if r := Functions(ivs, Last(time.Hour), Pick{Filter: api.Filter{PID: 7}}, 0); r.Count != 0 || len(r.Functions) != 0 || r.Window.ShownJ != 0 || r.Window.Intervals != 5 {
		t.Errorf("unknown pid: %+v", r)
	}
}

func TestEmptyWindow(t *testing.T) {
	for name, w := range map[string]api.Window{
		"functions": Functions(nil, Last(time.Second), Pick{}, 10).Window,
		"processes": Processes(nil, Last(time.Second), api.Filter{}, 10).Window,
		"flame":     Flame(nil, Last(time.Second), api.Filter{}).Window,
		"services":  Services(nil, Last(time.Second), api.Filter{}, 10).Window,
	} {
		if w.Intervals != 0 || !w.InvariantOK || w.ActiveJ != 0 {
			t.Errorf("%s: %+v", name, w)
		}
	}
	if r := Functions(nil, Last(time.Second), Pick{}, 10); r.Functions == nil {
		t.Error("functions is nil (would be JSON null)")
	}
	if r := Processes(nil, Last(time.Second), api.Filter{}, 10); r.Processes == nil {
		t.Error("processes is nil")
	}
	if r := Flame(nil, Last(time.Second), api.Filter{}); r.Stacks == nil {
		t.Error("stacks is nil")
	}
	if r := Services(nil, Last(time.Second), api.Filter{}, 10); r.Services == nil {
		t.Error("services is nil")
	}
}

func TestProcessesWindow(t *testing.T) {
	ivs := scriptedRun(3)
	r := Processes(ivs, Last(time.Hour), api.Filter{}, 0)
	// busyloop: 1000/Σw of each active (10, 11 + ... ): seq s has active 8+s, Σw 1100+100s.
	var busy, web float64
	for s := 1; s <= 3; s++ {
		a, sw := float64(8+s), float64(1100+100*s)
		busy += a * 1000 / sw
		web += a * float64(100+100*s) / sw
	}
	if r.Count != 2 || r.Processes[0].Comm != "busyloop" || !near(r.Processes[0].EnergyJ, busy) || !near(r.Processes[1].EnergyJ, web) {
		t.Errorf("processes %+v (want %v, %v)", r.Processes, busy, web)
	}
	if !near(r.Processes[0].Pct+r.Processes[1].Pct, 100) {
		t.Errorf("pct: %+v", r.Processes)
	}
	if r := Processes(ivs, Last(time.Hour), api.Filter{}, 1); r.Count != 2 || len(r.Processes) != 1 {
		t.Errorf("n=1: %+v", r)
	}
	if r := Processes(ivs, Last(time.Hour), api.Filter{PID: 43}, 0); len(r.Processes) != 1 || !near(r.Processes[0].Pct, 100) {
		t.Errorf("pid 43: %+v", r)
	}
}

// A service's energy is that of all its processes, whatever cgroup it has at the moment.
func TestServicesWindow(t *testing.T) {
	var ivs []Interval
	for seq := 1; seq <= 3; seq++ {
		n, pkg, idle, samples := scriptedInput(seq)
		samples = append(samples,
			attrib.Sample{TGID: 50, CgroupID: cgWeb, User: []uint64{aHot}, Weight: 400, Count: 4}, // a second process of web
			attrib.Sample{TGID: 60, CgroupID: 99, User: []uint64{aHot}, Weight: 50, Count: 1})
		meta, res := resultOf(n, pkg, idle, samples)
		meta.Services = func(id uint64) service.Service {
			if id == 99 {
				return service.Unknown
			}
			s := scriptServices(id)
			if id == cgWeb && seq == 3 {
				s.Cgroup = "/docker/new" // web was made again
			}
			return s
		}
		ivs = append(ivs, NewInterval(meta, res))
	}
	sum := map[string]float64{}
	for _, p := range Processes(ivs, Last(time.Hour), api.Filter{}, 0).Processes {
		sum[map[uint32]string{42: "busyloop.service", 43: "web", 50: "web", 60: "[unknown]"}[p.PID]] += p.EnergyJ
	}
	r := Services(ivs, Last(time.Hour), api.Filter{}, 0)
	if r.Count != 3 || len(r.Services) != 3 {
		t.Fatalf("services: %+v", r.Services)
	}
	total, last := 0.0, math.Inf(1)
	for i, s := range r.Services {
		if s.Rank != i+1 || s.EnergyJ > last || !near(s.EnergyJ, sum[s.Name]) || !near(s.Pct, 100*s.EnergyJ/r.Window.ShownJ) {
			t.Errorf("row %d: %+v, its processes have %v J", i, s, sum[s.Name])
		}
		if s.Name == "web" && (s.Kind != service.Container || s.Cgroup != "/docker/new") {
			t.Errorf("web: %+v", s)
		}
		total, last = total+s.EnergyJ, s.EnergyJ
	}
	if !near(total, r.Window.ShownJ) || !near(total+r.Window.UnattributedJ, r.Window.ActiveJ) {
		t.Errorf("Σ services %v, shown %v, active %v", total, r.Window.ShownJ, r.Window.ActiveJ)
	}
	if r = Services(ivs, Last(time.Hour), api.Filter{}, 1); r.Count != 3 || len(r.Services) != 1 {
		t.Errorf("n=1: %+v", r)
	}
	// The filter shows the same energy everywhere.
	web := api.Filter{Service: "web"}
	if r = Services(ivs, Last(time.Hour), web, 0); r.Count != 1 || !near(r.Window.ShownJ, sum["web"]) || r.Window.Filter != web {
		t.Errorf("web: %+v", r)
	}
	var stacks, functions float64
	for _, s := range Flame(ivs, Last(time.Hour), web).Stacks {
		stacks += s.EnergyJ
		if s.Service != "web" {
			t.Errorf("stack: %+v", s)
		}
	}
	for _, f := range Functions(ivs, Last(time.Hour), Pick{Filter: web}, 0).Functions {
		functions += f.SelfJ
	}
	if !near(stacks, sum["web"]) || !near(functions, sum["web"]) {
		t.Errorf("web has %v J, its stacks %v J, its functions %v J", sum["web"], stacks, functions)
	}
}

func TestFlameWindow(t *testing.T) {
	ivs := scriptedRun(4)
	r := Flame(ivs, Last(time.Hour), api.Filter{})
	if r.Count != 4 || len(r.Stacks) != 4 {
		t.Fatalf("stacks: %+v", r.Stacks)
	}
	top := r.Stacks[0]
	if top.PID != 42 || top.Comm != "busyloop" || strings.Join(top.Frames, ";") != "main.main;main.round;main.hot" {
		t.Errorf("top stack: %+v", top)
	}
	hot := Functions(ivs, Last(time.Hour), Pick{}, 0).Functions[0]
	if !near(top.EnergyJ, hot.SelfJ) {
		t.Errorf("hot stack %v J, main.hot self %v J", top.EnergyJ, hot.SelfJ)
	}
	r = Flame(ivs, Last(time.Hour), api.Filter{Comm: "webapp"})
	if r.Count != 2 || r.Stacks[0].PID != 43 {
		t.Errorf("webapp flame: %+v", r.Stacks)
	}
}

// TestWindowInvariantRandom: for random intervals and random windows, every sum over
// the window (Σ self, Σ process, Σ stack, each + unattributed) equals Σ active.
func TestWindowInvariantRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(10))
	addrs := []uint64{aHot, aWarm, aRound, aMain, aHash, aHandler, aServe}
	var ivs []Interval
	for seq := 1; seq <= 120; seq++ {
		var samples []attrib.Sample
		for i := rng.Intn(40); i > 0; i-- { // sometimes no samples: all unattributed
			s := attrib.Sample{TGID: uint32(40 + rng.Intn(4)), CgroupID: uint64(6 + rng.Intn(3)), Weight: uint64(rng.Int63n(3_000_000_000 / 99)), Count: uint64(1 + rng.Intn(9))}
			for d := rng.Intn(6); d > 0; d-- {
				s.User = append(s.User, addrs[rng.Intn(len(addrs))]+uint64(rng.Intn(0x100)))
			}
			if rng.Intn(4) == 0 {
				s.Kernel = []uint64{aKern}
			}
			samples = append(samples, s)
		}
		pkg := uint64(rng.Int63n(60_000_000)) // 0–60 J; idle 5 W sometimes exceeds it
		ivs = append(ivs, intervalOf(seq, pkg, 5, samples))
	}
	for trial := 0; trial < 200; trial++ {
		end := 1 + rng.Intn(len(ivs))
		window := time.Duration(1+rng.Intn(150)) * time.Second
		part := ivs[:end]
		fr := Functions(part, Last(window), Pick{}, 0)
		w := fr.Window
		if !w.InvariantOK {
			t.Fatalf("window invariant flagged: %+v", w)
		}
		checkMargins(t, fr, Flame(part, Last(window), api.Filter{}))
		var active, self, procs, services, stacks float64
		for _, iv := range Select(part, Last(window)) {
			active += iv.ActiveJ
		}
		for _, f := range fr.Functions {
			self += f.SelfJ
		}
		for _, p := range Processes(part, Last(window), api.Filter{}, 0).Processes {
			procs += p.EnergyJ
		}
		for _, s := range Services(part, Last(window), api.Filter{}, 0).Services {
			services += s.EnergyJ
		}
		for _, s := range Flame(part, Last(window), api.Filter{}).Stacks {
			stacks += s.EnergyJ
		}
		ep := Endpoints(part, Last(window), api.Filter{}, 0, endpoint.GoHTTP{})
		endpoints := ep.OtherJ
		for _, e := range ep.Endpoints {
			endpoints += e.EnergyJ
		}
		tol := math.Max(1e-9*active, 1e-12)
		for name, sum := range map[string]float64{"self": self, "process": procs, "service": services, "stack": stacks, "endpoint + other": endpoints} {
			if d := math.Abs(sum + w.UnattributedJ - active); d > tol || math.Abs(w.ActiveJ-active) > tol {
				t.Fatalf("trial %d (%d intervals, %v): Σ %s %v + unattributed %v vs active %v (window %v)",
					trial, w.Intervals, window, name, sum, w.UnattributedJ, active, w.ActiveJ)
			}
		}
	}
}

// checkMargins works the ± of the first functions out from the stacks they are in.
func checkMargins(t *testing.T, functions api.FunctionsResponse, flame api.FlameResponse) {
	t.Helper()
	w, samples := functions.Window, uint64(0)
	for i, f := range functions.Functions {
		samples += f.SelfSamples
		if i >= 5 {
			continue
		}
		var self, total chance.Basis
		for _, s := range flame.Stacks {
			if s.PID == f.PID && slices.Contains(s.Frames, f.Function) {
				total.Add(s.Basis)
				if s.Frames[len(s.Frames)-1] == f.Function {
					self.Add(s.Basis)
				}
			}
		}
		if f.SelfSamples != self.Samples || f.TotalSamples != total.Samples || !near(f.SelfMarginJ, w.Margin(f.SelfJ, self)) || !near(f.TotalMarginJ, w.Margin(f.TotalJ, total)) {
			t.Fatalf("%+v, but its stacks have %+v as leaf and %+v in all", f, self, total)
		}
	}
	if samples != w.Samples {
		t.Fatalf("the functions have %d samples, the window %d", samples, w.Samples)
	}
}

func TestInvariantCheck(t *testing.T) {
	if _, ok := invariant([]float64{1, 2}, 0.5, 3.5); !ok {
		t.Error("exact sum flagged")
	}
	if d, ok := invariant([]float64{1, 2}, 0, 3.5); ok || !near(d, -0.5) {
		t.Errorf("0.5 J off: diff %v ok %v", d, ok)
	}
	if _, ok := invariant(nil, math.NaN(), 0); ok {
		t.Error("NaN passed")
	}
	// The order of selfs does not matter (sorted inside).
	s := []float64{3, 1, 2}
	invariant(s, 0, 6)
	if !sort.Float64sAreSorted(s) {
		t.Error("selfs not sorted")
	}
}

func TestAddSat(t *testing.T) {
	if addSat(2, 3) != 5 || addSat(math.MaxUint64-1, 5) != math.MaxUint64 || addSat(math.MaxUint64, 0) != math.MaxUint64 {
		t.Error("addSat")
	}
}
