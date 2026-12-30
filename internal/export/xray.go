package export

import (
	"cmp"
	"slices"
	"strings"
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
	who := map[uint32]api.ProcessEnergy{}
	for _, iv := range sel {
		for _, p := range iv.Processes {
			who[p.PID] = p
		}
	}

	type sum struct {
		requests                 uint64
		before, after, meanwhile phase
	}
	pages := map[pageOf]*sum{}
	at := func(k pageOf) *sum {
		if pages[k] == nil {
			pages[k] = &sum{}
		}
		return pages[k]
	}
	names := reader{who: who, programs: owner.LearnAll(Flame(ivs, span, f).Stacks), stacks: map[stackOf]*told{}}
	callers := names.callers(sel)
	for _, iv := range sel {
		for _, r := range iv.Requests {
			if r.Other {
				continue
			}
			k := pageOf{r.TGID, page{r.Method, r.Host, r.Path}}
			at(k).requests += r.Count
			for _, m := range r.Moments {
				t, ph := names.read(r.TGID, m), &at(k).before
				if m.Step.Answered() {
					ph = &at(k).after
				}
				if by := callers[functionOf{r.TGID, t.starter}]; by != nobody && by != k {
					ph = &at(by).meanwhile
				}
				ph.add(m, t.work)
			}
		}
	}
	for k, s := range pages {
		p := who[k.pid]
		if s.requests == 0 || !keep(f, p) || !want.matches(k.page) { // without a request, there is no average
			continue
		}
		s.meanwhile.steps = nil // they count from another page's request
		resp.Pages = append(resp.Pages, api.Xray{PID: k.pid, Comm: p.Comm, Service: p.Service, Method: k.method, Host: k.host, Path: k.path,
			Requests: s.requests, Before: s.before.finish(resp.Window), After: s.after.finish(resp.Window), Meanwhile: s.meanwhile.finish(resp.Window)})
	}
	energy := func(x api.Xray) float64 { return x.Before.EnergyJ + x.After.EnergyJ + x.Meanwhile.EnergyJ }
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

// pageOf, functionOf and stackOf are something of one server.
type (
	pageOf struct {
		pid uint32
		page
	}
	functionOf struct {
		pid  uint32
		name string
	}
	stackOf struct {
		pid    uint32
		beside bool
		frames string
	}
)

var nobody pageOf

// reader says what the names in a stack mean. The same stacks come again and again, so it
// remembers them.
type reader struct {
	who      map[uint32]api.ProcessEnergy
	programs map[string]owner.Program
	stacks   map[stackOf]*told
}

type told struct {
	work    api.XrayWork // whose work it is, without any numbers
	starter string       // the function that started this goroutine, if the names show it
	runs    []string     // on the goroutine that answers: every function on the stack
}

func (r reader) read(pid uint32, m Moment) *told {
	k := stackOf{pid, m.Step.Beside(), strings.Join(m.Frames, "\n")}
	if t, ok := r.stacks[k]; ok {
		return t
	}
	t, program := &told{}, r.programs[r.who[pid].Comm]
	r.stacks[k] = t
	name, _, own := program.Of(m.Frames)
	if !own {
		name = owner.Kind(name)
	}
	if !k.beside {
		t.work = api.XrayWork{Kind: workRequest, Name: name}
		for _, f := range m.Frames {
			t.runs = append(t.runs, owner.WrittenIn(f))
		}
		return t
	}
	t.work = api.XrayWork{Kind: workOther, Name: name}
	if function, startedBy, own := program.Background(m.Frames); own {
		t.work, t.starter = api.XrayWork{Kind: workFunction, Name: function, StartedBy: startedBy}, program.Starter(m.Frames)
	}
	return t
}

// callers finds out which page runs a function itself, on the goroutine that answers. If it is
// only this one, then what the function starts is for this page, whatever request was the last
// one. A function that several pages run has nobody.
func (r reader) callers(ivs []Interval) map[functionOf]pageOf {
	type pair struct {
		*told
		pageOf
	}
	seen, out := map[pair]bool{}, map[functionOf]pageOf{}
	for _, iv := range ivs {
		for _, req := range iv.Requests {
			k := pageOf{req.TGID, page{req.Method, req.Host, req.Path}} // pages that are too many to tell apart are one
			for _, m := range req.Moments {
				t := r.read(req.TGID, m)
				if seen[pair{t, k}] {
					continue
				}
				seen[pair{t, k}] = true
				for _, name := range t.runs {
					f := functionOf{req.TGID, name}
					if by, ok := out[f]; !ok {
						out[f] = k
					} else if by != k {
						out[f] = nobody
					}
				}
			}
		}
	}
	return out
}

// phase collects what is known about the time before the answer, after it, or neither.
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

func (p *phase) add(m Moment, work api.XrayWork) {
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

	if p.work == nil {
		p.work = map[api.XrayWork]*workSum{}
	}
	w, ok := p.work[work]
	if !ok {
		w = &workSum{}
		p.work[work] = w
	}
	w.energyJ += m.EnergyJ
	w.basis.Add(m.Basis)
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
