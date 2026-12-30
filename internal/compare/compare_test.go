package compare

import (
	"math"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
)

const app = "github.com/AkileshD/Eco-BPF-real-/demo/app/"

// runOf is a run of some seconds with these stacks.
func runOf(seconds float64, stacks ...api.Stack) Run {
	r := Run{Version: RunVersion, Agent: api.HealthResponse{Source: "package-0", Event: "cycles", IdleWatts: 3.71}}
	r.Flame.Window.From = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	r.Flame.Window.To = r.Flame.Window.From.Add(time.Duration(seconds * float64(time.Second)))
	r.Flame.Stacks = stacks
	return r
}

func stack(comm string, j float64, frames ...string) api.Stack {
	return api.Stack{Comm: comm, EnergyJ: j, Frames: frames}
}

// The search page before and after switching from Naive to Optimized, with the load
// generator on the same machine. 10 s at 50 requests/s, then 20 s at 400 requests/s.
var (
	naive = runOf(10,
		stack("oncampus", 80, "runtime.goexit", "net/http.(*conn).serve", app+"web.(*Server).search", app+"search.rankNaive", "strings.ToLower"),
		stack("oncampus", 10, "runtime.goexit", "net/http.(*conn).serve", app+"web.(*Server).search", app+"search.rankNaive", "runtime.mallocgc"),
		stack("oncampus", 5, "runtime.goexit", "net/http.(*conn).serve", app+"web.(*Server).render", "html/template.(*Template).Execute"),
		stack("oncampus", 5, "runtime.goexit", "runtime.gcBgMarkWorker"),
		stack("loadgen", 10, "runtime.goexit", "main.worker"))
	optimized = runOf(20,
		stack("oncampus", 40, "runtime.goexit", "net/http.(*conn).serve", app+"web.(*Server).search", app+"search.rankOptimized", "runtime.mapaccess1"),
		stack("oncampus", 88, "runtime.goexit", "net/http.(*conn).serve", app+"web.(*Server).render", "html/template.(*Template).Execute"),
		stack("oncampus", 32, "runtime.goexit", "runtime.gcBgMarkWorker"),
		stack("loadgen", 60, "runtime.goexit", "main.worker"))
	perRequest = Options{Comm: "oncampus", RateBefore: 50, RateAfter: 400}
)

func near(a, b float64) bool { return math.Abs(a-b) <= 1e-9*max(1, math.Abs(a), math.Abs(b)) }

// By hand: Naive used (80+10) J over 10 s x 50 requests = 0.18 J each, and Optimized
// 40 J over 20 s x 400 = 0.005 J.
func TestComparePerRequest(t *testing.T) {
	d := Compare(naive, optimized, perRequest)
	if !d.PerRequest || !near(d.Before, 0.2) || !near(d.After, 0.02) {
		t.Fatalf("total %+v, per request %v", d.Energy, d.PerRequest)
	}
	want := []Row{
		{"oncampus", app + "search.rankNaive", app + "web.(*Server).search", "", Energy{Before: 0.18, After: 0}},
		{"oncampus", "runtime.gcBgMarkWorker", "", "Go's garbage collector", Energy{Before: 0.01, After: 0.004}},
		{"oncampus", app + "search.rankOptimized", app + "web.(*Server).search", "", Energy{Before: 0, After: 0.005}},
		{"oncampus", app + "web.(*Server).render", "", "", Energy{Before: 0.01, After: 0.011}},
	}
	if len(d.Rows) != len(want) {
		t.Fatalf("%d rows: %+v", len(d.Rows), d.Rows)
	}
	for i, w := range want {
		if r := d.Rows[i]; r.Function != w.Function || r.Caller != w.Caller || r.Program != w.Program || r.Kind != w.Kind || !near(r.Before, w.Before) || !near(r.After, w.After) {
			t.Errorf("row %d: %+v, want %+v", i, r, w)
		}
	}
}

