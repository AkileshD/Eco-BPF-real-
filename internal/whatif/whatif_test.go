package whatif

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

const app = "github.com/AkileshD/Eco-BPF-real-/demo/app/"

// Ten seconds of a server and its load: 100 J from RAPL, 20 of them idle.
func flame() api.FlameResponse {
	end := time.Date(2026, 12, 23, 10, 0, 10, 0, time.UTC)
	return api.FlameResponse{
		Window: api.Window{From: end.Add(-10 * time.Second), To: end, PackageJ: 100, IdleJ: 20},
		Stacks: []api.Stack{
			{Comm: "oncampus", EnergyJ: 30, Frames: []string{"runtime.goexit", app + "web.(*Server).search", app + "search.rankNaive", app + "search.Tokenize"}},
			{Comm: "oncampus", EnergyJ: 10, Frames: []string{"runtime.goexit", app + "web.(*Server).search", app + "search.rankNaive"}},
			{Comm: "oncampus", EnergyJ: 8, Frames: []string{"runtime.goexit", app + "report.walk", app + "report.walk", app + "report.walk"}},
			{Comm: "oncampus", EnergyJ: 12, Frames: []string{"runtime.goexit", "runtime.gcBgMarkWorker"}},
			{Comm: "loadgen", EnergyJ: 20, Frames: []string{"runtime.goexit", "main.main", "other/search.Tokenize"}},
		},
	}
}

func TestPredict(t *testing.T) {
	for _, tc := range []struct {
		name, comm, function string
		percent              float64
		full, of             string
		saved, now, program  float64
	}{
		{"half of a function counts what it calls", "", "search.rankNaive", 50, app + "search.rankNaive", "oncampus", 20, 40, 60},
		{"the full name", "", app + "search.rankNaive", 25, app + "search.rankNaive", "oncampus", 10, 40, 60},
		{"gone", "", "web.(*Server).search", 100, app + "web.(*Server).search", "oncampus", 40, 40, 60},
		{"calling itself counts once", "", "report.walk", 100, app + "report.walk", "oncampus", 8, 8, 60},
		{"the same name in two programs", "oncampus", "search.Tokenize", 10, app + "search.Tokenize", "oncampus", 3, 30, 60},
		{"the other program", "loadgen", "search.Tokenize", 10, "other/search.Tokenize", "loadgen", 2, 20, 20},
	} {
		p, err := Predict(flame(), tc.comm, Cheaper{tc.function, tc.percent})
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		f := p.Functions[0]
		if len(p.Functions) != 1 || f.Function != tc.full || p.Comm != tc.of || f.Percent != tc.percent || p.Seconds != 10 || p.Note != Note ||
			!near(p.SavedJ, tc.saved) || !near(f.Now, tc.now) || !near(p.ProgramJ.Now, tc.program) || !near(p.PackageJ.Now, 100) {
			t.Errorf("%s: %+v", tc.name, p)
		}
		for _, c := range []Change{f.Change, p.ProgramJ, p.PackageJ} { // nothing else changes
			if !near(c.Now-c.Then, tc.saved) {
				t.Errorf("%s: %+v, want %.1f J less", tc.name, c, tc.saved)
			}
		}
		if tc.percent == 100 && f.Then != 0 {
			t.Errorf("%s: %g J left of a function that is gone", tc.name, f.Then)
		}
	}
	if !strings.Contains(Note, "prediction") {
		t.Error("the note must call it a prediction")
	}
}

func near(got, want float64) bool { return math.Abs(got-want) < 1e-9 }

// By hand: rankNaive uses 40 J, 30 of them in Tokenize, which it calls. walk is somewhere else.
func TestPredictSeveral(t *testing.T) {
	rank, token, walk := app+"search.rankNaive", app+"search.Tokenize", app+"report.walk"
	for _, tc := range []struct {
		name, comm string
		changes    []Cheaper
		then       []float64 // of each function
		saved      float64
	}{
		{"apart", "", []Cheaper{{"search.rankNaive", 50}, {"report.walk", 25}}, []float64{20, 6}, 22},
		{"one calls the other", "", []Cheaper{{"search.rankNaive", 50}, {"search.Tokenize", 80}}, []float64{8, 3}, 32},
		{"the other way round", "oncampus", []Cheaper{{"search.Tokenize", 80}, {"search.rankNaive", 50}}, []float64{3, 8}, 32},
		{"the caller is gone", "", []Cheaper{{"search.rankNaive", 100}, {"search.Tokenize", 10}}, []float64{0, 0}, 40},
		{"all three", "", []Cheaper{{"report.walk", 100}, {"search.rankNaive", 50}, {"search.Tokenize", 50}}, []float64{0, 12.5, 7.5}, 35.5},
	} {
		p, err := Predict(flame(), tc.comm, tc.changes...)
		if err != nil || p.Comm != "oncampus" || !near(p.SavedJ, tc.saved) || !near(p.ProgramJ.Then, 60-tc.saved) || !near(p.PackageJ.Then, 100-tc.saved) {
			t.Errorf("%s: %+v %v, want %g J less", tc.name, p, err, tc.saved)
			continue
		}
		for i, f := range p.Functions {
			if now := map[string]float64{rank: 40, token: 30, walk: 8}[f.Function]; f.Now != now || !near(f.Then, tc.then[i]) {
				t.Errorf("%s: %+v, want %g to %g", tc.name, f, now, tc.then[i])
			}
		}
	}
	if _, err := Predict(flame(), "", Cheaper{"search.rankNaive", 50}, Cheaper{rank, 10}); err == nil || !strings.Contains(err.Error(), "search.rankNaive is there twice") {
		t.Errorf("one function twice: %v", err)
	}
	// The first function says which program is meant.
	if _, err := Predict(flame(), "", Cheaper{"main.main", 50}, Cheaper{"search.rankNaive", 10}); err == nil || !strings.Contains(err.Error(), "no function is called") {
		t.Errorf("functions of two programs: %v", err)
	}
}

