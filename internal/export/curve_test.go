package export

import (
	"math"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/fingerprint"
	"github.com/AkileshD/Eco-BPF-real-/internal/service"
	"github.com/AkileshD/Eco-BPF-real-/internal/spike"
)

// joules is the energy under a line of a curve whose parts have these lengths.
func joules(watts, seconds []float64) (sum float64) {
	for i, w := range watts {
		sum += w * seconds[i]
	}
	return sum
}

// A curve has the same energy as the numbers beside it, however many points it has.
func TestCurves(t *testing.T) {
	ivs := scriptedRun(100)
	for _, tc := range []struct {
		window time.Duration
		points int
		filter api.Filter
		parts  int
	}{
		{100 * time.Second, 100, api.Filter{}, 100},
		{100 * time.Second, 300, api.Filter{}, 100},
		{100 * time.Second, 50, api.Filter{Comm: "webapp"}, 51}, // interval 1 is alone: parts go by the number
		{100 * time.Second, 7, api.Filter{PID: 42}, 7},
		{10 * time.Second, 1, api.Filter{}, 2},
	} {
		span := Last(tc.window)
		r := Functions(ivs, span, Pick{Filter: tc.filter}, 3)
		Curves(&r, ivs, span, Pick{Filter: tc.filter}, tc.points)
		c := r.Window.Curve
		if len(c.Times) != tc.parts || len(c.Package) != tc.parts || len(c.Idle) != tc.parts || len(c.Shown) != tc.parts {
			t.Errorf("%+v: %d parts, want %d", tc, len(c.Times), tc.parts)
			continue
		}
		start, seconds := r.Window.From, []float64{}
		for _, end := range c.Times {
			seconds = append(seconds, end.Sub(start).Seconds())
			start = end
		}
		if !start.Equal(r.Window.To) {
			t.Errorf("%+v: the curve ends at %v, the window at %v", tc, start, r.Window.To)
		}
		for name, pair := range map[string][2]float64{
			"package": {joules(c.Package, seconds), r.Window.PackageJ},
			"idle":    {joules(c.Idle, seconds), r.Window.IdleJ},
			"shown":   {joules(c.Shown, seconds), r.Window.ShownJ},
		} {
			if !near(pair[0], pair[1]) {
				t.Errorf("%+v: %s has %g J under the curve and %g J beside it", tc, name, pair[0], pair[1])
			}
		}
		for _, f := range r.Functions {
			if got := joules(f.SelfCurve, seconds); !near(got, f.SelfJ) {
				t.Errorf("%+v: %s has %g J under its own curve, want %g", tc, f.Function, got, f.SelfJ)
			}
			if got := joules(f.TotalCurve, seconds); !near(got, f.TotalJ) {
				t.Errorf("%+v: %s has %g J under its total curve, want %g", tc, f.Function, got, f.TotalJ)
			}
		}
	}
	// One second later, the curve has moved and kept its shape.
	curve := func(n int) *api.Curve {
		r := Functions(ivs[:n], Last(60*time.Second), Pick{}, 1)
		Curves(&r, ivs[:n], Last(60*time.Second), Pick{}, 6)
		return r.Window.Curve
	}
	if a, b := curve(95).Package, curve(96).Package; !slices.Equal(a[1:len(a)-1], b[1:len(b)-1]) {
		t.Errorf("the curve changed its shape:\n%v\n%v", a, b)
	}
	var none api.FunctionsResponse
	Curves(&none, nil, Last(time.Second), Pick{}, 5)
	if c := none.Window.Curve; c.Times == nil || c.Package == nil || c.Shown == nil {
		t.Errorf("an empty curve must be [] in JSON: %+v", c)
	}
}

