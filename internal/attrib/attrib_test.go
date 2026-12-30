package attrib

import (
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
)

// names is a test Symbolizer, the same for every process: the function at key K owns
// the addresses K−0x10 .. K+0x0f, so a caller frame K (looked up as K−1) still names it.
type names map[uint64]string

func (n names) Resolve(_ uint32, addr uint64) string {
	if s, ok := n[(addr+0x10)&^0x1f]; ok {
		return s
	}
	return fmt.Sprintf("0x%x", addr)
}

// Addresses used by the table tests.
const (
	aF, aG, aMain = 0x100, 0x200, 0x300
	k1, k2        = 0xffff0001, 0xffff0002
)

var sym = names{aF: "f", aG: "g", aMain: "main"}

type st struct{ self, total float64 } // expected self/total energy in µJ

func near(a, b float64) bool { return math.Abs(a-b) <= 1e-9*math.Max(1, math.Abs(b)) }

func TestCompute(t *testing.T) {
	tests := []struct {
		name         string
		samples      []Sample
		pkg          uint64
		idle         float64
		active       float64
		unattributed float64
		idleFlag     bool
		funcs        map[string]st // key "tgid/name"
		procs        map[uint32]float64
		cgroups      map[uint64]float64
	}{
		{
			name:    "single stack gets all active energy",
			samples: []Sample{{TGID: 1, CgroupID: 9, User: []uint64{aF, aMain}, Weight: 7}},
			pkg:     1000, idle: 400, active: 600,
			funcs:   map[string]st{"1/f": {600, 600}, "1/main": {0, 600}},
			procs:   map[uint32]float64{1: 600},
			cgroups: map[uint64]float64{9: 600},
		},
		{
			name: "self vs total split by cycle share",
			samples: []Sample{
				{TGID: 1, User: []uint64{aF, aG, aMain}, Weight: 3},
				{TGID: 1, User: []uint64{aG, aMain}, Weight: 1},
			},
			pkg: 400, active: 400,
			funcs: map[string]st{"1/f": {300, 300}, "1/g": {100, 400}, "1/main": {0, 400}},
			procs: map[uint32]float64{1: 400},
		},
		{
			name:    "recursion counts once per stack in total",
			samples: []Sample{{TGID: 1, User: []uint64{aF, aF, aF, aMain}, Weight: 5}},
			pkg:     100, active: 100,
			funcs: map[string]st{"1/f": {100, 100}, "1/main": {0, 100}},
		},
		{
			name: "kernel frames go to [kernel] self and user callers' total",
			samples: []Sample{
				{TGID: 1, User: []uint64{aF, aMain}, Kernel: []uint64{k1, k2}, Weight: 1},
				{TGID: 1, User: []uint64{aF, aMain}, Weight: 1},
			},
			pkg: 100, active: 100,
			funcs: map[string]st{"1/[kernel]": {50, 50}, "1/f": {50, 100}, "1/main": {0, 100}},
		},
		{
			name:    "empty user stack (kernel thread)",
			samples: []Sample{{TGID: 2, Kernel: []uint64{k1}, Weight: 4}},
			pkg:     80, active: 80,
			funcs: map[string]st{"2/[kernel]": {80, 80}},
		},
		{
			name:    "empty kernel and user stacks",
			samples: []Sample{{TGID: 3, Weight: 4}},
			pkg:     80, active: 80,
			funcs: map[string]st{"3/[unknown]": {80, 80}},
		},
		{
			name:    "idle above package clamps active to 0",
			samples: []Sample{{TGID: 1, User: []uint64{aF}, Weight: 10}},
			pkg:     100, idle: 250, active: 0, idleFlag: true,
			funcs: map[string]st{"1/f": {0, 0}},
		},
		{
			name:    "idle equal to package is not flagged",
			samples: []Sample{{TGID: 1, User: []uint64{aF}, Weight: 10}},
			pkg:     100, idle: 100, active: 0,
			funcs: map[string]st{"1/f": {0, 0}},
		},
		{
			name:    "total weight 0 goes to unattributed",
			samples: []Sample{{TGID: 1, User: []uint64{aF}, Weight: 0}},
			pkg:     500, idle: 100, active: 400, unattributed: 400,
		},
		{
			name: "no samples goes to unattributed",
			pkg:  500, active: 500, unattributed: 500,
		},
		{
			name: "zero-weight sample is skipped next to weighted ones",
			samples: []Sample{
				{TGID: 1, User: []uint64{aF}, Weight: 0},
				{TGID: 1, User: []uint64{aG}, Weight: 2},
			},
			pkg: 10, active: 10,
			funcs: map[string]st{"1/g": {10, 10}},
		},
		{
			name:    "negative idle is treated as 0",
			samples: []Sample{{TGID: 1, User: []uint64{aF}, Weight: 1}},
			pkg:     10, idle: -5, active: 10,
			funcs: map[string]st{"1/f": {10, 10}},
		},
		{
			name:    "NaN idle is treated as 0",
			samples: []Sample{{TGID: 1, User: []uint64{aF}, Weight: 1}},
			pkg:     10, idle: math.NaN(), active: 10,
			funcs: map[string]st{"1/f": {10, 10}},
		},
		{
			name: "processes, threads and cgroups roll up",
			samples: []Sample{
				{TGID: 10, PID: 10, CgroupID: 100, User: []uint64{aF, aMain}, Weight: 1},
				{TGID: 10, PID: 11, CgroupID: 100, User: []uint64{aF, aMain}, Weight: 1},
				{TGID: 20, PID: 20, CgroupID: 100, User: []uint64{aF, aMain}, Weight: 1},
				{TGID: 30, PID: 30, CgroupID: 200, User: []uint64{aG}, Weight: 1},
			},
			pkg: 400, active: 400,
			funcs: map[string]st{
				"10/f": {200, 200}, "10/main": {0, 200},
				"20/f": {100, 100}, "20/main": {0, 100},
				"30/g": {100, 100},
			},
			procs:   map[uint32]float64{10: 200, 20: 100, 30: 100},
			cgroups: map[uint64]float64{100: 300, 200: 100},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := Compute(tc.samples, tc.pkg, tc.idle, sym)
			if !near(r.ActiveUJ, tc.active) {
				t.Errorf("ActiveUJ = %v, want %v", r.ActiveUJ, tc.active)
			}
			if !near(r.UnattributedUJ, tc.unattributed) {
				t.Errorf("UnattributedUJ = %v, want %v", r.UnattributedUJ, tc.unattributed)
			}
			if r.IdleExceedsPackage != tc.idleFlag {
				t.Errorf("IdleExceedsPackage = %v, want %v", r.IdleExceedsPackage, tc.idleFlag)
			}
			got := map[string]st{}
			for _, f := range r.Functions {
				got[fmt.Sprintf("%d/%s", f.TGID, f.Name)] = st{f.SelfUJ, f.TotalUJ}
			}
			if len(got) != len(tc.funcs) {
				t.Errorf("functions = %v, want %v", got, tc.funcs)
			}
			for k, w := range tc.funcs {
				g, ok := got[k]
				if !ok || !near(g.self, w.self) || !near(g.total, w.total) {
					t.Errorf("function %s = %+v (present %v), want %+v", k, g, ok, w)
				}
			}
			if tc.procs != nil {
				if len(r.Processes) != len(tc.procs) {
					t.Errorf("processes = %+v, want %v", r.Processes, tc.procs)
				}
				for _, p := range r.Processes {
					if !near(p.EnergyUJ, tc.procs[p.TGID]) {
						t.Errorf("process %d = %v, want %v", p.TGID, p.EnergyUJ, tc.procs[p.TGID])
					}
				}
			}
			if tc.cgroups != nil {
				if len(r.Cgroups) != len(tc.cgroups) {
					t.Errorf("cgroups = %+v, want %v", r.Cgroups, tc.cgroups)
				}
				for _, c := range r.Cgroups {
					if !near(c.EnergyUJ, tc.cgroups[c.CgroupID]) {
						t.Errorf("cgroup %d = %v, want %v", c.CgroupID, c.EnergyUJ, tc.cgroups[c.CgroupID])
					}
				}
			}
			checkInvariant(t, r)
		})
	}
}

