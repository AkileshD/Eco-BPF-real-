// Package fingerprint knows which programs normally run on a machine, and finds one that
// doesn't belong there, such as a hidden miner (S36). It only compares two answers of
// /api/v1/programs: a time to learn from, and a later one to check.
//
// It looks for new programs, not for more work. Ten times the visitors make the same
// programs use ten times as much, and `ecobpf history` shows that.
package fingerprint

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

// Rules say which new programs matter. A miner has to run for long and to use a lot, or it
// earns nothing.
type Rules struct {
	Long  time.Duration // a program must have run for this long, in all
	Least float64       // and have used this part of the usual power meanwhile
}

// DefaultRules are the ones of `ecobpf odd`.
var DefaultRules = Rules{Long: 10 * time.Minute, Least: 0.05}

// rare is how little a program may have run before to still be new: less than a tenth of
// the time it runs now. So trying it out for a minute doesn't make it normal.
const rare = 0.1

// Report is what Find returns. Watts of programs are estimates.
type Report struct {
	Since      time.Time `json:"since"`           // where the time to check starts
	Learned    float64   `json:"learned_seconds"` // recorded before that, in the time to learn from
	Checked    float64   `json:"checked_seconds"` // recorded since
	UsualWatts float64   `json:"usual_watts"`     // average package power before, idle included
	LeastWatts float64   `json:"least_watts"`     // what a program must have used to be listed
	Normal     int       `json:"normal"`          // programs that ran before
	Odd        []Odd     `json:"odd"`             // the one that used the most first
}

// Odd is a program that hardly ran before.
type Odd struct {
	api.Program
	Watts  float64 `json:"watts"`          // while it ran
	Before float64 `json:"before_seconds"` // how long it had run before
	// Function is where it used the most in its last minute. Find doesn't know it: ask
	// /functions, as `ecobpf odd` does.
	Function string `json:"function"`
}

// Find returns the programs in now that don't belong to the pattern in before.
func Find(before, now api.ProgramsResponse, r Rules) Report {
	normal := merge(before.Programs)
	out := Report{Since: now.From, Learned: before.Seconds, Checked: now.Seconds, Normal: len(normal), Odd: []Odd{}}
	if before.Seconds > 0 {
		out.UsualWatts = before.PackageJ / before.Seconds
	}
	out.LeastWatts = r.Least * out.UsualWatts
	for id, p := range merge(now.Programs) {
		o := Odd{Program: p, Watts: p.EnergyJ / p.Seconds, Before: normal[id].Seconds}
		if p.Seconds >= r.Long.Seconds() && o.Watts >= out.LeastWatts && o.Before < rare*p.Seconds {
			out.Odd = append(out.Odd, o)
		}
	}
	slices.SortFunc(out.Odd, func(a, b Odd) int {
		return cmp.Or(cmp.Compare(b.EnergyJ, a.EnergyJ), cmp.Compare(a.Comm, b.Comm), cmp.Compare(a.File, b.File))
	})
	return out
}

// changing are the parts of a name that change with every version or start of the same
// program: numbers and hashes.
var changing = regexp.MustCompile(`[0-9a-f]{7,}|[0-9]+`)

// identity is what makes two programs the same: the name and the file. A miner that calls
// itself postgres still runs from another file.
func identity(p api.Program) string {
	return changing.ReplaceAllString(p.Comm+"\x00"+strings.TrimSuffix(p.File, " (deleted)"), "#")
}

// merge puts the versions of a program together, under the one that used the most.
func merge(programs []api.Program) map[string]api.Program {
	out := map[string]api.Program{}
	for _, p := range programs {
		if p.Seconds == 0 {
			continue
		}
		id := identity(p)
		m, seen := out[id]
		if !seen {
			out[id] = p
			continue
		}
		if p.EnergyJ > m.EnergyJ {
			m.Comm, m.File = p.Comm, p.File
		}
		m.Seconds += p.Seconds
		m.EnergyJ += p.EnergyJ
		if p.First.Before(m.First) {
			m.First = p.First
		}
		if p.Last.After(m.Last) {
			m.Last = p.Last
		}
		m.Services = slices.Concat(m.Services, p.Services)
		slices.Sort(m.Services)
		m.Services = slices.Compact(m.Services)
		out[id] = m
	}
	return out
}
