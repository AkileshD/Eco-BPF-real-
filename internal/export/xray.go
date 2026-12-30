package export

import (
	"cmp"
	"slices"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

// The kinds of work in an api.XrayPhase.
const (
	workRequest  = "request"
	workFunction = "function"
	workOther    = "other"
)

// Xray says when the requests for a page use their energy: before their answer or after it, step
// by step, and in which work. It has a row for every page of every server that matches want, by
// energy descending; n > 0 keeps the first n.
func Xray(ivs []Interval, span Span, f api.Filter, want page, n int) api.XrayResponse {
	sel := Select(ivs, span)
	resp := api.XrayResponse{Window: windowOf(sel, span, f), Pages: []api.Xray{}}
	programs := owner.LearnAll(Flame(ivs, span, f).Stacks)

	type key struct {
		pid uint32
		page
	}
	type sum struct {
		requests      uint64
		before, after phase
	}
	pages := map[key]*sum{}
	who := map[uint32]api.ProcessEnergy{}
	for _, iv := range sel {
		for _, p := range iv.Processes {
			who[p.PID] = p
		}
	}
	for _, iv := range sel {
		for _, r := range iv.Requests {
			p := page{r.Method, r.Host, r.Path}
			if r.Other || !want.matches(p) {
				continue
			}
			k := key{r.TGID, p}
			s, ok := pages[k]
			if !ok {
				s = &sum{}
				pages[k] = s
			}
			s.requests += r.Count
			for _, m := range r.Moments {
				ph := &s.before
				if m.Step.Answered() {
					ph = &s.after
				}
				ph.add(m, programs[who[r.TGID].Comm])
			}
		}
	}
	for k, s := range pages {
		p := who[k.pid]
		if s.requests == 0 || !keep(f, p) { // without a request, there is no average
			continue
		}
		resp.Pages = append(resp.Pages, api.Xray{PID: k.pid, Comm: p.Comm, Service: p.Service, Method: k.method, Host: k.host, Path: k.path,
			Requests: s.requests, Before: s.before.finish(resp.Window), After: s.after.finish(resp.Window)})
	}
	energy := func(x api.Xray) float64 { return x.Before.EnergyJ + x.After.EnergyJ }
	slices.SortFunc(resp.Pages, func(a, b api.Xray) int {
		return cmp.Or(cmp.Compare(energy(b), energy(a)), cmp.Compare(a.PID, b.PID),
			cmp.Compare(a.Host, b.Host), cmp.Compare(a.Path, b.Path), cmp.Compare(a.Method, b.Method))
	})
	resp.Count = len(resp.Pages)
	if n > 0 && len(resp.Pages) > n {
		resp.Pages = resp.Pages[:n]
	}
	return resp
}

// matches says whether a page is one that p asks for. What is empty in p can be anything.
func (p page) matches(x page) bool {
	return (p.method == "" || p.method == x.method) && (p.host == "" || p.host == x.host) && (p.path == "" || p.path == x.path)
}

// phase collects what is known about the time before the answer, or after it.
type phase struct {
	energyJ float64
	basis   chance.Basis
	steps   []api.XrayStep // the first one is step 1
	work    map[api.XrayWork]*workSum
}

type workSum struct {
	energyJ float64
	basis   chance.Basis
}

func (p *phase) add(m Moment, program owner.Program) {
	p.energyJ += m.EnergyJ
	p.basis.Add(m.Basis)

	for len(p.steps) < m.Step.Number() {
		from, to := attrib.StepTime(len(p.steps) + 1)
		p.steps = append(p.steps, api.XrayStep{FromMS: milliseconds(from), ToMS: milliseconds(to)})
	}
	step := &p.steps[m.Step.Number()-1]
	step.Samples += m.Basis.Samples
	if m.Step.Beside() {
		step.BesideJ += m.EnergyJ
	} else {
		step.RequestJ += m.EnergyJ
	}

	k := workOf(m, program)
	if p.work == nil {
		p.work = map[api.XrayWork]*workSum{}
	}
	w, ok := p.work[k]
	if !ok {
		w = &workSum{}
		p.work[k] = w
	}
	w.energyJ += m.EnergyJ
	w.basis.Add(m.Basis)
}

// workOf names the work of a sample, without any numbers.
func workOf(m Moment, program owner.Program) api.XrayWork {
	if !m.Step.Beside() {
		return api.XrayWork{Kind: workRequest}
	}
	if function, startedBy, own := program.Background(m.Frames); own {
		return api.XrayWork{Kind: workFunction, Name: function, StartedBy: startedBy}
	}
	function, _, _ := program.Of(m.Frames)
	return api.XrayWork{Kind: workOther, Name: owner.Kind(function)}
}

func (p *phase) finish(w api.Window) api.XrayPhase {
	out := api.XrayPhase{EnergyJ: p.energyJ, Samples: p.basis.Samples, MarginJ: w.Margin(p.energyJ, p.basis), Steps: p.steps, Work: []api.XrayWork{}}
	if out.Steps == nil {
		out.Steps = []api.XrayStep{}
	}
	for k, s := range p.work {
		k.EnergyJ, k.Samples, k.MarginJ = s.energyJ, s.basis.Samples, w.Margin(s.energyJ, s.basis)
		out.Work = append(out.Work, k)
	}
	slices.SortFunc(out.Work, func(a, b api.XrayWork) int {
		return cmp.Or(cmp.Compare(b.EnergyJ, a.EnergyJ), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name), cmp.Compare(a.StartedBy, b.StartedBy))
	})
	return out
}

func milliseconds(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