// checkInvariant asserts Σ self + unattributed == active (≤1 µJ and ≤1e-9 relative),
// that process and cgroup roll-ups also sum to the attributed energy, and that
// self ≤ total ≤ active for every function.
func checkInvariant(t *testing.T, r Report) {
	t.Helper()
	var self, procs, cgs, stacks float64
	selfOf := map[string]float64{}
	for _, f := range r.Functions {
		selfOf[fmt.Sprintf("%d/%s", f.TGID, f.Name)] = f.SelfUJ
		self += f.SelfUJ
		if f.SelfUJ > f.TotalUJ*(1+1e-12) || f.TotalUJ > r.ActiveUJ*(1+1e-12) {
			t.Errorf("function %d/%s: self %v total %v active %v", f.TGID, f.Name, f.SelfUJ, f.TotalUJ, r.ActiveUJ)
		}
	}
	for _, p := range r.Processes {
		procs += p.EnergyUJ
	}
	for _, c := range r.Cgroups {
		cgs += c.EnergyUJ
	}
	// Folded stacks: the energy of all stacks ending in a leaf is that leaf's self.
	leafSum := map[string]float64{}
	for _, st := range r.Stacks {
		stacks += st.EnergyUJ
		if len(st.Frames) == 0 {
			t.Fatalf("empty stack %+v", st)
		}
		leafSum[fmt.Sprintf("%d/%s", st.TGID, st.Frames[len(st.Frames)-1])] += st.EnergyUJ
	}
	for k, e := range leafSum {
		if !near(e, selfOf[k]) {
			t.Errorf("stacks ending in %s sum to %v, self is %v", k, e, selfOf[k])
		}
	}
	tol := math.Min(1, 1e-9*r.ActiveUJ)
	for name, sum := range map[string]float64{"self": self, "process": procs, "cgroup": cgs, "stacks": stacks} {
		if d := math.Abs(sum + r.UnattributedUJ - r.ActiveUJ); d > tol {
			t.Errorf("invariant (%s): Σ %v + unattributed %v != active %v (diff %g µJ)",
				name, sum, r.UnattributedUJ, r.ActiveUJ, d)
		}
	}
}

