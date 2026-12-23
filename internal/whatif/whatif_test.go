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
		p, err := Predict(flame(), tc.comm, tc.function, tc.percent)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		near := func(got, want float64) bool { return math.Abs(got-want) < 1e-9 }
		if p.Function != tc.full || p.Comm != tc.of || p.Percent != tc.percent || p.Seconds != 10 || p.Note != Note ||
			!near(p.SavedJ, tc.saved) || !near(p.FunctionJ.Now, tc.now) || !near(p.ProgramJ.Now, tc.program) || !near(p.PackageJ.Now, 100) {
			t.Errorf("%s: %+v", tc.name, p)
		}
		for _, c := range []Change{p.FunctionJ, p.ProgramJ, p.PackageJ} { // nothing else changes
			if !near(c.Now-c.Then, tc.saved) {
				t.Errorf("%s: %+v, want %.1f J less", tc.name, c, tc.saved)
			}
		}
		if tc.percent == 100 && p.FunctionJ.Then != 0 {
			t.Errorf("%s: %g J left of a function that is gone", tc.name, p.FunctionJ.Then)
		}
	}
	if !strings.Contains(Note, "prediction") {
		t.Error("the note must call it a prediction")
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
		if p, err := Predict(tc.flame, tc.comm, tc.function, 50); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %+v, %v", tc.name, p, err)
		}
	}
}

// Whatever the stacks are: a saving is never more than the program used, it grows evenly
// with the percentage, and a caller's is at least that of the function it always calls.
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
			p, err := Predict(f, "", function, percent)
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
	}
}
