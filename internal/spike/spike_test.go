package spike

import (
	"slices"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

var start = time.Date(2027, 2, 13, 9, 0, 0, 0, time.UTC)

// minute is minute n of a server that always does some work in "steady".
func minute(n int, seconds, watts float64, functions map[string]float64) api.HistoryMinute {
	m := api.HistoryMinute{From: start.Add(time.Duration(n) * time.Minute), Seconds: seconds, PackageJ: watts * seconds, PeakWatts: watts + 1}
	m.To = m.From.Add(time.Duration(seconds) * time.Second)
	m.Functions = append(m.Functions, api.HistoryFunction{Comm: "app", Function: "example.com/x/web.steady", EnergyJ: 3 * seconds})
	for f, w := range functions {
		m.Functions = append(m.Functions, api.HistoryFunction{Comm: "app", Function: f, EnergyJ: w * seconds})
	}
	return m
}

func TestFind(t *testing.T) {
	minutes := []api.HistoryMinute{
		minute(0, 60, 5, map[string]float64{"example.com/x/search.rank": 0.5}),
		minute(1, 60, 5.2, map[string]float64{"example.com/x/search.rank": 0.7}),
		minute(2, 60, 12, map[string]float64{"example.com/x/report.build": 7, "example.com/x/search.rank": 0.5}),
		minute(3, 2, 40, map[string]float64{"example.com/x/search.rank": 35}), // a restart cut it short
		minute(4, 60, 7, map[string]float64{"example.com/x/search.rank": 2.6}),
		minute(5, 60, 4, nil),
	}
	r := Find(minutes, 3)
	if r.Seconds != 302 || r.Usual.Watts != 5.2 || !r.Usual.From.Equal(minutes[1].From) || r.Usual.Cause != nil {
		t.Errorf("usual: %+v over %v s", r.Usual, r.Seconds)
	}
	if len(r.Minutes) != 2 || !r.Minutes[0].From.Equal(minutes[2].From) || !r.Minutes[1].From.Equal(minutes[4].From) {
		t.Fatalf("spikes: %+v", r.Minutes)
	}
	// search.rank and steady use power in the highest minute too, as always.
	if c := r.Minutes[0].Cause; c == nil || *c != (Cause{Comm: "app", Function: "report.build", Watts: 7}) || r.Minutes[0].PeakWatts != 13 {
		t.Errorf("the highest: %+v, cause %+v", r.Minutes[0], c)
	}
	if c := r.Minutes[1].Cause; c == nil || c.Function != "search.rank" || c.UsualWatts != 0.5 {
		t.Errorf("the second: %+v", c)
	}
	if one := Find(minutes, 1); len(one.Minutes) != 1 || one.Minutes[0].Watts != 12 {
		t.Errorf("only one asked for: %+v", one.Minutes)
	}
}

// More garbage to collect is what the program's own code caused, so that is named, unless
// it explains almost nothing of the spike.
func TestFindOwnFirst(t *testing.T) {
	const gc, kernel, own = "runtime.gcBgMarkWorker", "[kernel]", "example.com/x/search.Tokenize"
	for _, tc := range []struct {
		name  string
		watts map[string]float64
		old   bool // saved before kinds were
		want  Cause
	}{
		{"own code and the collector", map[string]float64{gc: 11.5, own: 8.7}, false, Cause{Function: "search.Tokenize", Caller: "search.rank", Watts: 8.7}},
		{"an older file", map[string]float64{gc: 11.5, own: 8.7}, true, Cause{Function: "search.Tokenize", Watts: 8.7}},
		{"only the collector", map[string]float64{gc: 11.5}, false, Cause{Function: gc, Watts: 11.5}},
		{"own code hardly rose", map[string]float64{kernel: 18, own: 0.2}, false, Cause{Function: kernel, Watts: 18}},
		{"nothing else rose", map[string]float64{own: 0.2}, false, Cause{Function: "search.Tokenize", Caller: "search.rank", Watts: 0.2}},
	} {
		tc.want.Comm = "app"
		m := minute(2, 60, 25, tc.watts)
		for i := range m.Functions {
			switch f := &m.Functions[i]; {
			case tc.old:
			case f.Function == own:
				f.Caller = "example.com/x/search.rank"
			case f.Function == gc || f.Function == kernel:
				f.Kind = owner.Kind(f.Function)
			}
		}
		r := Find([]api.HistoryMinute{minute(0, 60, 5, nil), minute(1, 60, 5, nil), m}, 1)
		if len(r.Minutes) != 1 || r.Minutes[0].Cause == nil || *r.Minutes[0].Cause != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, r.Minutes[0].Cause, tc.want)
		}
	}
}