// TestInvariantRandom checks the sum invariant over many random intervals with
// realistic magnitudes: tens of watts, cycle weights around 3e9/99 per sample.
func TestInvariantRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 500; i++ {
		n := rng.Intn(300)
		samples := make([]Sample, n)
		for j := range samples {
			s := Sample{
				TGID:     uint32(rng.Intn(5)),
				PID:      uint32(rng.Intn(20)),
				CgroupID: uint64(rng.Intn(3)),
				Weight:   uint64(rng.Int63n(1e8)),
				Count:    uint64(1 + rng.Intn(4)),
			}
			s.User = randStack(rng, rng.Intn(12), 0x1000)
			if rng.Intn(3) == 0 {
				s.Kernel = randStack(rng, 1+rng.Intn(6), 0xffff0000)
			}
			if rng.Intn(50) == 0 {
				s.Weight = 0
			}
			samples[j] = s
		}
		pkg := uint64(rng.Int63n(200e6)) // up to 200 J
		idle := rng.Float64() * 30e6     // up to 30 J
		r := Compute(samples, pkg, idle, nil)
		checkInvariant(t, r)
		checkBasis(t, r, samples)
		if t.Failed() {
			t.Fatalf("seed iteration %d failed", i)
		}
	}
}

// checkBasis checks that every sample counts once at every level, and that all the energy
// together has no ± but the one sample that Margin always adds.
func checkBasis(t *testing.T, r Report, samples []Sample) {
	t.Helper()
	var all uint64
	for _, s := range samples {
		if s.Weight > 0 {
			all += s.Count
		}
	}
	var self, stacks, processes, cgroups chance.Basis
	for _, f := range r.Functions {
		self.Add(f.SelfBasis)
		if f.TotalBasis.Samples < f.SelfBasis.Samples || f.TotalBasis.Samples > all {
			t.Errorf("%s: %+v itself, %+v in all", f.Name, f.SelfBasis, f.TotalBasis)
		}
	}
	for _, s := range r.Stacks {
		stacks.Add(s.Basis)
	}
	for _, p := range r.Processes {
		processes.Add(p.Basis)
	}
	for _, c := range r.Cgroups {
		cgroups.Add(c.Basis)
	}
	for _, b := range []chance.Basis{r.Basis, self, stacks, processes, cgroups} {
		if b.Samples != all || math.Abs(b.Variance-r.Basis.Variance) > 1e-9*r.Basis.Variance {
			t.Errorf("%+v, want %d samples and the variance %v", b, all, r.Basis.Variance)
		}
	}
	if r.Basis.Samples > 0 {
		if got, want := r.Margin(r.ActiveUJ, r.Basis), 1.96*math.Sqrt(r.Basis.Variance/float64(all)); math.Abs(got-want) > 1e-6*want {
			t.Errorf("everything together is ± %v, want %v", got, want)
		}
	}
}