// by=program adds up the processes with one name in one service, also under the curves.
func TestFunctionsByProgram(t *testing.T) {
	var ivs []Interval
	for seq := 1; seq <= 20; seq++ {
		var samples []attrib.Sample
		for i := range 12 {
			pid := uint32(100 + i + seq/5) // they come and go
			samples = append(samples, attrib.Sample{TGID: pid, CgroupID: []uint64{cgBusy, cgBusy, cgBusy, cgWeb}[pid%4],
				User: []uint64{aHot + 0x10, aRound + 0x21}, Weight: uint64(100 + i*seq), Count: 2})
		}
		m, res := resultOf(seq, 20_000_000, 2, samples)
		for i := range res.Processes {
			res.Processes[i].Comm = "worker"
		}
		ivs = append(ivs, NewInterval(m, res))
	}
	span, all := Last(10*time.Second), Pick{ByProgram: true}
	r, each := Functions(ivs, span, all, 0), Functions(ivs, span, Pick{}, 0)
	Curves(&r, ivs, span, all, 1)
	if r.Count != 4 || !near(r.Window.ShownJ, 180) {
		t.Fatalf("%d rows and %g J: %+v", r.Count, r.Window.ShownJ, r.Functions)
	}
	var self float64
	for _, f := range r.Functions {
		self += f.SelfJ
		var n int
		var joules, squares float64
		var samples uint64
		for _, e := range each.Functions {
			if e.Function == f.Function && e.Service == f.Service {
				n++
				joules += e.TotalJ
				samples += e.TotalSamples
				squares += e.TotalMarginJ * e.TotalMarginJ
			}
		}
		if f.Comm != "worker" || f.PID != 0 || f.Processes != n || n < 3 || !near(f.TotalJ, joules) || f.TotalSamples != samples {
			t.Errorf("%s in %s is %+v, want %d processes with %g J and %d samples", f.Function, f.Service.Name, f, n, joules, samples)
		}
		if f.TotalMarginJ <= 0 || f.TotalMarginJ >= math.Sqrt(squares) {
			t.Errorf("%s in %s: ± %g, want less than %g, which counts a sample too many for each process", f.Function, f.Service.Name, f.TotalMarginJ, math.Sqrt(squares))
		}
		seconds := []float64{r.Window.Curve.Times[0].Sub(r.Window.From).Seconds(), r.Window.To.Sub(r.Window.Curve.Times[0]).Seconds()}
		if under := f.TotalCurve[0]*seconds[0] + f.TotalCurve[1]*seconds[1]; !near(under, f.TotalJ) {
			t.Errorf("%s in %s: %g J under the curve, want %g", f.Function, f.Service.Name, under, f.TotalJ)
		}
	}
	if !near(self, r.Window.ActiveJ) {
		t.Errorf("Σ self %g, want %g", self, r.Window.ActiveJ)
	}
	// The filter holds for the curves too, although a row does not say which processes it has.
	mine := Pick{Filter: api.Filter{PID: 104}, ByProgram: true}
	r = Functions(ivs, span, mine, 0)
	Curves(&r, ivs, span, mine, 1)
	if r.Count != 2 || r.Functions[0].PID != 104 || r.Functions[0].Processes != 1 || !slices.Equal(r.Functions[0].SelfCurve, r.Window.Curve.Shown) {
		t.Errorf("one process: %+v, shown %v", r.Functions, r.Window.Curve.Shown)
	}
}

// Every stack has its own curve, with the same energy as the number beside it.
func TestFlameCurves(t *testing.T) {
	ivs, span, f := scriptedRun(20), Last(10*time.Second), api.Filter{Comm: "webapp"}
	r := Flame(ivs, span, f)
	FlameCurves(&r, ivs, span, f, 10)
	c := r.Window.Curve
	if len(r.Stacks) != 2 || len(c.Times) != 10 || !near(joules(c.Package, slices.Repeat([]float64{1}, 10)), r.Window.PackageJ) {
		t.Fatalf("%d stacks, curve %+v", len(r.Stacks), c)
	}
	for _, s := range r.Stacks {
		if len(s.Curve) != 10 || !near(joules(s.Curve, slices.Repeat([]float64{1}, 10)), s.EnergyJ) {
			t.Errorf("%v has %v W under its curve, want %g J", s.Frames, s.Curve, s.EnergyJ)
		}
	}
	none := Flame(nil, span, f)
	if FlameCurves(&none, nil, span, f, 10); none.Window.Curve == nil {
		t.Error("a curve without intervals must be there, and empty")
	}
}