// A compiler's energy is in a thousand small functions. The program is named all the same, and
// not a function of another program that rose a little.
func TestFindProgram(t *testing.T) {
	with := func(m api.HistoryMinute, programs map[string]float64) api.HistoryMinute {
		m.Programs = []api.HistoryProgram{}
		for comm, w := range programs {
			m.Programs = append(m.Programs, api.HistoryProgram{Comm: comm, EnergyJ: w * m.Seconds})
		}
		return m
	}
	const rank = "example.com/x/search.rank"
	usual := []api.HistoryMinute{
		with(minute(0, 60, 5, map[string]float64{rank: 0.5}), map[string]float64{"app": 3.5, "compile": 0.2}),
		with(minute(1, 60, 5, map[string]float64{rank: 0.5}), map[string]float64{"app": 3.5, "compile": 0.2}),
		with(minute(2, 60, 5, map[string]float64{rank: 0.5}), map[string]float64{"app": 3.5}),
	}
	high := with(minute(3, 60, 20, map[string]float64{rank: 1.5}), map[string]float64{"app": 4.5, "compile": 14})
	cause := func() Cause {
		r := Find(append(slices.Clone(usual), high), 1)
		if len(r.Minutes) != 1 || r.Minutes[0].Cause == nil {
			t.Fatalf("%+v", r)
		}
		return *r.Minutes[0].Cause
	}
	want := Cause{Comm: "compile", ProgramWatts: 14, ProgramUsualWatts: 0.2}
	if got := cause(); got != want {
		t.Errorf("no function of it is listed: %+v, want %+v", got, want)
	}
	high.Functions = append(high.Functions,
		api.HistoryFunction{Comm: "compile", Function: "runtime.gcBgMarkWorker", Kind: "Go's garbage collector", EnergyJ: 2 * 60},
		api.HistoryFunction{Comm: "compile", Function: "cmd/compile/internal/ssa.Compile", EnergyJ: 0.3 * 60})
	want.Function, want.Watts = "runtime.gcBgMarkWorker", 2
	if got := cause(); got != want {
		t.Errorf("its own code is flat: %+v, want %+v", got, want)
	}
	high.Functions[len(high.Functions)-1].EnergyJ = 3 * 60
	want.Function, want.Watts = "ssa.Compile", 3
	if got := cause(); got != want {
		t.Errorf("its own code goes first: %+v, want %+v", got, want)
	}
}

func TestFindNothing(t *testing.T) {
	if r := Find(nil, 5); r.Minutes == nil || len(r.Minutes) != 0 || r.Seconds != 0 {
		t.Errorf("nothing saved: %+v", r)
	}
	flat := []api.HistoryMinute{minute(0, 60, 5, nil), {}, minute(1, 60, 5.4, nil), minute(2, 60, 5.3, nil)} // the second holds no time at all
	if r := Find(flat, 5); len(r.Minutes) != 0 || r.Usual.Watts != 5.3 || r.Seconds != 180 {
		t.Errorf("no minute stands out: %+v", r)
	}
	// Power went up, but no function was sampled more.
	if r := Find([]api.HistoryMinute{minute(0, 60, 5, nil), minute(1, 60, 9, nil), minute(2, 60, 5, nil)}, 5); len(r.Minutes) != 1 || r.Minutes[0].Cause != nil {
		t.Errorf("a spike without a cause: %+v", r)
	}
}

func TestMiddle(t *testing.T) {
	for _, tc := range []struct {
		values []float64
		n      int
		want   float64
	}{{[]float64{3, 1, 2}, 3, 2}, {[]float64{4}, 3, 0}, {[]float64{4, 5}, 3, 4}, {[]float64{1, 2, 3, 4}, 4, 2}, {nil, 1, 0}} {
		if got := middle(tc.values, tc.n); got != tc.want {
			t.Errorf("middle(%v, %d) = %v, want %v", tc.values, tc.n, got, tc.want)
		}
	}
}