func randStack(rng *rand.Rand, depth int, base uint64) []uint64 {
	out := make([]uint64, depth)
	for i := range out {
		out[i] = base + uint64(rng.Intn(16)) // few addresses → recursion and sharing
	}
	return out
}

func TestAttribute(t *testing.T) {
	t0 := time.Unix(1000, 0)
	samples := []Sample{{TGID: 1, CgroupID: 5, User: []uint64{aF, aMain}, Weight: 1}}
	tests := []struct {
		name     string
		dur      time.Duration
		pkg      uint64
		idleW    float64
		idleUJ   float64
		activeUJ float64
	}{
		{"1 s at 10 W idle", time.Second, 15e6, 10, 10e6, 5e6},
		{"500 ms at 10 W idle", 500 * time.Millisecond, 15e6, 10, 5e6, 10e6},
		{"idle above package", time.Second, 5e6, 10, 10e6, 0},
		{"negative duration means no idle", -time.Second, 15e6, 10, 0, 15e6},
		{"negative idle watts means no idle", time.Second, 15e6, -3, 0, 15e6},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			iv := Interval{Start: t0, End: t0.Add(tc.dur), EnergyUJ: tc.pkg, Samples: samples}
			for _, m := range []AttributionModel{CycleShare{}} {
				r := m.Attribute(iv, tc.idleW, sym)
				if !r.Start.Equal(iv.Start) || !r.End.Equal(iv.End) {
					t.Errorf("times = %v..%v, want %v..%v", r.Start, r.End, iv.Start, iv.End)
				}
				if !near(r.IdleUJ, tc.idleUJ) || !near(r.ActiveUJ, tc.activeUJ) || r.PackageUJ != float64(tc.pkg) {
					t.Errorf("pkg/idle/active = %v/%v/%v, want %v/%v/%v",
						r.PackageUJ, r.IdleUJ, r.ActiveUJ, tc.pkg, tc.idleUJ, tc.activeUJ)
				}
				checkInvariant(t, r)
			}
		})
	}
}

