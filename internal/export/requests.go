package export

import (
	"cmp"
	"math"
	"slices"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
	"github.com/AkileshD/Eco-BPF-real-/internal/gohttp"
)

// requestsOf gives each request of an interval its energy. One that began without getting a
// sample has none, and still counts as a request.
func requestsOf(requests []gohttp.Request, report attrib.Report) []Request {
	if requests == nil {
		return nil
	}
	type key struct{ pid, tag uint32 }
	of := make(map[key]attrib.RequestEnergy, len(report.Requests))
	for _, e := range report.Requests {
		of[key{e.TGID, e.Tag}] = e
	}
	moments := map[key][]Moment{}
	for _, m := range report.Moments {
		k := key{m.TGID, m.Tag}
		moments[k] = append(moments[k], Moment{Step: m.Step, Frames: m.Frames, EnergyJ: m.EnergyUJ / 1e6, Basis: m.Basis.In(1e-6)})
	}
	out := make([]Request, 0, len(requests))
	for _, r := range requests {
		k := key{r.TGID, r.Tag}
		e := of[k]
		out = append(out, Request{Request: r, EnergyJ: e.EnergyUJ / 1e6, Basis: e.Basis.In(1e-6), Moments: moments[k]})
	}
	return out
}

// page is what makes requests to a server the same kind of request.
type page struct{ method, host, path string }

// Requests sums joules per page of each web server over the window, by energy descending;
// n > 0 keeps the first n pages of each. With bySite, all pages of a host are one.
//
// A server's own energy is that of its process. What none of its requests used is rest_j:
// garbage collection, connections that wait for a request, and work that goes on in the
// background after the answer.
func Requests(ivs []Interval, span Span, f api.Filter, n int, bySite bool) api.RequestsResponse {
	var sel []Interval
	for _, iv := range Select(ivs, span) {
		if iv.Requests != nil { // the agent ran with -requests then
			sel = append(sel, iv)
		}
	}
	resp := api.RequestsResponse{Window: windowOf(sel, span, f), Servers: []api.ServerEnergy{}}
	type sum struct {
		requests uint64
		energyJ  float64
		basis    chance.Basis
	}
	type server struct {
		sum
		who    api.ProcessEnergy
		pages  map[page]*sum
		otherJ float64 // of requests that were too many to tell apart
	}
	servers := map[uint32]*server{}
	for _, iv := range sel {
		for _, r := range iv.Requests {
			if r.Count == 0 && r.EnergyJ == 0 && r.Basis.Samples == 0 {
				continue // nothing of it is in this interval, only work beside it (Moments)
			}
			s, ok := servers[r.TGID]
			if !ok {
				s = &server{pages: map[page]*sum{}}
				servers[r.TGID] = s
			}
			s.requests += r.Count
			if r.Other {
				s.otherJ += r.EnergyJ
				continue
			}
			k := page{r.Method, r.Host, r.Path}
			if bySite {
				k = page{host: r.Host}
			}
			p, ok := s.pages[k]
			if !ok {
				p = &sum{}
				s.pages[k] = p
			}
			p.requests += r.Count
			p.energyJ += r.EnergyJ
			p.basis.Add(r.Basis)
		}
	}
	for _, iv := range sel {
		for i, p := range iv.Processes {
			if s, ok := servers[p.PID]; ok {
				s.who = p
				s.energyJ += p.EnergyJ
				s.basis.Add(iv.ProcessesBasis[i])
			}
		}
	}

	for _, s := range servers {
		if s.energyJ == 0 || !keep(f, s.who) { // without a sample, nothing is known about it
			continue
		}
		out := api.ServerEnergy{PID: s.who.PID, Comm: s.who.Comm, Service: s.who.Service,
			EnergyJ: s.energyJ, Samples: s.basis.Samples, MarginJ: resp.Window.Margin(s.energyJ, s.basis),
			Requests: s.requests, Count: len(s.pages), Pages: make([]api.PageEnergy, 0, len(s.pages)), MoreJ: s.otherJ}
		restJ := s.energyJ - s.otherJ
		for k, p := range s.pages {
			restJ -= p.energyJ
			out.Pages = append(out.Pages, api.PageEnergy{Method: k.method, Host: k.host, Path: k.path, Requests: p.requests,
				EnergyJ: p.energyJ, Pct: 100 * p.energyJ / s.energyJ, Samples: p.basis.Samples, MarginJ: resp.Window.Margin(p.energyJ, p.basis)})
		}
		out.RestJ = math.Max(0, restJ) // not -1e-17
		slices.SortFunc(out.Pages, func(a, b api.PageEnergy) int {
			return cmp.Or(cmp.Compare(b.EnergyJ, a.EnergyJ), cmp.Compare(b.Requests, a.Requests),
				cmp.Compare(a.Host, b.Host), cmp.Compare(a.Path, b.Path), cmp.Compare(a.Method, b.Method))
		})
		if n > 0 && len(out.Pages) > n {
			for _, p := range out.Pages[n:] {
				out.MoreJ += p.EnergyJ
			}
			out.Pages = out.Pages[:n]
		}
		resp.Servers = append(resp.Servers, out)
	}
	slices.SortFunc(resp.Servers, func(a, b api.ServerEnergy) int {
		return cmp.Or(cmp.Compare(b.EnergyJ, a.EnergyJ), cmp.Compare(a.PID, b.PID))
	})
	return resp
}
