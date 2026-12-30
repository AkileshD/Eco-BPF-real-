package energy

import (
	"encoding/json"
	"maps"
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

var t0 = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

func testSym() *symbol.Static {
	return symbol.NewStatic([]symbol.StaticSym{
		{Addr: 0x1000, Size: 0x100, Name: "main.hot", Module: "/bin/busyloop"},
		{Addr: 0x2000, Size: 0x100, Name: "main.warm", Module: "/bin/busyloop"},
		{Addr: 0x3000, Size: 0x100, Name: "main.round", Module: "/bin/busyloop"},
		{Addr: 0x5000, Size: 0x100, Name: "other.fn", Module: "/usr/lib/libother.so"},
	})
}

func comms(pid uint32) string {
	return map[uint32]string{42: "busyloop", 7: "other"}[pid]
}

// 10 J package over 1 s, 2 W idle → 8 J active. pid 42: hot 60, warm 20 (+ kernel 10),
// pid 7: 10. Weights total 100, so 0.08 J per unit.
func testInput() Input {
	return Input{
		Start: t0, End: t0.Add(time.Second), PackageUJ: 10_000_000, IdleWatts: 2,
		Samples: []attrib.Sample{
			{TGID: 42, User: []uint64{0x1010, 0x3021}, Weight: 60, Count: 6},
			{TGID: 42, User: []uint64{0x2010, 0x3041}, Weight: 20, Count: 2},
			{TGID: 42, User: []uint64{0x2010, 0x3041}, Kernel: []uint64{0xffffffff81000000}, Weight: 10, Count: 1},
			{TGID: 7, User: []uint64{0x5000}, Weight: 10, Count: 1},
		},
	}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestComputeAllProcesses(t *testing.T) {
	res := Compute(testInput(), testSym(), comms, Options{})
	if !near(res.PackageJ, 10) || !near(res.IdleJ, 2) || !near(res.ActiveJ, 8) || res.UnattributedJ != 0 {
		t.Fatalf("energy header = %+v", res)
	}
	if !res.InvariantOK || !near(res.ShownJ, 8) || res.Functions != 5 || len(res.Rows) != 5 {
		t.Fatalf("result = %+v", res)
	}
	// Ten equal samples of 0.8 J. n of them are ± 1.96·√(n·(1 − n/10) + 1) samples.
	pm := func(n float64) float64 { return 0.8 * 1.96 * math.Sqrt(n*(1-n/10)+1) }
	want := []Row{
		{1, 4.8, 4.8, 60, 60, "main.hot", "/bin/busyloop", 42, "busyloop", 0, 60, 60, 6, 6, pm(6), pm(6)},
		{2, 1.6, 2.4, 20, 30, "main.warm", "/bin/busyloop", 42, "busyloop", 0, 20, 30, 2, 3, pm(2), pm(3)},
		{3, 0.8, 0.8, 10, 10, "other.fn", "/usr/lib/libother.so", 7, "other", 0, 10, 10, 1, 1, pm(1), pm(1)}, // tie: lower pid first
		{4, 0.8, 0.8, 10, 10, "[kernel]", "[kernel]", 42, "busyloop", 0, 10, 10, 1, 1, pm(1), pm(1)},
		{5, 0, 7.2, 0, 90, "main.round", "/bin/busyloop", 42, "busyloop", 0, 0, 90, 0, 9, pm(0), pm(9)},
	}
	for i, w := range want {
		g := res.Rows[i]
		if g.Rank != w.Rank || g.Function != w.Function || g.Module != w.Module || g.PID != w.PID || g.Comm != w.Comm ||
			!near(g.SelfJ, w.SelfJ) || !near(g.TotalJ, w.TotalJ) || !near(g.SelfPct, w.SelfPct) || !near(g.TotalPct, w.TotalPct) ||
			g.SelfWeight != w.SelfWeight || g.TotalWeight != w.TotalWeight || g.SelfSamples != w.SelfSamples || g.TotalSamples != w.TotalSamples ||
			!near(g.SelfMarginJ, w.SelfMarginJ) || !near(g.TotalMarginJ, w.TotalMarginJ) {
			t.Errorf("row %d = %+v, want %+v", i, g, w)
		}
	}
	if len(res.Processes) != 2 || res.Processes[0].PID != 42 || !near(res.Processes[0].EnergyJ, 7.2) || res.Processes[1].Comm != "other" {
		t.Errorf("processes = %+v", res.Processes)
	}
}

// The kernel's functions have their own rows, also if the program has one with the same name.
func TestComputeKernelDetail(t *testing.T) {
	const kernel = 0xffffffff81000000
	sym := symbol.NewStatic([]symbol.StaticSym{
		{Addr: 0x1000, Size: 0x100, Name: "write", Module: "/lib/libc.so.6"},
		{Addr: 0x2000, Size: 0x100, Name: "memcpy", Module: "/lib/libc.so.6"},
		{Addr: kernel, Size: 0x100, Name: "ksys_write", Module: "[kernel]"},
		{Addr: kernel + 0x100, Size: 0x100, Name: "memcpy", Module: "[kernel]"},
		{Addr: kernel + 0x200, Size: 0x100, Name: "nf_hook", Module: "[nf_tables]"},
	})
	in := testInput()
	in.Samples = []attrib.Sample{
		{TGID: 42, User: []uint64{0x1010}, Kernel: []uint64{kernel + 0x110, kernel + 0x20}, Weight: 50, Count: 5},
		{TGID: 42, User: []uint64{0x1010}, Kernel: []uint64{kernel + 0x210, kernel + 0x100}, Weight: 20, Count: 2}, // the call ended ksys_write
		{TGID: 42, User: []uint64{0x2010}, Weight: 30, Count: 3},
	}
	got := map[string][2]float64{}
	res := Compute(in, sym, comms, Options{KernelDetail: true})
	for _, r := range res.Rows {
		got[r.Function+" "+r.Module] = [2]float64{math.Round(100 * r.SelfJ), math.Round(100 * r.TotalJ)}
	}
	want := map[string][2]float64{ // in 0.01 J
		"write /lib/libc.so.6": {0, 560}, "memcpy /lib/libc.so.6": {240, 240}, "[kernel] [kernel]": {0, 560},
		"ksys_write [kernel]": {0, 560}, "memcpy [kernel]": {400, 400}, "nf_hook [nf_tables]": {160, 160},
	}
	if !maps.Equal(got, want) || !res.InvariantOK {
		t.Errorf("got %v\nwant %v (invariant %v)", got, want, res.InvariantOK)
	}
}

// Filters pick rows; they never change the split. Percentages are of the shown energy.
func TestComputeFilters(t *testing.T) {
	for _, opt := range []Options{{PID: 42}, {Comm: "busyloop"}, {PID: 42, Comm: "busyloop"}} {
		res := Compute(testInput(), testSym(), comms, opt)
		if !near(res.ShownJ, 7.2) || !near(res.ActiveJ, 8) || res.Functions != 4 || len(res.Processes) != 1 {
			t.Fatalf("%+v: result = %+v", opt, res)
		}
		if r := res.Rows[0]; r.Function != "main.hot" || !near(r.SelfJ, 4.8) || !near(r.SelfPct, 100*4.8/7.2) {
			t.Errorf("%+v: first row = %+v", opt, r)
		}
	}
	res := Compute(testInput(), testSym(), comms, Options{PID: 42, Comm: "other"})
	if res.ShownJ != 0 || len(res.Rows) != 0 || res.Functions != 0 || !res.InvariantOK {
		t.Errorf("no match: %+v", res)
	}
	// N cuts after sorting; Functions counts before the cut; ranks restart at 1.
	res = Compute(testInput(), testSym(), comms, Options{N: 2})
	if len(res.Rows) != 2 || res.Functions != 5 || res.Rows[1].Rank != 2 || res.Rows[1].Function != "main.warm" {
		t.Errorf("N=2: %+v", res.Rows)
	}
	// nil comm: names empty, and a comm filter matches nothing.
	res = Compute(testInput(), testSym(), nil, Options{})
	if res.Rows[0].Comm != "" || len(res.Rows) != 5 {
		t.Errorf("nil comm rows = %+v", res.Rows)
	}
	if res = Compute(testInput(), testSym(), nil, Options{Comm: "busyloop"}); len(res.Rows) != 0 {
		t.Errorf("nil comm with filter: %+v", res.Rows)
	}
}

func TestComputeEdgeCases(t *testing.T) {
	// Idle above package: active clamped to 0, nothing to split, invariant still holds.
	in := testInput()
	in.IdleWatts = 20
	res := Compute(in, testSym(), comms, Options{})
	if !res.IdleExceedsPackage || res.ActiveJ != 0 || !res.InvariantOK || res.Rows[0].SelfJ != 0 {
		t.Errorf("idle > package: %+v", res)
	}
	// No samples: all active energy unattributed; empty slices (not null) in JSON.
	in = testInput()
	in.Samples = nil
	res = Compute(in, testSym(), comms, Options{})
	if !near(res.UnattributedJ, 8) || !res.InvariantOK || res.Rows == nil || res.Processes == nil {
		t.Errorf("no samples: %+v", res)
	}
	b, _ := json.Marshal(res)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["rows"].([]any); !ok {
		t.Errorf("rows is not a JSON array: %s", b)
	}
	if _, ok := m["Report"]; ok {
		t.Errorf("Report leaked into JSON: %s", b)
	}
	// A sample with no frames goes to [unknown] with no module; an unresolved address
	// keeps the symbolizer's label.
	in.Samples = []attrib.Sample{{TGID: 9, Weight: 1}, {TGID: 9, User: []uint64{0x9999}, Weight: 1}}
	res = Compute(in, testSym(), comms, Options{})
	got := map[string]string{}
	for _, r := range res.Rows {
		got[r.Function] = r.Module
	}
	if mod, ok := got[attrib.UnknownFrame]; !ok || mod != "" {
		t.Errorf("[unknown] row: %v", got)
	}
	if _, ok := got["[unknown] 0x9999"]; !ok {
		t.Errorf("unresolved row: %v", got)
	}
}

// noFramePointers is a program whose stacks hold other values where its callers should be.
type noFramePointers struct{ *symbol.Static }

func (s noFramePointers) Resolve(pid uint32, addr uint64) (string, string, bool) {
	fn, module, ok := s.Static.Resolve(pid, addr)
	if !ok {
		module = symbol.NoCode
	}
	return fn, module, ok
}

func TestComputeWithoutFramePointers(t *testing.T) {
	in := testInput()
	in.Samples = []attrib.Sample{
		{TGID: 42, User: []uint64{0x1010, 0x7ffc1234, 0xffffffffffffffff}, Weight: 3},
		{TGID: 42, User: []uint64{0x1010, 0x2a}, Weight: 1},
		{TGID: 42, User: []uint64{0x2a}, Weight: 1},
	}
	res := Compute(in, noFramePointers{testSym()}, comms, Options{})
	if len(res.Rows) != 2 || res.Rows[0].Function != "main.hot" || !near(res.Rows[0].SelfJ, 6.4) || res.Rows[1].Function != attrib.UnknownFrame || !res.InvariantOK {
		t.Errorf("rows %+v, want main.hot with 6.4 J and [unknown]", res.Rows)
	}
	if len(res.Report.Stacks) != 2 || len(res.Report.Stacks[0].Frames) != 1 {
		t.Errorf("stacks %+v, want one of main.hot alone", res.Report.Stacks)
	}
}

// The invariant holds on random intervals, with and without filters.
func TestComputeInvariantRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(9))
	sym := testSym()
	addrs := []uint64{0x1010, 0x2010, 0x3021, 0x5000, 0x9999}
	for i := 0; i < 300; i++ {
		in := Input{Start: t0, End: t0.Add(time.Duration(100+rng.Intn(4900)) * time.Millisecond),
			PackageUJ: uint64(rng.Int63n(100_000_000)), IdleWatts: rng.Float64() * 10}
		for j := rng.Intn(40); j > 0; j-- {
			s := attrib.Sample{TGID: uint32(1 + rng.Intn(5)), Weight: uint64(rng.Int63n(1 << 40))}
			for k := rng.Intn(5); k > 0; k-- {
				s.User = append(s.User, addrs[rng.Intn(len(addrs))])
			}
			if rng.Intn(4) == 0 {
				s.Kernel = []uint64{0xffffffff81000000}
			}
			in.Samples = append(in.Samples, s)
		}
		res := Compute(in, sym, nil, Options{PID: uint32(rng.Intn(6)), N: rng.Intn(4)})
		if !res.InvariantOK {
			t.Fatalf("case %d: invariant off by %g µJ (active %g µJ)", i, res.InvariantErrUJ, res.Report.ActiveUJ)
		}
		var procs float64
		for _, p := range res.Processes {
			procs += p.EnergyJ
		}
		if math.Abs(procs-res.ShownJ) > 1e-9*math.Max(1, res.ShownJ) || res.ShownJ > res.ActiveJ*(1+1e-9) {
			t.Fatalf("case %d: shown %g, processes %g, active %g", i, res.ShownJ, procs, res.ActiveJ)
		}
	}
}

