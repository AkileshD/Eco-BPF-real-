package spike

import (
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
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
		minute(1, 60, 5.5, map[string]float64{"example.com/x/search.rank": 0.7}),
		minute(2, 60, 12, map[string]float64{"example.com/x/report.build": 7, "example.com/x/search.rank": 0.5}),
		minute(3, 20, 7, map[string]float64{"example.com/x/search.rank": 2.6}), // a restart cut it short
		minute(4, 60, 4, nil),
	}
	r := Find(minutes, 3)
	if r.Seconds != 260 || r.Usual.Watts != 5.5 || !r.Usual.From.Equal(minutes[1].From) || r.Usual.Cause != nil {
		t.Errorf("usual: %+v over %v s", r.Usual, r.Seconds)
	}
	if len(r.Minutes) != 3 || !r.Minutes[0].From.Equal(minutes[2].From) || !r.Minutes[1].From.Equal(minutes[3].From) || r.Minutes[2] != r.Usual {
		t.Fatalf("minutes: %+v", r.Minutes)
	}
	// The steady function used more than the spike's in no minute's rise, only in total.
	if c := r.Minutes[0].Cause; c == nil || *c != (Cause{"app", "report.build", 7, 0}) || r.Minutes[0].PeakWatts != 13 {
		t.Errorf("the highest: %+v, cause %+v", r.Minutes[0], c)
	}
	if c := r.Minutes[1].Cause; c == nil || c.Function != "search.rank" || c.UsualWatts != 0.5 {
		t.Errorf("the second: %+v", c)
	}
}

func TestFindLittle(t *testing.T) {
	if r := Find(nil, 5); r.Minutes == nil || len(r.Minutes) != 0 || r.Seconds != 0 {
		t.Errorf("nothing saved: %+v", r)
	}
	one := []api.HistoryMinute{minute(0, 60, 5, nil), {}} // the second holds no time at all
	if r := Find(one, 5); len(r.Minutes) != 1 || r.Minutes[0].Cause != nil || r.Usual.Watts != 5 {
		t.Errorf("one minute has nothing to compare with: %+v", r)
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