func TestFunctionsByName(t *testing.T) {
	r := Functions(scriptedRun(20), Last(10*time.Second), Pick{Names: []string{"main.round"}}, 0)
	all := Functions(scriptedRun(20), Last(10*time.Second), Pick{}, 0)
	i := slices.IndexFunc(all.Functions, func(f api.Function) bool { return f.Function == "main.round" })
	if r.Count != 1 || r.Functions[0].TotalJ != all.Functions[i].TotalJ || r.Window.ShownJ != all.Window.ShownJ {
		t.Errorf("main.round alone: %+v", r)
	}
}

// What the dashboard asks for on top of the older endpoints: the way of the energy, curves,
// spikes and new programs.
func TestDashboardEndpoints(t *testing.T) {
	start := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Minute)
	h := openHistory(t, t.TempDir(), 4<<20)
	files := map[uint32]string{1: "/srv/app", 2: "/tmp/kworkerd"}
	// Two hours with one program, then one more hour with a second one that uses four times as much.
	for i := range 180 {
		res := energy.Result{PackageJ: 600, ActiveJ: 60, Processes: []energy.Process{{PID: 1, Comm: "app", EnergyJ: 60}}}
		if i >= 125 {
			res.PackageJ, res.ActiveJ = 900, 300
			res.Processes = append(res.Processes, energy.Process{PID: 2, Comm: "kworkerd", EnergyJ: 240})
		}
		meta := Meta{Seq: uint64(i + 1), End: start.Add(time.Duration(i+1) * time.Minute), Dt: time.Minute,
			File: func(pid uint32) string { return files[pid] }, Services: func(uint64) service.Service { return service.Service{} }}
		if err := h.Export(meta, res); err != nil {
			t.Fatal(err)
		}
	}
	ring := NewRing[Interval](300)
	for _, iv := range scriptedRun(100) {
		ring.Push(iv)
	}
	srv := httptest.NewServer(NewServer(ring, h, testInfo, nil))
	defer srv.Close()
	hour := "?from=" + start.Add(2*time.Hour).Format(time.RFC3339) + "&to=" + start.Add(3*time.Hour).Format(time.RFC3339)

	var flow api.FlowResponse
	get(t, srv, api.PathFlow+"?window=5s", 200, &flow)
	sum := 0.0
	for _, p := range flow.Programs {
		sum += p.EnergyJ
	}
	if len(flow.Programs) != 2 || flow.Window.Node != "node1" || !near(sum, flow.Window.ShownJ) {
		t.Errorf("/flow: %+v", flow)
	}

	get(t, srv, api.PathFlow+"?window=20s&points=4", 200, &flow)
	for _, p := range flow.Programs {
		joules, start := 0.0, flow.Window.From
		for i, end := range flow.Window.Curve.Times {
			joules += p.Curve[i] * end.Sub(start).Seconds()
			start = end
		}
		if n := len(flow.Window.Curve.Times); n < 4 || len(p.Curve) != n || !near(joules, p.EnergyJ) || len(p.Steps[0].Curve) != n {
			t.Errorf("/flow with points, %s has %g J and a curve of %g J: %v", p.Comm, p.EnergyJ, joules, p.Curve)
		}
	}

	var functions api.FunctionsResponse
	get(t, srv, api.PathFunctions+"?window=1m&points=60&function=main.hot&comm=busyloop", 200, &functions)
	if len(functions.Functions) != 1 || len(functions.Functions[0].TotalCurve) != 60 || len(functions.Window.Curve.Shown) != 60 {
		t.Errorf("/functions with points: %+v", functions)
	}
	get(t, srv, api.PathFunctions+"?window=1m&function=main.hot&function=main.main&function=&comm=busyloop", 200, &functions)
	if len(functions.Functions) != 2 {
		t.Errorf("/functions with two names: %+v", functions)
	}

	var programs api.ProgramsResponse
	get(t, srv, api.PathPrograms+hour+"&points=12", 200, &programs)
	if len(programs.Programs) != 2 || programs.Programs[0].Comm != "kworkerd" || len(programs.Curve.Times) < 10 || len(programs.Curve.Times) > 13 {
		t.Fatalf("/programs with points: %+v", programs)
	}
	// 6 minutes to a part: 2.5 W after it started, and nothing before.
	first, last := programs.Programs[0].Curve[0], programs.Programs[0].Curve[len(programs.Curve.Times)-1]
	if first > 1 || last != 4 || programs.Curve.Package[len(programs.Curve.Times)-1] != 15 || programs.Curve.Idle[0] != 9 {
		t.Errorf("the curve of kworkerd goes from %g to %g W, everything: %+v", first, last, programs.Curve)
	}

	var spikes spike.Report
	if get(t, srv, api.PathSpikes+"?window=4h&n=5", 200, &spikes); len(spikes.Minutes) != 5 || spikes.Usual.Watts != 10 || spikes.Minutes[0].Watts != 15 {
		t.Errorf("/spikes: %+v", spikes)
	}
	var odd fingerprint.Report
	if get(t, srv, api.PathOdd+hour, 200, &odd); len(odd.Odd) != 1 || odd.Odd[0].Comm != "kworkerd" || odd.Normal != 1 || math.Abs(odd.Learned-7200) > 1 {
		t.Errorf("/odd: %+v", odd)
	}
	if get(t, srv, api.PathOdd+"?window=all", 200, &odd); odd.Learned != 0 || odd.Odd == nil || len(odd.Odd) != 0 {
		t.Errorf("/odd with nothing to learn from: %+v", odd)
	}

	for path, want := range map[string]string{
		api.PathFunctions + "?points=0":   "points: want 1 to 2000",
		api.PathPrograms + "?points=2001": "points: want 1 to 2000",
		api.PathSpikes + "?n=0":           "n: want a positive integer",
		api.PathFlow + "?n=3":             "n: not supported here",
		api.PathFlow + "?points=0":        "points: want 1 to 2000",
	} {
		var e api.Error
		if get(t, srv, path, 400, &e); !strings.Contains(e.Error, want) {
			t.Errorf("%s: %q, want %q", path, e.Error, want)
		}
	}
}

