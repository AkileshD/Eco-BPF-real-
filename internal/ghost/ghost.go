// Package ghost looks for energy that never reaches a user ("ghost joules", S22): what a
// server spends outside every request. Go's garbage collector and HTTP handling are part
// of that and belong there. What is left is the program's own background work.
//
// Background work is only a candidate. A stack does not show whether somebody needs the
// result: refreshing a cache looks the same as checking a password three times too often.
// The proof is a run without it (ecobpf compare, or a race in the Staff Room).
package ghost

import (
	"cmp"
	"slices"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/endpoint"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

// Status stands on every candidate.
const Status = "estimate; candidate, not proven"

// Own is the part of the energy outside requests that the candidates add up to.
const Own = "its own background work"

// Program is where one program's energy went. RequestsJ and the parts outside requests
// add up to EnergyJ.
type Program struct {
	Comm       string      `json:"comm"`
	EnergyJ    float64     `json:"energy_j"`
	RequestsJ  float64     `json:"requests_j"`
	Outside    []Part      `json:"outside"`
	Candidates []Candidate `json:"candidates"`
}

// Part is the energy of one kind of work outside requests.
type Part struct {
	Kind    string  `json:"kind"`
	EnergyJ float64 `json:"energy_j"`
}

// Candidate is a function of the program's own code that worked outside every request.
type Candidate struct {
	Function  string  `json:"function"`
	StartedBy string  `json:"started_by"` // the function that handed it the work, or ""
	EnergyJ   float64 `json:"energy_j"`   // with everything it called
	Status    string  `json:"status"`
}

// serving reports whether a function is net/http's loop over new connections or over the
// requests of one. What runs in there outside a handler, such as picking a certificate,
// is still part of answering somebody.
func serving(function string) bool {
	return function == "net/http.(*Server).Serve" || function == "net/http.(*conn).serve"
}

// Find splits the energy of every program in the stacks. The finder tells requests from
// the rest, as in /api/v1/endpoints: the energy outside requests is that answer's other_j.
func Find(stacks []api.Stack, requests endpoint.Finder) []Program {
	byComm := map[string]*Program{}
	parts := map[[2]string]float64{}      // program, kind
	candidates := map[[3]string]float64{} // program, function, started by
	programs := owner.LearnAll(stacks)
	for _, s := range stacks {
		p := byComm[s.Comm]
		if p == nil {
			p = &Program{Comm: s.Comm, Outside: []Part{}, Candidates: []Candidate{}}
			byComm[s.Comm] = p
		}
		p.EnergyJ += s.EnergyJ
		if _, ok := requests.Handler(s.Frames); ok {
			p.RequestsJ += s.EnergyJ
			continue
		}
		if slices.ContainsFunc(s.Frames, serving) {
			parts[[2]string{s.Comm, owner.HTTP}] += s.EnergyJ
			continue
		}
		if function, startedBy, own := programs[s.Comm].Background(s.Frames); own {
			parts[[2]string{s.Comm, Own}] += s.EnergyJ
			candidates[[3]string{s.Comm, function, startedBy}] += s.EnergyJ
			continue
		}
		function, _, _ := programs[s.Comm].Of(s.Frames)
		parts[[2]string{s.Comm, owner.Kind(function)}] += s.EnergyJ
	}

	for k, j := range parts {
		p := byComm[k[0]]
		p.Outside = append(p.Outside, Part{Kind: k[1], EnergyJ: j})
	}
	for k, j := range candidates {
		p := byComm[k[0]]
		p.Candidates = append(p.Candidates, Candidate{Function: k[1], StartedBy: k[2], EnergyJ: j, Status: Status})
	}
	var out []Program
	for _, p := range byComm {
		slices.SortFunc(p.Outside, func(a, b Part) int {
			return cmp.Or(cmp.Compare(b.EnergyJ, a.EnergyJ), cmp.Compare(a.Kind, b.Kind))
		})
		slices.SortFunc(p.Candidates, func(a, b Candidate) int {
			return cmp.Or(cmp.Compare(b.EnergyJ, a.EnergyJ), cmp.Compare(a.Function, b.Function), cmp.Compare(a.StartedBy, b.StartedBy))
		})
		out = append(out, *p)
	}
	slices.SortFunc(out, func(a, b Program) int {
		return cmp.Or(cmp.Compare(b.EnergyJ, a.EnergyJ), cmp.Compare(a.Comm, b.Comm))
	})
	return out
}