func TestPredictNeedsOneFunction(t *testing.T) {
	two := flame()
	two.Stacks = append(two.Stacks, api.Stack{Comm: "oncampus", EnergyJ: 1, Frames: []string{"vendored/search.rankNaive"}})
	for _, tc := range []struct {
		name           string
		flame          api.FlameResponse
		comm, function string
		want           string
	}{
		{"unknown", flame(), "", "web.nothing", `no function is called "web.nothing" in this time`},
		{"nearly right", flame(), "", "ranknaive", "did you mean search.rankNaive?"},
		{"two programs", flame(), "", "search.Tokenize", "search.Tokenize runs in several programs (oncampus, loadgen): choose one with -comm"},
		{"two functions", two, "", "search.rankNaive", "use the full name, one of " + app + "search.rankNaive, vendored/search.rankNaive"},
		{"another program's", flame(), "loadgen", "search.rankNaive", "no function is called"},
		{"nothing recorded", api.FlameResponse{}, "", "main.hot", "no function is called"},
	} {
		if p, err := Predict(tc.flame, tc.comm, Cheaper{tc.function, 50}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %+v, %v", tc.name, p, err)
		}
	}
}

// Whatever the stacks are: a saving is never more than the program used, it grows evenly
// with the percentage, and a caller's is at least that of the function it always calls. Two
// functions together save at least as much as the better one, and at most as much as both.
func TestPredictStaysPossible(t *testing.T) {
	rng := rand.New(rand.NewPCG(24, 26))
	names := []string{"a.A", "a.B", "a.C", "a.D"}
	for range 300 {
		var f api.FlameResponse
		for range 1 + rng.IntN(40) {
			s := api.Stack{Comm: "p", EnergyJ: rng.ExpFloat64(), Frames: []string{"a.main"}}
			for range rng.IntN(6) {
				n := names[rng.IntN(len(names))]
				if n == "a.D" { // only ever called by a.C
					s.Frames = append(s.Frames, "a.C")
				}
				s.Frames = append(s.Frames, n)
			}
			f.Stacks = append(f.Stacks, s)
			f.Window.PackageJ += s.EnergyJ
		}
		saved := func(function string, percent float64) float64 {
			p, err := Predict(f, "", Cheaper{function, percent})
			if err != nil {
				return 0 // not in these stacks
			}
			if p.SavedJ < 0 || p.SavedJ > p.ProgramJ.Now*(1+1e-12) || p.ProgramJ.Then < -1e-9 {
				t.Fatalf("%+v", p)
			}
			return p.SavedJ
		}
		for _, n := range names {
			if half, all := saved(n, 50), saved(n, 100); math.Abs(2*half-all) > 1e-9 {
				t.Fatalf("%s: 50%% saves %g, 100%% saves %g", n, half, all)
			}
		}
		if c, d := saved("a.C", 100), saved("a.D", 100); d > c+1e-9 {
			t.Fatalf("a.D saves %g, its only caller %g", d, c)
		}
		a, b := Cheaper{"a.A", 100 * rng.Float64()}, Cheaper{"a.B", 100 * rng.Float64()}
		if p, err := Predict(f, "", a, b); err == nil { // both are in these stacks
			one, other := saved(a.Function, a.Percent), saved(b.Function, b.Percent)
			if p.SavedJ < max(one, other)-1e-9 || p.SavedJ > one+other+1e-9 {
				t.Fatalf("%g and %g save %g together", one, other, p.SavedJ)
			}
			if q, _ := Predict(f, "", b, a); !near(p.SavedJ, q.SavedJ) {
				t.Fatalf("%g J, and %g J the other way round", p.SavedJ, q.SavedJ)
			}
		}
	}
}