// On a busy machine the curves of all functions would not fit into the agent's memory.
func TestManyCurves(t *testing.T) {
	for _, tc := range []struct{ n, points, curves, parts int }{
		{300, 300, 1, 300}, {300, 60, 100, 60}, {300, 300, 3000, 300}, {300, 300, 100_000, 10}, {300, 300, 10 * maxValues, 1}, {1, 5, 0, 1},
	} {
		c := newCurve(tc.n, tc.points, tc.curves)
		if parts := (tc.n + c.size - 1) / c.size; parts != tc.parts {
			t.Errorf("%+v: %d parts", tc, parts)
		}
	}

	iv := scripted(1)
	one := iv.Funcs[0]
	for i := range 4000 {
		one.Name = "f" + strconv.Itoa(i)
		iv.Funcs = append(iv.Funcs, one)
	}
	ivs := make([]Interval, 200)
	for i := range ivs {
		ivs[i] = iv
		ivs[i].Seq = uint64(i + 1)
	}
	span := Last(time.Hour)
	r := Functions(ivs, span, Pick{}, 0)
	Curves(&r, ivs, span, Pick{}, 200)
	if n := len(r.Functions); n < 4000 || 2*n*len(r.Window.Curve.Times) > maxValues+2*n || len(r.Functions[0].SelfCurve) != len(r.Window.Curve.Times) {
		t.Errorf("%d functions with %d points each", n, len(r.Window.Curve.Times))
	}
}
