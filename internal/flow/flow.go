// Package flow follows the energy through every program: to its requests, to the program's
// own functions, and to the code that burned it (S47). The dashboard draws exactly this
// tree. It only needs the stacks of /api/v1/flame.
package flow

import (
	"cmp"
	"maps"
	"slices"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/endpoint"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

// Kinds of steps.
const (
	Request  = "request"  // Name is the handler
	Outside  = "outside"  // all work of a server that no request asked for
	Function = "function" // one of the program's own functions
	Other    = "other"    // work without own code, such as Go's garbage collector (owner.Kind)
)

// Small is the share of all energy that a step must have to be listed. In the dashboard's
// picture, anything below it would be less than 3 pixels high.
const Small = 0.005

// Build follows the energy of all stacks. The finder tells requests from the rest, as in
// /api/v1/endpoints. A step that is too small is only counted in More.
func Build(stacks []api.Stack, requests endpoint.Finder) []api.FlowProgram {
	type key struct{ comm, service string }
	programs := map[key][]api.Stack{}
	all := 0.0
	for _, s := range stacks {
		k := key{s.Comm, s.Service}
		programs[k] = append(programs[k], s)
		all += s.EnergyJ
	}
	out := []api.FlowProgram{}
	for k, stacks := range programs {
		root := follow(stacks, requests)
		p := api.FlowProgram{Comm: k.comm, Service: k.service, EnergyJ: root.joules, PIDs: []uint32{}}
		for _, s := range stacks {
			if !slices.Contains(p.PIDs, s.PID) {
				p.PIDs = append(p.PIDs, s.PID)
			}
		}
		slices.Sort(p.PIDs)
		listed := root.list(Small * all)
		p.Steps, p.More = listed.Steps, listed.More
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b api.FlowProgram) int {
		return cmp.Or(cmp.Compare(b.EnergyJ, a.EnergyJ), cmp.Compare(a.Comm, b.Comm), cmp.Compare(a.Service, b.Service))
	})
	return out
}

// step is one stop on the way, while the stacks are added up.
type step struct {
	name, kind string
	startedBy  string
	joules     float64
	steps      map[string]*step
	burned     map[string]float64 // by function
}

// next is the step after s with this key; two names of one method have the same key.
func (s *step) next(key, name, kind string, joules float64) *step {
	n := s.steps[key]
	if n == nil {
		n = &step{name: name, kind: kind, steps: map[string]*step{}, burned: map[string]float64{}}
		s.steps[key] = n
	}
	if len(name) < len(n.name) { // the method itself, not Go's wrapper around it
		n.name = name
	}
	n.joules += joules
	return n
}

// follow adds up the stacks of one program.
func follow(stacks []api.Stack, requests endpoint.Finder) *step {
	program := owner.Learn(stacks)
	server := slices.ContainsFunc(stacks, func(s api.Stack) bool {
		_, ok := requests.Handler(s.Frames)
		return ok
	})
	root := &step{steps: map[string]*step{}}
	for _, s := range stacks {
		if len(s.Frames) == 0 {
			continue
		}
		root.joules += s.EnergyJ
		at, frames, startedBy := root, s.Frames, ""
		if handler, ok := requests.Handler(frames); ok {
			at = root.next(endpoint.Method(handler), handler, Request, s.EnergyJ)
			frames = below(frames, handler)
		} else if server {
			at = root.next(Outside, Outside, Outside, s.EnergyJ)
			frames, startedBy = background(program, frames)
		}
		start, seen := at, map[string]bool{}
		for _, f := range frames {
			name := owner.WrittenIn(f)
			if program.Own(name) && !seen[name] { // a function that calls itself is one step
				seen[name] = true
				at = at.next(name, name, Function, s.EnergyJ)
			}
		}
		switch {
		case at == start && start.kind != Request:
			kind := work(program, s.Frames)
			at = at.next(kind, kind, Other, s.EnergyJ)
		case startedBy != "":
			start.steps[owner.WrittenIn(frames[0])].startedBy = startedBy
		}
		at.burned[s.Frames[len(s.Frames)-1]] += s.EnergyJ
	}
	return root
}

// below returns the frames that the handler called.
func below(frames []string, handler string) []string {
	for i, f := range slices.Backward(frames) {
		if endpoint.Method(owner.WrittenIn(f)) == endpoint.Method(handler) {
			return frames[i+1:]
		}
	}
	return frames
}

// background returns the frames from the program's own function on that a goroutine runs
// outside every request, and the function that handed it the work. It goes by the rules of
// package ghost, so both list the same work. There are no frames if it is not own work.
func background(p owner.Program, frames []string) (from []string, startedBy string) {
	if slices.ContainsFunc(frames, endpoint.Serving) {
		return nil, ""
	}
	function, startedBy, own := p.Background(frames)
	if !own {
		return nil, ""
	}
	at := slices.IndexFunc(frames, func(f string) bool { return owner.WrittenIn(f) == function })
	return frames[at:], startedBy
}

// work says what a stack without own code is for.
func work(p owner.Program, frames []string) string {
	if slices.ContainsFunc(frames, endpoint.Serving) {
		return owner.HTTP
	}
	function, _, _ := p.Of(frames)
	return owner.Kind(function)
}

// list turns the step into its form for the API.
func (s *step) list(least float64) api.FlowStep {
	out := api.FlowStep{Name: s.name, Kind: s.kind, StartedBy: s.startedBy, EnergyJ: s.joules, Steps: []api.FlowStep{}, Burned: []api.Burned{}}
	for _, n := range s.steps {
		if n.joules < least {
			out.More++
			continue
		}
		out.Steps = append(out.Steps, n.list(least))
	}
	for _, f := range slices.Sorted(maps.Keys(s.burned)) {
		if s.burned[f] < least {
			out.More++
			continue
		}
		out.Burned = append(out.Burned, api.Burned{Function: f, EnergyJ: s.burned[f]})
	}
	slices.SortFunc(out.Steps, func(a, b api.FlowStep) int {
		return cmp.Or(cmp.Compare(b.EnergyJ, a.EnergyJ), cmp.Compare(a.Name, b.Name))
	})
	slices.SortStableFunc(out.Burned, func(a, b api.Burned) int { return cmp.Compare(b.EnergyJ, a.EnergyJ) })
	return out
}