// A program with many processes has the numbers it would have as one process.
func TestComputeByProgram(t *testing.T) {
	rng := rand.New(rand.NewSource(4))
	name := func(pid uint32) string { return []string{"cc1", "make", "sh"}[pid%3] }
	addrs := []uint64{0x1010, 0x2010, 0x3021, 0x5000, 0x9999}
	many := Input{Start: t0, End: t0.Add(time.Second), PackageUJ: 20_000_000, IdleWatts: 3}
	one := many
	has := map[string]map[uint32]bool{} // function of a program -> its processes
	for range 400 {
		pid, n := uint32(3+rng.Intn(60)), uint64(1+rng.Intn(4))
		s := attrib.Sample{TGID: pid, Weight: n * uint64(1+rng.Intn(1000)), Count: n}
		for range 1 + rng.Intn(3) {
			s.User = append(s.User, addrs[rng.Intn(len(addrs))])
		}
		many.Samples = append(many.Samples, s)
		s.TGID = pid % 3
		one.Samples = append(one.Samples, s)
	}
	for _, r := range Compute(many, testSym(), name, Options{}).Rows {
		k := r.Comm + " " + r.Function
		if has[k] == nil {
			has[k] = map[uint32]bool{}
		}
		has[k][r.PID] = true
	}
	for _, byTotal := range []bool{false, true} {
		got := Compute(many, testSym(), name, Options{ByProgram: true, ByTotal: byTotal, N: 9})
		want := Compute(one, testSym(), name, Options{ByTotal: byTotal, N: 9})
		if got.Functions != want.Functions || len(got.Rows) != 9 || got.ShownJ != got.ActiveJ || !got.InvariantOK {
			t.Fatalf("%d functions, %d rows, shown %g of %g J", got.Functions, len(got.Rows), got.ShownJ, got.ActiveJ)
		}
		for i, g := range got.Rows {
			w := want.Rows[i]
			if n := len(has[g.Comm+" "+g.Function]); g.Processes != n || n < 2 || g.PID != 0 {
				t.Errorf("%s of %s: %d processes and pid %d, want %d and 0", g.Function, g.Comm, g.Processes, g.PID, n)
			}
			if g.Function != w.Function || g.Comm != w.Comm || g.Module != w.Module || g.Rank != w.Rank || g.SelfWeight != w.SelfWeight || g.TotalWeight != w.TotalWeight ||
				g.SelfSamples != w.SelfSamples || g.TotalSamples != w.TotalSamples || !near(g.SelfJ, w.SelfJ) || !near(g.TotalJ, w.TotalJ) ||
				!near(g.SelfPct, w.SelfPct) || !near(g.TotalPct, w.TotalPct) || !near(g.SelfMarginJ, w.SelfMarginJ) || !near(g.TotalMarginJ, w.TotalMarginJ) {
				t.Errorf("row %d = %+v, want %+v", i, g, w)
			}
		}
	}
	if r := Compute(testInput(), testSym(), comms, Options{ByProgram: true, N: 1}).Rows[0]; r.PID != 42 || r.Processes != 1 {
		t.Errorf("a program with one process keeps its pid: %+v", r)
	}
}

func TestCheckInvariant(t *testing.T) {
	r := attrib.Report{ActiveUJ: 100, UnattributedUJ: 10, Functions: []attrib.FunctionEnergy{{SelfUJ: 60}, {SelfUJ: 30}}}
	if d, ok := CheckInvariant(r); !ok || d != 0 {
		t.Errorf("good report: %v %v", d, ok)
	}
	r.Functions[0].SelfUJ = 61
	if d, ok := CheckInvariant(r); ok || d != 1 {
		t.Errorf("broken report passed: %v %v", d, ok)
	}
	r.Functions[0].SelfUJ = math.NaN()
	if _, ok := CheckInvariant(r); ok {
		t.Error("NaN passed")
	}
	// Float noise at zero active energy is inside the floor tolerance.
	if _, ok := CheckInvariant(attrib.Report{Functions: []attrib.FunctionEnergy{{SelfUJ: 1e-9}}}); !ok {
		t.Error("noise at active 0 failed")
	}
}
