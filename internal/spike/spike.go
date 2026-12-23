// Package spike finds the minutes in the saved history that used the most power, and the
// function behind each (S28). It works on the answer of /api/v1/history only. Every
// per-function number is an estimate.
package spike

import (
	"cmp"
	"slices"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

// Report is what the history says about a time.
type Report struct {
	Seconds float64  `json:"seconds"` // recorded in that time
	Usual   Minute   `json:"usual"`   // the one in the middle, by power
	Minutes []Minute `json:"minutes"` // the ones with the most power, the highest first
}

// Minute is one minute of the history.
type Minute struct {
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	Watts     float64   `json:"watts"`      // package power
	PeakWatts float64   `json:"peak_watts"` // of its highest interval
	Cause     *Cause    `json:"cause"`      // null if it used no more than usual
}

// Cause is the function whose power rose the most above its own usual.
type Cause struct {
	Comm       string  `json:"comm"`
	Function   string  `json:"function"`
	Watts      float64 `json:"watts"`
	UsualWatts float64 `json:"usual_watts"`
}

// Find returns the n minutes that used the most.
func Find(minutes []api.HistoryMinute, n int) Report {
	r := Report{Minutes: []Minute{}}
	type function struct{ comm, name string }
	usual := map[function][]float64{} // watts in every minute it is listed in
	minutes = slices.DeleteFunc(slices.Clone(minutes), func(m api.HistoryMinute) bool { return m.Seconds <= 0 })
	if len(minutes) == 0 {
		return r
	}
	for _, m := range minutes {
		r.Seconds += m.Seconds
		r.Minutes = append(r.Minutes, Minute{From: m.From, To: m.To, Watts: m.PackageJ / m.Seconds, PeakWatts: m.PeakWatts})
		for _, f := range m.Functions {
			k := function{f.Comm, f.Function}
			usual[k] = append(usual[k], f.EnergyJ/m.Seconds)
		}
	}
	highestFirst := func(a, b Minute) int { return cmp.Compare(b.Watts, a.Watts) }
	r.Usual = slices.SortedStableFunc(slices.Values(r.Minutes), highestFirst)[len(minutes)/2]
	for i, m := range minutes {
		if r.Minutes[i].Watts <= r.Usual.Watts {
			continue
		}
		for _, f := range m.Functions {
			c := Cause{f.Comm, owner.Short(f.Function), f.EnergyJ / m.Seconds, middle(usual[function{f.Comm, f.Function}], len(minutes))}
			if old := r.Minutes[i].Cause; c.Watts > c.UsualWatts && (old == nil || c.Watts-c.UsualWatts > old.Watts-old.UsualWatts) {
				r.Minutes[i].Cause = &c
			}
		}
	}
	slices.SortStableFunc(r.Minutes, highestFirst)
	r.Minutes = r.Minutes[:min(n, len(r.Minutes))]
	return r
}

// middle is the median of n values. The ones not given are 0.
func middle(values []float64, n int) float64 {
	all := append(slices.Clone(values), make([]float64, n-len(values))...)
	slices.Sort(all)
	return all[(n-1)/2]
}
