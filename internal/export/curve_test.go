package export

import (
	"math"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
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
		r := Functions(ivs, span, tc.filter, nil, 3)
		Curves(&r, ivs, span, tc.filter, tc.points)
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
		r := Functions(ivs[:n], Last(60*time.Second), api.Filter{}, nil, 1)
		Curves(&r, ivs[:n], Last(60*time.Second), api.Filter{}, 6)
		return r.Window.Curve
	}
	if a, b := curve(95).Package, curve(96).Package; !slices.Equal(a[1:len(a)-1], b[1:len(b)-1]) {
		t.Errorf("the curve changed its shape:\n%v\n%v", a, b)
	}
	var none api.FunctionsResponse
	Curves(&none, nil, Last(time.Second), api.Filter{}, 5)
	if c := none.Window.Curve; c.Times == nil || c.Package == nil || c.Shown == nil {
		t.Errorf("an empty curve must be [] in JSON: %+v", c)
	}
}

func TestFunctionsByName(t *testing.T) {
	r := Functions(scriptedRun(20), Last(10*time.Second), api.Filter{}, []string{"main.round"}, 0)
	all := Functions(scriptedRun(20), Last(10*time.Second), api.Filter{}, nil, 0)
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
	} {
		var e api.Error
		if get(t, srv, path, 400, &e); !strings.Contains(e.Error, want) {
			t.Errorf("%s: %q, want %q", path, e.Error, want)
		}
	}
}