func TestRawSymbolizer(t *testing.T) {
	// nil Symbolizer means Raw; the same address in two processes stays two functions.
	r := Compute([]Sample{
		{TGID: 1, User: []uint64{0x401000}, Weight: 1},
		{TGID: 2, User: []uint64{0x401000}, Weight: 1},
	}, 100, 0, nil)
	if len(r.Functions) != 2 {
		t.Fatalf("functions = %+v, want 2", r.Functions)
	}
	for _, f := range r.Functions {
		if f.Name != "0x401000" || !near(f.SelfUJ, 50) {
			t.Errorf("function = %+v, want 0x401000 with 50 µJ", f)
		}
	}
	if r.Functions[0].TGID != 1 {
		t.Errorf("ties should sort by TGID, got %+v", r.Functions)
	}
}

func TestOrderingAndWeights(t *testing.T) {
	r := Compute([]Sample{
		{TGID: 1, CgroupID: 2, User: []uint64{aG, aMain}, Weight: 1},
		{TGID: 2, CgroupID: 1, User: []uint64{aF, aMain}, Weight: 3},
		{TGID: 2, CgroupID: 1, User: []uint64{aF, aMain}, Weight: 1}, // same key twice merges
		{TGID: 3, CgroupID: 3, User: []uint64{aF}, Weight: 1},
	}, 600, 0, sym)
	want := []string{"2/f", "1/g", "3/f", "2/main", "1/main"}
	if len(r.Functions) != len(want) {
		t.Fatalf("functions = %+v", r.Functions)
	}
	for i, f := range r.Functions {
		if got := fmt.Sprintf("%d/%s", f.TGID, f.Name); got != want[i] {
			t.Errorf("Functions[%d] = %s, want %s", i, got, want[i])
		}
	}
	if f := r.Functions[0]; f.SelfWeight != 4 || f.TotalWeight != 4 {
		t.Errorf("2/f weights = %d/%d, want 4/4", f.SelfWeight, f.TotalWeight)
	}
	if r.TotalWeight != 6 {
		t.Errorf("TotalWeight = %d, want 6", r.TotalWeight)
	}
	if p := r.Processes; p[0].TGID != 2 || p[0].Weight != 4 || p[1].TGID != 1 || p[2].TGID != 3 {
		t.Errorf("processes order = %+v", p)
	}
	if c := r.Cgroups; c[0].CgroupID != 1 || c[0].Weight != 4 || c[1].CgroupID != 2 || c[2].CgroupID != 3 {
		t.Errorf("cgroups order = %+v", c)
	}
}

func TestHugeWeightsDoNotOverflow(t *testing.T) {
	r := Compute([]Sample{
		{TGID: 1, User: []uint64{aF}, Weight: math.MaxUint64},
		{TGID: 1, User: []uint64{aG}, Weight: math.MaxUint64},
	}, 100, 0, sym)
	if r.TotalWeight != math.MaxUint64 {
		t.Errorf("TotalWeight = %d, want saturated", r.TotalWeight)
	}
	for _, f := range r.Functions {
		if !near(f.SelfUJ, 50) {
			t.Errorf("%s = %v µJ, want 50", f.Name, f.SelfUJ)
		}
	}
	checkInvariant(t, r)
}

func TestLookupAddr(t *testing.T) {
	for _, tc := range []struct {
		addr uint64
		i    int
		want uint64
	}{
		{0x401000, 0, 0x401000}, // leaf: exact
		{0x401000, 1, 0x400fff}, // caller: return address − 1
		{0x401000, 9, 0x400fff},
		{0, 3, 0}, // never wraps below zero
	} {
		if got := LookupAddr(tc.addr, tc.i); got != tc.want {
			t.Errorf("LookupAddr(0x%x, %d) = 0x%x, want 0x%x", tc.addr, tc.i, got, tc.want)
		}
	}
}

// exact is a Symbolizer that names only the exact addresses it holds.
type exact map[uint64]string

func (e exact) Resolve(_ uint32, addr uint64) string {
	if s, ok := e[addr]; ok {
		return s
	}
	return fmt.Sprintf("0x%x", addr)
}

