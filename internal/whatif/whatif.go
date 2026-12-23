// Package whatif predicts what a cheaper function would save (S24): so many percent of
// the energy of the function and everything it calls. It is arithmetic on a profile, not
// an experiment, so every answer is called a prediction. Only a run with the change
// shows what it really saves (ecobpf compare).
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

// Prediction is what a program would use if one of its functions got cheaper.
type Prediction struct {
	Note     string  `json:"note"`
	Comm     string  `json:"comm"`
	Function string  `json:"function"`
	Percent  float64 `json:"percent"` // how much cheaper; 100 = gone
	Seconds  float64 `json:"seconds"` // the time the joules are from
	SavedJ   float64 `json:"saved_j"`

	FunctionJ Change `json:"function_j"` // the function with everything it calls
	ProgramJ  Change `json:"program_j"`
	PackageJ  Change `json:"package_j"` // the whole CPU, idle included: what RAPL shows
}

// Change is energy now, and then if the prediction holds.
type Change struct {
	Now  float64 `json:"now"`
	Then float64 `json:"then"`
}

// Predict answers "what if this function, with everything it calls, got percent cheaper
// (0 to 100)?" for the time that flame covers. The function's full name or its short one
// (search.rankNaive) will do. An empty comm means any program.
func Predict(flame api.FlameResponse, comm, function string, percent float64) (Prediction, error) {
	comm, function, err := find(flame.Stacks, comm, function)
	if err != nil {
		return Prediction{}, err
	}
	var ofFunction, ofProgram float64
	for _, s := range flame.Stacks {
		if s.Comm != comm {
			continue
		}
		ofProgram += s.EnergyJ
		if slices.Contains(s.Frames, function) { // once per stack, even if it calls itself
			ofFunction += s.EnergyJ
		}
	}
	saved := ofFunction * (percent / 100)
	change := func(now float64) Change { return Change{Now: now, Then: now - saved} }
	return Prediction{
		Note: Note, Comm: comm, Function: function, Percent: percent, SavedJ: saved,
		Seconds:   flame.Window.To.Sub(flame.Window.From).Seconds(),
		FunctionJ: change(ofFunction), ProgramJ: change(ofProgram), PackageJ: change(flame.Window.PackageJ),
	}, nil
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
