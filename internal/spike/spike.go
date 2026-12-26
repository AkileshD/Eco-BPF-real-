// Package spike finds the minutes in a saved history that used far more power than
// usual, and the function behind each (S28). It only reads what /api/v1/history answers.
package spike

import (
	"cmp"
	"slices"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

const (
	// Above is how much more than the usual minute one has to use to count as a spike.
	Above = 1.1
	// explains is the part of a spike's extra power that one of a program's own functions
	// must have added to be named before the garbage collector, the kernel or a library.
	explains = 0.1
)

// Report is what Find returns. Watts of functions are estimates.
type Report struct {
	Seconds float64  `json:"seconds"` // recorded in that time
	Usual   Minute   `json:"usual"`   // the one in the middle, by power
	Minutes []Minute `json:"minutes"` // the spikes, the highest first
}

// Minute is one saved minute.
type Minute struct {
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	Watts     float64   `json:"watts"`      // package power, idle included
	PeakWatts float64   `json:"peak_watts"` // its highest interval
	Cause     *Cause    `json:"cause"`      // null if no function rose
}

// Cause is the function that rose the most above its own usual watts. The one that used
// the most is often the one that always does. A program's own functions go first: when
// Go's garbage collector rises, it is because the program made more garbage.
type Cause struct {
	Comm       string  `json:"comm"`
	Function   string  `json:"function"`
	Caller     string  `json:"caller"` // the program's own function that called it; "" if none or not known
	Watts      float64 `json:"watts"`
	UsualWatts float64 `json:"usual_watts"`
}

// Find returns at most n spikes. "Usual" is the median over all minutes, so the spikes
// themselves hardly change it.
func Find(minutes []api.HistoryMinute, n int) Report {
	r := Report{Minutes: []Minute{}}
	longest := 0.0
	for _, m := range minutes {
		r.Seconds += m.Seconds
		longest = max(longest, m.Seconds)
	}
	// A restart cuts a minute short, and a few seconds say little about its power.
	minutes = slices.DeleteFunc(slices.Clone(minutes), func(m api.HistoryMinute) bool {
		return m.Seconds == 0 || m.Seconds < longest/2
	})
	if len(minutes) == 0 {
		return r
	}

	type function struct{ comm, name string }
	usual := map[function][]float64{} // watts in every minute it is listed in
	var all []Minute
	for _, m := range minutes {
		all = append(all, Minute{From: m.From, To: m.To, Watts: m.PackageJ / m.Seconds, PeakWatts: m.PeakWatts})
		for _, f := range m.Functions {
			k := function{f.Comm, f.Function}
			usual[k] = append(usual[k], f.EnergyJ/m.Seconds)
		}
	}
	highestFirst := func(a, b Minute) int { return cmp.Compare(b.Watts, a.Watts) }
	r.Usual = slices.SortedStableFunc(slices.Values(all), highestFirst)[len(all)/2]

	for i, m := range minutes {
		spike := all[i]
		if spike.Watts < Above*r.Usual.Watts {
			continue
		}
		var own, other *Cause // the ones that rose the most
		for _, f := range m.Functions {
			best := &other
			if isOwn(f) {
				best = &own
			}
			c := &Cause{f.Comm, owner.Short(f.Function), owner.Short(f.Caller), f.EnergyJ / m.Seconds,
				middle(usual[function{f.Comm, f.Function}], len(minutes))}
			if c.rise() > 0 && (*best == nil || c.rise() > (*best).rise()) {
				*best = c
			}
		}
		spike.Cause = other
		if own != nil && (other == nil || own.rise() >= explains*(spike.Watts-r.Usual.Watts)) {
			spike.Cause = own
		}
		r.Minutes = append(r.Minutes, spike)
	}
	slices.SortStableFunc(r.Minutes, highestFirst)
	r.Minutes = r.Minutes[:min(n, len(r.Minutes))]
	return r
}

func (c *Cause) rise() float64 { return c.Watts - c.UsualWatts }

// isOwn reports whether a function is the program's own. Minutes saved before Kind was
// added only have the name, which still shows the garbage collector and the kernel.
func isOwn(f api.HistoryFunction) bool {
	return f.Kind == "" && owner.Kind(f.Function) == owner.Library
}

// middle is the median of n values. The ones not given are 0.
func middle(values []float64, n int) float64 {
	all := append(slices.Clone(values), make([]float64, n-len(values))...)
	slices.Sort(all)
	return all[(n-1)/2]
}