// A caller whose call is its last instruction: the return address (0x500) is the first
// byte of the next function. The frame walk must look up 0x4ff and name the caller.
func TestCallerFramesUseReturnAddressMinusOne(t *testing.T) {
	sym := exact{0x500: "next", 0x4ff: "caller", 0x300: "leaf"}
	r := Compute([]Sample{{TGID: 1, User: []uint64{0x300, 0x500}, Weight: 1}}, 100, 0, sym)
	got := map[string]FunctionEnergy{}
	for _, f := range r.Functions {
		got[f.Name] = f
	}
	if f, ok := got["leaf"]; !ok || !near(f.SelfUJ, 100) {
		t.Errorf("leaf (exact address) = %+v, want self 100", f)
	}
	if f, ok := got["caller"]; !ok || !near(f.TotalUJ, 100) || f.SelfUJ != 0 {
		t.Errorf("caller = %+v, want total 100, self 0", f)
	}
	if _, ok := got["next"]; ok {
		t.Errorf("return address was looked up as is: %+v", r.Functions)
	}
	// A leaf exactly at a function start stays that function.
	r = Compute([]Sample{{TGID: 1, User: []uint64{0x500}, Weight: 1}}, 100, 0, sym)
	if r.Functions[0].Name != "next" {
		t.Errorf("leaf = %q, want next", r.Functions[0].Name)
	}
}

func TestStacks(t *testing.T) {
	r := Compute([]Sample{
		{TGID: 1, User: []uint64{aF, aG, aMain}, Weight: 3},
		{TGID: 1, PID: 2, User: []uint64{aF, aG, aMain}, Weight: 1}, // same path, other thread: merged
		{TGID: 1, User: []uint64{aG, aMain}, Kernel: []uint64{k1, k2}, Weight: 2},
		{TGID: 1, User: []uint64{aF, aF, aMain}, Weight: 2}, // recursion keeps both frames
		{TGID: 2, User: []uint64{aF, aG, aMain}, Weight: 1}, // same path, other process
		{TGID: 3, Kernel: []uint64{k1}, Weight: 1},
		{TGID: 4, Weight: 1},
	}, 1100, 0, sym) // Σw = 11: 100 µJ per unit of weight
	want := []struct {
		tgid   uint32
		frames string
		e      float64
	}{
		{1, "main;g;f", 400},
		{1, "main;f;f", 200}, // ties: by path
		{1, "main;g;[kernel]", 200},
		{2, "main;g;f", 100},
		{3, "[kernel]", 100},
		{4, "[unknown]", 100},
	}
	if len(r.Stacks) != len(want) {
		t.Fatalf("stacks = %+v", r.Stacks)
	}
	for i, w := range want {
		g := r.Stacks[i]
		if g.TGID != w.tgid || strings.Join(g.Frames, ";") != w.frames || !near(g.EnergyUJ, w.e) {
			t.Errorf("stack %d = %d %v %v, want %d %s %v", i, g.TGID, g.Frames, g.EnergyUJ, w.tgid, w.frames, w.e)
		}
	}
	if r.Stacks[0].Weight != 4 {
		t.Errorf("merged weight = %d, want 4", r.Stacks[0].Weight)
	}
	checkInvariant(t, r)

	// Ties sort by TGID, then path.
	r = Compute([]Sample{
		{TGID: 2, User: []uint64{aG}, Weight: 1},
		{TGID: 1, User: []uint64{aG}, Weight: 1},
		{TGID: 1, User: []uint64{aF}, Weight: 1},
	}, 300, 0, sym)
	var got []string
	for _, st := range r.Stacks {
		got = append(got, fmt.Sprintf("%d:%s", st.TGID, strings.Join(st.Frames, ";")))
	}
	if strings.Join(got, " ") != "1:f 1:g 2:g" {
		t.Errorf("tie order = %v", got)
	}
}