// Without request rates it is watts, over every program.
func TestComparePerSecond(t *testing.T) {
	d := Compare(naive, optimized, Options{})
	if d.PerRequest || d.Name != "all programs" || !near(d.Before, 11) || !near(d.After, 11) {
		t.Fatalf("%+v", d.Energy)
	}
	if n := d.Tree.Callees; len(n) != 2 || n[0].Name != "oncampus" || n[1].Name != "loadgen" || !near(n[1].After, 3) {
		t.Errorf("tree: %+v %+v", n[0], n[1])
	}
}

// The rows' changes add up to the change of the total, and so does every level of the
// tree, whatever the stacks are.
func TestCompareAddsUp(t *testing.T) {
	rng := rand.New(rand.NewPCG(20, 26))
	names := []string{"runtime.goexit", "runtime.mallocgc", app + "web.a", app + "web.b", app + "search.c", "main.d", "[kernel]",
		"[unknown] libc.so.6+0x10", "[unknown] libc.so.6+0x20", "[unknown] 0x7f", "strings.Map", "dictFind"}
	random := func() Run {
		r := runOf(1 + 30*rng.Float64())
		for range rng.IntN(300) {
			s := api.Stack{Comm: []string{"a", "b", "c"}[rng.IntN(3)], EnergyJ: rng.ExpFloat64()}
			for range rng.IntN(12) {
				s.Frames = append(s.Frames, names[rng.IntN(len(names))])
			}
			r.Flame.Stacks = append(r.Flame.Stacks, s)
		}
		return r
	}
	for range 200 {
		before, after := random(), random()
		opt := Options{Comm: []string{"", "a"}[rng.IntN(2)]}
		if rng.IntN(2) == 0 {
			opt.RateBefore, opt.RateAfter = 1+100*rng.Float64(), 1+100*rng.Float64()
		}
		d := Compare(before, after, opt)
		var rows Energy
		for _, r := range d.Rows {
			rows.add(r.Energy)
		}
		if !near(rows.Before, d.Before) || !near(rows.After, d.After) || !near(rows.Change(), d.After-d.Before) {
			t.Fatalf("rows add up to %+v, the total is %+v", rows, d.Energy)
		}
		var check func(n *Node)
		check = func(n *Node) {
			var below Energy
			for _, c := range n.Callees {
				below.add(c.Energy)
				check(c)
			}
			if below.Before > n.Before+1e-9 || below.After > n.After+1e-9 {
				t.Fatalf("%s uses %+v, but what it calls uses %+v", n.Name, n.Energy, below)
			}
		}
		check(d.Tree)
	}
}

// The same run twice changes nothing.
func TestCompareSame(t *testing.T) {
	d := Compare(naive, naive, Options{})
	for _, r := range d.Rows {
		if r.Change() != 0 {
			t.Errorf("%+v", r)
		}
	}
	if s := d.Summary(); !strings.HasSuffix(s, "about the same.") {
		t.Error(s)
	}
}

// Unnamed code has another address in every build, so a file's unnamed code is one row.
func TestCompareUnnamed(t *testing.T) {
	before := runOf(1, stack("redis", 3, "main", "[unknown] libc.so.6+0x10", "[unknown] libc.so.6+0x99"), stack("redis", 1, "[unknown] 0x7f00"))
	after := runOf(1, stack("redis", 2, "main", "[unknown] libc.so.6+0x7777"), stack("redis", 1, "[unknown] 0x8f00"))
	d := Compare(before, after, Options{})
	if len(d.Rows) != 2 || d.Rows[0].Function != "main" || d.Rows[0].Change() != -1 || d.Rows[1].Function != "[unknown]" || d.Rows[1].Change() != 0 {
		t.Errorf("rows %+v", d.Rows)
	}
	if n := d.Tree.Callees[0].Callees[0]; n.Name != "main" || len(n.Callees) != 1 || n.Callees[0].Name != "[unknown] libc.so.6" || n.Callees[0].Change() != -1 {
		t.Errorf("tree %+v", n)
	}
}

func TestSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.json")
	if err := naive.Save(path); err != nil {
		t.Fatal(err)
	}
	r, err := Load(path)
	if err != nil || r.Seconds() != 10 || len(r.Flame.Stacks) != 5 || r.Agent.IdleWatts != 3.71 {
		t.Fatalf("%v %+v", err, r)
	}
}

