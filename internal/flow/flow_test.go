package flow

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
	"github.com/AkileshD/Eco-BPF-real-/internal/endpoint"
	"github.com/AkileshD/Eco-BPF-real-/internal/ghost"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

const app = "github.com/AkileshD/Eco-BPF-real-/demo/app/"

func stack(comm string, joules float64, frames ...string) api.Stack {
	return api.Stack{Comm: comm, EnergyJ: joules, Frames: frames}
}

func noMargin(float64, chance.Basis) float64 { return 0 }

// serve is how the stacks of net/http's handlers start.
func serve(frames ...string) []string {
	return append([]string{"runtime.goexit", "net/http.(*Server).Serve.gowrap3", "net/http.(*conn).serve", "net/http.HandlerFunc.ServeHTTP"}, frames...)
}

var campus = []api.Stack{
	stack("oncampus", 20, serve(app+"web.(*Server).search-fm", app+"web.(*Server).search", app+"search.rankNaive", app+"search.Tokenize", "strings.FieldsFunc", app+"search.Tokenize.func1")...),
	stack("oncampus", 10, serve(app+"web.(*Server).search", app+"search.rankNaive", app+"search.Tokenize", "runtime.mallocgc")...),
	stack("oncampus", 15, serve(app+"web.(*Server).search", app+"search.rankNaive")...),
	stack("oncampus", 5, serve(app+"web.(*Server).search", "html/template.(*Template).Execute")...),
	stack("oncampus", 8, serve(app+"web.(*Server).login", app+"auth.CheckPassword", "golang.org/x/crypto/blowfish.encryptBlock")...),
	stack("oncampus", 7, "runtime.goexit", app+"spare.start.func1", app+"notices.latestPrecompress.func1", app+"notices.compressAll", "compress/gzip.(*Writer).Write"),
	stack("oncampus", 6, "runtime.goexit", "runtime.gcBgMarkWorker", "runtime.gcDrain"),
	stack("oncampus", 2, "runtime.goexit", "net/http.(*conn).serve", "net/http.(*conn).readRequest"),
	stack("busyloop", 12, "runtime.main", "main.main", "main.round", "main.hot"),
	stack("busyloop", 4, "runtime.main", "main.main", "main.round", "main.warm"),
	stack("busyloop", 0.1, "runtime.main", "main.main", "main.setup"),
	stack("redis-server", 3, "main", "aeMain", "readQueryFromClient", "[kernel]"),
	stack("chrome", 9, "[unknown] in /opt/chrome", "[unknown] in /opt/chrome"),
}

// draw writes a step and what follows as one line, such as "a 3 (b 2) [c 1] +4".
func draw(s api.FlowStep) string {
	out := fmt.Sprintf("%s %g", owner.Short(s.Name), s.EnergyJ)
	for _, n := range s.Steps {
		out += " (" + draw(n) + ")"
	}
	for _, b := range s.Burned {
		out += fmt.Sprintf(" [%s %g]", owner.Short(b.Function), b.EnergyJ)
	}
	if s.StartedBy != "" {
		out += " by " + owner.Short(s.StartedBy)
	}
	if s.More > 0 {
		out += fmt.Sprintf(" +%d", s.More)
	}
	return out
}

func TestBuild(t *testing.T) {
	campus := append([]api.Stack{}, campus...)
	campus[8].PID, campus[9].PID, campus[10].PID = 7, 3, 7
	want := map[string][]string{
		"oncampus": {
			"web.(*Server).search 50 (search.rankNaive 45 (search.Tokenize 30 [search.Tokenize.func1 20] [runtime.mallocgc 10]) [search.rankNaive 15]) [template.(*Template).Execute 5]",
			"outside 15 (notices.compressAll 7 [gzip.(*Writer).Write 7] by notices.latestPrecompress) (Go's garbage collector 6 [runtime.gcDrain 6]) (HTTP handling 2 [http.(*conn).readRequest 2])",
			"web.(*Server).login 8 (auth.CheckPassword 8 [blowfish.encryptBlock 8])",
		},
		"busyloop":     {"main.main 16.1 (main.round 16 (main.hot 12 [main.hot 12]) (main.warm 4 [main.warm 4])) +1"},
		"redis-server": {"main 3 (aeMain 3 (readQueryFromClient 3 [[kernel] 3]))"},
		"chrome":       {"code without names 9 [[unknown] in /opt/chrome 9]"},
	}
	order := []string{"oncampus", "busyloop", "chrome", "redis-server"}
	got := Build(campus, endpoint.Default, noMargin)
	if len(got) != len(order) {
		t.Fatalf("%d programs: %+v", len(got), got)
	}
	for i, p := range got {
		if p.Comm != order[i] {
			t.Errorf("program %d is %s, want %s", i, p.Comm, order[i])
		}
		for j, s := range p.Steps {
			if j >= len(want[p.Comm]) || draw(s) != want[p.Comm][j] {
				t.Errorf("%s, step %d: %s", p.Comm, j, draw(s))
			}
		}
		if len(p.Steps) != len(want[p.Comm]) {
			t.Errorf("%s: %d steps, want %d", p.Comm, len(p.Steps), len(want[p.Comm]))
		}
	}
	if pids := got[1].PIDs; len(pids) != 2 || pids[0] != 3 || pids[1] != 7 {
		t.Errorf("pids of busyloop: %v", pids)
	}
	if got := Build(nil, endpoint.Default, noMargin); got == nil || len(got) != 0 {
		t.Errorf("no stacks: %v", got)
	}
	if got := Build([]api.Stack{{Comm: "a", EnergyJ: 1}}, endpoint.Default, noMargin); len(got) != 1 || len(got[0].Steps) != 0 {
		t.Errorf("a stack without frames: %+v", got)
	}
}