// The tag of a sample says which request it served. That splits a process, and nothing else.
func TestRequests(t *testing.T) {
	samples := []Sample{
		{TGID: 7, Tag: 5, User: []uint64{1}, Weight: 30, Count: 3},
		{TGID: 7, Tag: 5, User: []uint64{2}, Weight: 10, Count: 1},
		{TGID: 7, Tag: 6, User: []uint64{1}, Weight: 20, Count: 2},
		{TGID: 7, User: []uint64{3}, Weight: 40, Count: 4},
		{TGID: 8, Tag: 5, User: []uint64{1}, Weight: 100, Count: 10}, // another server
		{TGID: 7, Tag: 9, User: []uint64{1}},
	}
	r := Compute(samples, 200, 0, nil)
	want := []RequestEnergy{{TGID: 8, Tag: 5, EnergyUJ: 100}, {TGID: 7, Tag: 5, EnergyUJ: 40}, {TGID: 7, Tag: 6, EnergyUJ: 20}}
	if len(r.Requests) != len(want) {
		t.Fatalf("got %+v", r.Requests)
	}
	for i, w := range want {
		if g := r.Requests[i]; g.TGID != w.TGID || g.Tag != w.Tag || math.Abs(g.EnergyUJ-w.EnergyUJ) > 1e-9 || g.Basis.Samples != uint64(w.EnergyUJ/10) {
			t.Errorf("%d: got %+v, want %+v", i, g, w)
		}
	}
	for i := range samples {
		samples[i].Tag = 0
	}
	plain := Compute(samples, 200, 0, nil)
	if len(plain.Requests) != 0 {
		t.Errorf("requests without a tag: %+v", plain.Requests)
	}
	if r.Requests, plain.Requests = nil, nil; !reflect.DeepEqual(r, plain) {
		t.Errorf("tags change more than Requests:\n%+v\n%+v", r, plain)
	}
}

// A step says when in its request a sample was taken. What another goroutine did meanwhile is no
// part of the request's energy.
func TestMoments(t *testing.T) {
	const early, late, beside = Step(3), StepAnswered + 1, StepAnswered + StepBeside + 1
	samples := []Sample{
		{TGID: 7, PID: 1, Tag: 5, Step: early, User: []uint64{1}, Weight: 30, Count: 3},
		{TGID: 7, PID: 2, Tag: 5, Step: early, User: []uint64{1}, Weight: 10, Count: 1}, // another thread, the same moment
		{TGID: 7, Tag: 5, Step: early, User: []uint64{2}, Weight: 20, Count: 2},
		{TGID: 7, Tag: 5, Step: late, User: []uint64{1}, Weight: 5, Count: 1},
		{TGID: 7, Tag: 5, Step: beside, User: []uint64{3}, Weight: 100, Count: 10},
		{TGID: 7, Tag: 6, Step: beside, User: []uint64{3}, Weight: 25, Count: 2}, // nothing of request 6 itself
		{TGID: 7, Tag: 6, Step: beside, User: []uint64{3}},
		{TGID: 7, User: []uint64{3}, Weight: 10, Count: 1},
	}
	r := Compute(samples, 200, 0, nil)
	want := []MomentEnergy{
		{Tag: 5, Step: early, Frames: []string{"0x1"}, EnergyUJ: 40, Basis: chance.Basis{Samples: 4}},
		{Tag: 5, Step: early, Frames: []string{"0x2"}, EnergyUJ: 20, Basis: chance.Basis{Samples: 2}},
		{Tag: 5, Step: late, Frames: []string{"0x1"}, EnergyUJ: 5, Basis: chance.Basis{Samples: 1}},
		{Tag: 5, Step: beside, Frames: []string{"0x3"}, EnergyUJ: 100, Basis: chance.Basis{Samples: 10}},
		{Tag: 6, Step: beside, Frames: []string{"0x3"}, EnergyUJ: 25, Basis: chance.Basis{Samples: 2}},
	}
	if len(r.Moments) != len(want) {
		t.Fatalf("got %+v", r.Moments)
	}
	for i, w := range want {
		g := r.Moments[i]
		if g.TGID != 7 || g.Tag != w.Tag || g.Step != w.Step || !slices.Equal(g.Frames, w.Frames) || math.Abs(g.EnergyUJ-w.EnergyUJ) > 1e-9 || g.Basis.Samples != w.Basis.Samples {
			t.Errorf("%d: got %+v, want %+v", i, g, w)
		}
	}
	if len(r.Requests) != 1 || r.Requests[0].Tag != 5 || math.Abs(r.Requests[0].EnergyUJ-65) > 1e-9 || r.Requests[0].Basis.Samples != 7 {
		t.Errorf("requests: %+v, want 65 µJ for request 5 alone", r.Requests)
	}
	if &r.Moments[0].Frames[0] != &r.Moments[2].Frames[0] {
		t.Error("the frames of a stack are kept more than once")
	}

	for i := range samples {
		samples[i].Tag, samples[i].Step = 0, 0
	}
	plain := Compute(samples, 200, 0, nil)
	if len(plain.Moments) != 0 {
		t.Errorf("moments without a step: %+v", plain.Moments)
	}
	r.Requests, r.Moments, plain.Requests, plain.Moments = nil, nil, nil, nil
	if !reflect.DeepEqual(r, plain) {
		t.Errorf("steps change the split:\n%+v\n%+v", r, plain)
	}
}