// counted gives every stack one sample for each 0.1 J, as the sampler does when all of them
// have the same size.
func counted(r Run) Run {
	w := &r.Flame.Window
	r.Flame.Stacks = slices.Clone(r.Flame.Stacks)
	for i := range r.Flame.Stacks {
		s := &r.Flame.Stacks[i]
		s.Basis = chance.Of(s.EnergyJ, uint64(math.Round(10*s.EnergyJ)))
		w.ActiveJ += s.EnergyJ
		w.Basis.Add(s.Basis)
	}
	return r
}

// The ± of a change comes from the samples of both runs, in the unit of the comparison.
func TestCompareMargins(t *testing.T) {
	d := Compare(counted(naive), counted(optimized), perRequest)
	// Naive: 900 of 1100 samples of 0.1 J in 500 requests, then none of 2200 in 8000 requests.
	before := 1.96 * math.Sqrt(900*(1-900.0/1100)+1) * 0.1 / 500
	after := 1.96 * 0.1 / 8000
	if r := d.Rows[0]; r.Function != app+"search.rankNaive" || !near(r.Margin, math.Hypot(before, after)) || r.ByChance() {
		t.Errorf("%+v, want a margin of %v", r, math.Hypot(before, after))
	}
	// The page got 1 mJ more expensive for each request. With 50 samples before, that says little.
	if r := d.Rows[3]; r.Function != app+"web.(*Server).render" || !r.ByChance() {
		t.Errorf("%+v can be chance", r)
	}
	if d.Tree.Margin != d.Margin || d.Margin <= 0 {
		t.Errorf("the total has the margin %v, the tree %v", d.Margin, d.Tree.Margin)
	}
	// A run from before S48 has no number of samples. Then nothing is known about chance.
	if d := Compare(naive, counted(optimized), perRequest); d.Margin != 0 || d.Rows[0].Margin != 0 || d.Rows[3].ByChance() {
		t.Errorf("one run without samples: %+v", d.Rows)
	}
}

// A function that comes and goes is less sure than its samples say. A steady one is not.
func TestCompareBursts(t *testing.T) {
	page := app + "web.(*Server).render"
	inParts := func(r Run) Run { // four parts, and the page is only there in the first one
		w := &r.Flame.Window
		w.Curve = &api.Curve{}
		for i := range 4 {
			w.Curve.Times = append(w.Curve.Times, w.From.Add(w.To.Sub(w.From)*time.Duration(i+1)/4))
		}
		for i := range r.Flame.Stacks {
			s := &r.Flame.Stacks[i]
			watts := s.EnergyJ / r.Seconds()
			s.Curve = []float64{watts, watts, watts, watts}
			if slices.Contains(s.Frames, page) {
				s.Curve = []float64{4 * watts, 0, 0, 0}
			}
		}
		return r
	}
	without := Compare(counted(naive), counted(optimized), perRequest)
	d := Compare(inParts(counted(naive)), inParts(counted(optimized)), perRequest)
	for i, r := range d.Rows {
		was := without.Rows[i]
		if r.Function != was.Function || !near(r.Before, was.Before) || !near(r.After, was.After) {
			t.Errorf("row %d is %+v, without curves %+v", i, r, was)
		}
		if r.Function != page && !near(r.Margin, was.Margin) {
			t.Errorf("%s: ± %g, but it is steady, and its samples say ± %g", r.Function, r.Margin, was.Margin)
		}
		// By hand: parts of 5, 0, 0 and 0 J differ by √(3.75² + 3·1.25²) = 4.33 J from their
		// middle. That is 5 J with n − 1, so all of the energy, and for 3 it is times 3.18.
		if want := 3.18 * math.Hypot(5.0/500, 88.0/8000); r.Function == page && !near(r.Margin, want) {
			t.Errorf("%s: ± %g, want %g", r.Function, r.Margin, want)
		}
	}
	if d.Tree.Margin != d.Margin || d.Margin <= without.Margin {
		t.Errorf("the total has ± %g, the tree ± %g, and without curves ± %g", d.Margin, d.Tree.Margin, without.Margin)
	}
}