// Every step has the power over time of the stacks that go through it.
func TestBuildCurves(t *testing.T) {
	of := func(curve []float64, frames ...string) api.Stack {
		return api.Stack{Comm: "busyloop", EnergyJ: curve[0] + curve[1], Frames: frames, Curve: curve}
	}
	p := Build([]api.Stack{of([]float64{2, 4}, "main.main", "main.hot"), of([]float64{0, 3}, "main.main", "main.hot", "strings.ToLower"), of([]float64{1, 1}, "main.main", "main.warm")}, endpoint.Default, noMargin)[0]
	top := p.Steps[0]
	hot := top.Steps[0]
	for _, c := range []struct {
		name      string
		got, want []float64
	}{{"the program", p.Curve, []float64{3, 8}}, {"main.main", top.Curve, []float64{3, 8}}, {"main.hot", hot.Curve, []float64{2, 7}}, {"what it burned itself", hot.Burned[0].Curve, []float64{2, 4}}} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, c.got, c.want)
		}
	}
	if p := Build(campus, endpoint.Default, noMargin)[0]; p.Curve != nil || p.Steps[0].Curve != nil {
		t.Error("stacks without curves give none")
	}
}

// A gRPC server calls its methods through an interface, so Go puts a wrapper in between:
// catalog.Watch is called by (*catalog).Watch. Both are the same step.
func TestBuildMethodWithWrapper(t *testing.T) {
	const g = "google.golang.org/grpc.(*Server)."
	watch := []string{"runtime.goexit", g + "serveStreams.func2.1", g + "handleStream", g + "processRPC", "shop/pb._Catalog_Watch_Handler", "main.(*catalog).Watch", "main.catalog.Watch", "main.work"}
	got := Build([]api.Stack{
		stack("shopd", 1, watch[:6]...), // the wrapper itself
		stack("shopd", 6, watch...),
		stack("shopd", 2, "runtime.goexit", g+"handleRawConn.func1", g+"serveStreams", "syscall.read"),
	}, endpoint.Default, noMargin)
	want := []string{"pb._Catalog_Watch_Handler 7 (main.catalog.Watch 7 (main.work 6 [main.work 6]) [main.(*catalog).Watch 1])", "outside 2 (HTTP handling 2 [syscall.read 2])"}
	for i, s := range got[0].Steps {
		if i >= len(want) || draw(s) != want[i] {
			t.Errorf("step %d: %s", i, draw(s))
		}
	}
}

// Work outside requests is the same here and in `ecobpf ghosts`.
func TestBuildAgreesWithGhosts(t *testing.T) {
	outside := map[string]float64{}
	for _, s := range Build(campus, endpoint.Default, noMargin)[0].Steps {
		if s.Kind == Outside {
			for _, n := range s.Steps {
				if n.Kind == Function {
					n.Name = ghost.Own
				}
				outside[n.Name] += n.EnergyJ
			}
		}
	}
	for _, part := range ghost.Find(campus, endpoint.Default)[0].Outside {
		if math.Abs(outside[part.Kind]-part.EnergyJ) > 1e-9 {
			t.Errorf("%s: %g J, and ghosts says %g J", part.Kind, outside[part.Kind], part.EnergyJ)
		}
		delete(outside, part.Kind)
	}
	if len(outside) > 0 {
		t.Errorf("ghosts does not have %v", outside)
	}
}

// Every step passes on or burns exactly what it got, except for the small things it only
// counts, and the programs add up to all stacks.
func TestBuildKeepsAllEnergy(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	names := []string{"runtime.mallocgc", "net/http.(*conn).serve", "net/http.HandlerFunc.ServeHTTP", app + "web.(*Server).search", app + "web.(*Server).login",
		app + "search.rankNaive", app + "search.Tokenize", app + "search.Tokenize.func1", "strings.ToLower", "[kernel]", "main.main", "[unknown]"}
	for range 200 {
		var stacks []api.Stack
		all := 0.0
		for range 1 + rng.IntN(60) {
			frames := []string{"runtime.goexit"}
			for range 1 + rng.IntN(8) {
				frames = append(frames, names[rng.IntN(len(names))])
			}
			j := rng.ExpFloat64()
			all += j
			stacks = append(stacks, stack([]string{"a", "b"}[rng.IntN(2)], j, frames...))
		}
		sum := 0.0
		for _, p := range Build(stacks, endpoint.Default, noMargin) {
			sum += p.EnergyJ
			check(t, api.FlowStep{Name: p.Comm, EnergyJ: p.EnergyJ, Steps: p.Steps, More: p.More}, Small*all)
		}
		if math.Abs(sum-all) > 1e-9*all {
			t.Fatalf("programs have %g J, the stacks %g J", sum, all)
		}
	}
}

func check(t *testing.T, s api.FlowStep, small float64) {
	t.Helper()
	left := s.EnergyJ
	for _, n := range s.Steps {
		left -= n.EnergyJ
		check(t, n, small)
	}
	for _, b := range s.Burned {
		left -= b.EnergyJ
	}
	if left < -1e-9 || left > float64(s.More)*small+1e-9 {
		t.Fatalf("%s: %g J are missing, and only %d small things are left out: %s", s.Name, left, s.More, draw(s))
	}
}