func TestStep(t *testing.T) {
	const us = time.Microsecond
	for number, want := range map[int][2]time.Duration{
		1: {0, 100 * us}, 2: {100 * us, 200 * us}, 3: {200 * us, 400 * us}, 4: {400 * us, 800 * us},
		8: {6400 * us, 12800 * us}, 18: {6553600 * us, 13107200 * us},
	} {
		if from, to := StepTime(number); from != want[0] || to != want[1] {
			t.Errorf("step %d: %v to %v, want %v to %v", number, from, to, want[0], want[1])
		}
		for _, flags := range []Step{0, StepAnswered, StepBeside, StepAnswered | StepBeside} {
			s := flags | Step(number)
			if s.Number() != number || s.Answered() != (flags&StepAnswered != 0) || s.Beside() != (flags&StepBeside != 0) {
				t.Errorf("%#x: number %d, answered %v, beside %v", s, s.Number(), s.Answered(), s.Beside())
			}
		}
	}
	if from, to := StepTime(40); from <= 0 || to != 2*from { // a server that was idle for a year
		t.Errorf("step 40: %v to %v", from, to)
	}
}

// A process that was moved to another cgroup belongs to the one it used most in, and every
// cgroup still gets the energy that was used in it.
func TestProcessCgroup(t *testing.T) {
	r := Compute([]Sample{
		{TGID: 1, CgroupID: 5, User: []uint64{0x10}, Weight: 1},
		{TGID: 1, CgroupID: 4, User: []uint64{0x10}, Weight: 2},
		{TGID: 1, CgroupID: 5, User: []uint64{0x20}, Weight: 2},
		{TGID: 2, CgroupID: 9, User: []uint64{0x10}, Weight: 2}, // a tie: the smaller number
		{TGID: 2, CgroupID: 8, User: []uint64{0x10}, Weight: 2},
		{TGID: 3, User: []uint64{0x10}, Weight: 1},
	}, 10, 0, nil)
	want := []ProcessEnergy{{TGID: 1, CgroupID: 5, EnergyUJ: 5, Weight: 5}, {TGID: 2, CgroupID: 8, EnergyUJ: 4, Weight: 4}, {TGID: 3, EnergyUJ: 1, Weight: 1}}
	if !slices.Equal(r.Processes, want) {
		t.Errorf("processes %+v, want %+v", r.Processes, want)
	}
	for _, c := range r.Cgroups {
		if want := map[uint64]float64{5: 3, 4: 2, 9: 2, 8: 2, 0: 1}[c.CgroupID]; c.EnergyUJ != want {
			t.Errorf("cgroup %d: %v µJ, want %v", c.CgroupID, c.EnergyUJ, want)
		}
	}
}
