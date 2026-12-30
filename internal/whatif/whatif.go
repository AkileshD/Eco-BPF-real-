// Package whatif predicts what cheaper functions would save (S24): so many percent of the
// energy of each function and everything it calls. It is arithmetic on a profile, not an
// experiment, so every answer is called a prediction. Only a run with the change shows what
// it really saves (ecobpf compare).
package whatif

import (
	"fmt"
	"slices"
	"strings"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

// Note stands in every prediction.
const Note = "prediction, not a result: the same work, and nothing else changes"

// Prediction is what a program would use if some of its functions got cheaper.
type Prediction struct {
	Note      string     `json:"note"`
	Comm      string     `json:"comm"`
	Functions []Function `json:"functions"`
	Seconds   float64    `json:"seconds"` // the time the joules are from
	SavedJ    float64    `json:"saved_j"`

	ProgramJ Change `json:"program_j"`
	PackageJ Change `json:"package_j"` // the whole CPU, idle included: what RAPL shows
}

// Cheaper is a change to a function.
type Cheaper struct {
	Function string  `json:"function"`
	Percent  float64 `json:"percent"` // how much cheaper; 100 = gone
}

// Function is one that gets cheaper, with the energy of everything it calls.
type Function struct {
	Cheaper
	Change
}

// Change is energy in joules now, and then if the prediction holds.
type Change struct {
	Now  float64 `json:"now"`
	Then float64 `json:"then"`
}

// Predict answers "what if these functions of one program, each with everything it calls, got
// so many percent cheaper (0 to 100)?" for the time that flame covers. A function's full name
// or its short one (search.rankNaive) will do. An empty comm means any program.
//
// Where one of the functions calls another, both make the work cheaper, but nothing is saved
// twice: 50% and then 50% of the rest leaves 25%.
func Predict(flame api.FlameResponse, comm string, changes ...Cheaper) (Prediction, error) {
	p := Prediction{Note: Note, Seconds: flame.Window.To.Sub(flame.Window.From).Seconds()}
	for _, c := range changes {
		var err error
		if comm, c.Function, err = find(flame.Stacks, comm, c.Function); err != nil {
			return Prediction{}, err
		}
		if slices.ContainsFunc(p.Functions, func(f Function) bool { return f.Function == c.Function }) {
			return Prediction{}, fmt.Errorf("%s is there twice", owner.Short(c.Function))
		}
		p.Functions = append(p.Functions, Function{Cheaper: c})
	}
	p.Comm = comm
	for _, s := range flame.Stacks {
		if s.Comm != comm {
			continue
		}
		then := s.EnergyJ
		var runs []*Function // the ones in this stack; once each, even if it calls itself
		for i := range p.Functions {
			if f := &p.Functions[i]; slices.Contains(s.Frames, f.Function) {
				runs = append(runs, f)
				then *= 1 - f.Percent/100
			}
		}
		for _, f := range runs {
			f.add(s.EnergyJ, then)
		}
		p.ProgramJ.add(s.EnergyJ, then)
	}
	p.SavedJ = p.ProgramJ.Now - p.ProgramJ.Then
	p.PackageJ = Change{Now: flame.Window.PackageJ, Then: flame.Window.PackageJ - p.SavedJ}
	return p, nil
}

func (c *Change) add(now, then float64) {
	c.Now += now
	c.Then += then
}

// find returns the one program and the full name of the one function that are meant.
func find(stacks []api.Stack, comm, function string) (string, string, error) {
	type match struct{ comm, function string }
	var matches []match
	var comms, names, close []string
	add := func(to *[]string, s string) {
		if !slices.Contains(*to, s) {
			*to = append(*to, s)
		}
	}
	for _, s := range stacks {
		if comm != "" && s.Comm != comm {
			continue
		}
		for _, f := range s.Frames {
			short := owner.Short(f)
			if m := (match{s.Comm, f}); (f == function || short == function) && !slices.Contains(matches, m) {
				matches = append(matches, m)
				add(&comms, s.Comm)
				add(&names, f)
			}
			if strings.Contains(strings.ToLower(short), strings.ToLower(function)) {
				add(&close, short)
			}
		}
	}
	switch {
	case len(matches) == 1:
		return matches[0].comm, matches[0].function, nil
	case len(comms) > 1:
		return "", "", fmt.Errorf("%s runs in several programs (%s): choose one with -comm", function, strings.Join(comms, ", "))
	case len(names) > 1:
		return "", "", fmt.Errorf("several functions are called %s: use the full name, one of %s", function, strings.Join(names, ", "))
	case len(close) > 0:
		return "", "", fmt.Errorf("no function is called %q in this time; did you mean %s?", function, strings.Join(close[:min(5, len(close))], ", "))
	}
	return "", "", fmt.Errorf("no function is called %q in this time", function)
}
