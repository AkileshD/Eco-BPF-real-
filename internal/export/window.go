package export

import (
	"cmp"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
	"github.com/AkileshD/Eco-BPF-real-/internal/endpoint"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/flow"
	"github.com/AkileshD/Eco-BPF-real-/internal/gohttp"
	"github.com/AkileshD/Eco-BPF-real-/internal/service"
)

// Interval is one attributed interval as the ring buffer keeps it: the /intervals
// summary plus every function and folded stack (unfiltered, in joules), so any window
// and filter can be summed later. What is known about a process is in Processes only.
type Interval struct {
	api.Interval
	Start    time.Time
	clockSet time.Duration // see Meta
	Funcs    []Func
	Stacks   []Stack

	Requests []Request // which page a web server's energy was for; nil if nobody looked

	Basis          chance.Basis   // of all energy that was split
	ProcessesBasis []chance.Basis // of each of Processes, in the same order
}

// Func is one function of one process in one interval.
type Func struct {
	PID           uint32
	Name, Module  string
	SelfJ, TotalJ float64
	// SelfWeight, TotalWeight are the sample weights (cycles, or ns on cpu-clock).
	SelfWeight, TotalWeight uint64
	SelfBasis, TotalBasis   chance.Basis
}

// Stack is one folded stack of one process in one interval.
type Stack struct {
	PID     uint32
	Frames  []string // root first
	EnergyJ float64
	Basis   chance.Basis
}

// Request is one kind of request to one web server in one interval.
type Request struct {
	gohttp.Request
	EnergyJ float64
	Basis   chance.Basis
	Moments []Moment // when it was used, and what ran beside it; only with serve -xray
}

// Moment is the energy of one stack at one time of a kind of request.
type Moment struct {
	Step    attrib.Step
	Frames  []string // root first
	EnergyJ float64
	Basis   chance.Basis
}

// byPID returns the interval's processes by PID.
func (iv *Interval) byPID() map[uint32]api.ProcessEnergy {
	m := make(map[uint32]api.ProcessEnergy, len(iv.Processes))
	for _, p := range iv.Processes {
		m[p.PID] = p
	}
	return m
}

// Meta is what the collector knows about an interval besides energy.Compute's result.
type Meta struct {
	Seq       uint64
	End       time.Time
	Dt        time.Duration
	Event     string
	Source    string
	CPUs      int
	IdleWatts float64
	Health    api.Health
	Services  service.Namer           // says which service a cgroup is; may be nil
	File      func(pid uint32) string // says which file a process runs; may be nil
	Requests  []gohttp.Request        // what the samples' tags mean; nil if nobody looked
	// ClockSet is how far the clock has been set since the agent started (rapl.Reading). What
	// was kept with another value gets the time it would have now.
	ClockSet time.Duration
}

// NewInterval builds the kept form of one interval. res must come from
// energy.Compute with zero Options (no filter, no row cut), so every function is kept.
func NewInterval(m Meta, res energy.Result) Interval {
	// Round takes away the clock that Go keeps besides the time. That one stands still while the
	// computer sleeps, so the last 10 seconds would begin before the sleep.
	start, end := m.End.Add(-m.Dt).Round(0), m.End.Round(0)
	iv := Interval{
		Interval: api.Interval{
			Seq: m.Seq, Time: end, IntervalMS: m.Dt.Milliseconds(),
			Event: m.Event, Source: m.Source, CPUs: m.CPUs, IdleWatts: m.IdleWatts, Health: m.Health,
			PackageJ: res.PackageJ, IdleJ: res.IdleJ, ActiveJ: res.ActiveJ, UnattributedJ: res.UnattributedJ,
			IdleExceedsPackage: res.IdleExceedsPackage,
			InvariantErrUJ:     res.InvariantErrUJ, InvariantOK: res.InvariantOK,
			Functions: res.Functions,
			Processes: make([]api.ProcessEnergy, 0, len(res.Processes)),
		},
		Start:    start,
		clockSet: m.ClockSet,
		Funcs:    make([]Func, 0, len(res.Rows)),
		Stacks:   make([]Stack, 0, len(res.Report.Stacks)),
		Basis:    res.Report.Basis.In(1e-6), // the report is in µJ
	}
	for _, p := range res.Processes {
		pe := api.ProcessEnergy{PID: p.PID, Comm: p.Comm, Service: api.Service(m.Services.Of(p.CgroupID)), EnergyJ: p.EnergyJ}
		if res.ShownJ > 0 {
			pe.Pct = 100 * p.EnergyJ / res.ShownJ
		}
		iv.Processes = append(iv.Processes, pe)
	}
	for _, p := range res.Report.Processes { // without a filter, they are those of res.Processes
		iv.ProcessesBasis = append(iv.ProcessesBasis, p.Basis.In(1e-6))
	}
	for i, r := range res.Rows {
		f := res.Report.Functions[i] // the same one
		iv.Funcs = append(iv.Funcs, Func{PID: r.PID, Name: r.Function, Module: r.Module, SelfJ: r.SelfJ, TotalJ: r.TotalJ,
			SelfWeight: r.SelfWeight, TotalWeight: r.TotalWeight, SelfBasis: f.SelfBasis.In(1e-6), TotalBasis: f.TotalBasis.In(1e-6)})
	}
	for _, s := range res.Report.Stacks {
		iv.Stacks = append(iv.Stacks, Stack{PID: s.TGID, Frames: s.Frames, EnergyJ: s.EnergyUJ / 1e6, Basis: s.Basis.In(1e-6)})
	}
	iv.Requests = requestsOf(m.Requests, res.Report)
	return iv
}

// Span is the time a request asks about: the last Window, or From..To if they are set.
type Span struct {
	Window   time.Duration
	From, To time.Time
}

// Last is the span that ends with the newest interval.
func Last(window time.Duration) Span { return Span{Window: window} }

// Select returns the intervals of a span, out of ivs (oldest first, as Ring.Snapshot
// gives them). An interval belongs to the span its midpoint lies in. That makes a 10 s
// window hold ten 1 s intervals even when interval lengths jitter.
func Select(ivs []Interval, span Span) []Interval {
	if len(ivs) == 0 {
		return nil
	}
	from, to := span.From, span.To
	if to.IsZero() {
		to = ivs[len(ivs)-1].Time
		from = to.Add(-span.Window)
	}
	end := len(ivs)
	for end > 0 && midpoint(ivs[end-1].Start, ivs[end-1].Time).After(to) {
		end--
	}
	first := end
	for first > 0 && midpoint(ivs[first-1].Start, ivs[first-1].Time).After(from) {
		first--
	}
	return ivs[first:end]
}

func midpoint(start, end time.Time) time.Time { return start.Add(end.Sub(start) / 2) }

// keep reports whether a process passes the filter.
func keep(f api.Filter, p api.ProcessEnergy) bool {
	return (f.PID == 0 || p.PID == f.PID) && (f.Comm == "" || p.Comm == f.Comm) && (f.Service == "" || p.Service.Name == f.Service)
}

// windowOf sums the window header over sel (already Select-ed). The invariant is
// checked over all functions, whatever the filter.
func windowOf(sel []Interval, span Span, f api.Filter) api.Window {
	w := api.Window{Seconds: span.Window.Seconds(), Intervals: len(sel), Filter: f}
	if !span.To.IsZero() {
		w.Seconds = span.To.Sub(span.From).Seconds()
	}
	if len(sel) == 0 {
		w.InvariantOK = true
		return w
	}
	w.FirstSeq, w.LastSeq = sel[0].Seq, sel[len(sel)-1].Seq
	w.From, w.To = sel[0].Start, sel[len(sel)-1].Time
	var selfs []float64
	counted := true
	for _, iv := range sel {
		w.CoveredS += iv.Time.Sub(iv.Start).Seconds()
		w.Basis.Add(iv.Basis)
		counted = counted && (iv.Basis.Samples > 0 || iv.ActiveJ <= iv.UnattributedJ)
		w.PackageJ += iv.PackageJ
		w.IdleJ += iv.IdleJ
		w.ActiveJ += iv.ActiveJ
		w.UnattributedJ += iv.UnattributedJ
		for _, p := range iv.Processes {
			if keep(f, p) {
				w.ShownJ += p.EnergyJ
			}
		}
		for _, fn := range iv.Funcs {
			selfs = append(selfs, fn.SelfJ)
		}
	}
	if !counted {
		w.Basis = chance.Basis{} // a part was saved before S48: then there is no ±
	}
	errJ, ok := invariant(selfs, w.UnattributedJ, w.ActiveJ)
	w.InvariantErrUJ, w.InvariantOK = errJ*1e6, ok
	return w
}

// invariant checks Σ selfs + unattributed = active within 1e-9 relative (at least
// 1e-12 J, so float noise at active = 0 passes), summing the smallest first. It
// returns the difference in joules.
func invariant(selfs []float64, unattributedJ, activeJ float64) (diffJ float64, ok bool) {
	sort.Float64s(selfs)
	sum := unattributedJ
	for _, s := range selfs {
		sum += s
	}
	diffJ = sum - activeJ
	return diffJ, math.Abs(diffJ) <= math.Max(1e-9*activeJ, 1e-12) && !math.IsNaN(diffJ)
}

// Pick says which rows Functions and Curves make.
type Pick struct {
	api.Filter
	ByProgram bool     // one row for all processes of a program, not one for each
	Names     []string // only the functions with these names; none = all
}

// rowKey says which row of Functions a function belongs to.
type rowKey struct {
	pid                 uint32
	comm, service, name string
}

func (p Pick) key(who api.ProcessEnergy, function string) rowKey {
	if p.ByProgram {
		return rowKey{comm: who.Comm, service: who.Service.Name, name: function}
	}
	return rowKey{pid: who.PID, name: function}
}

// Functions sums self and total joules per process and function, or per program and function,
// over the window and returns them by self, then total, descending; n > 0 keeps the first n
// rows.
// Percentages are of the window's shown energy. Comm, service and module are the newest seen.
func Functions(ivs []Interval, span Span, pick Pick, n int) api.FunctionsResponse {
	sel := Select(ivs, span)
	resp := api.FunctionsResponse{Window: windowOf(sel, span, pick.Filter), Functions: []api.Function{}}
	idx := map[rowKey]int{}
	var pids []map[uint32]bool     // with ByProgram: the processes of each of resp.Functions
	var self, total []chance.Basis // of each of resp.Functions
	for _, iv := range sel {
		procs := iv.byPID()
		for _, fn := range iv.Funcs {
			p := procs[fn.PID]
			if !keep(pick.Filter, p) || len(pick.Names) > 0 && !slices.Contains(pick.Names, fn.Name) {
				continue
			}
			k := pick.key(p, fn.Name)
			i, ok := idx[k]
			if !ok {
				i = len(resp.Functions)
				idx[k] = i
				resp.Functions = append(resp.Functions, api.Function{Function: fn.Name, PID: fn.PID})
				self, total = append(self, chance.Basis{}), append(total, chance.Basis{})
				pids = append(pids, map[uint32]bool{})
			}
			if pick.ByProgram {
				pids[i][fn.PID] = true
			}
			self[i].Add(fn.SelfBasis)
			total[i].Add(fn.TotalBasis)
			r := &resp.Functions[i]
			r.SelfJ += fn.SelfJ
			r.TotalJ += fn.TotalJ
			r.SelfWeight = addSat(r.SelfWeight, fn.SelfWeight)
			r.TotalWeight = addSat(r.TotalWeight, fn.TotalWeight)
			r.Comm, r.Service, r.Module = p.Comm, p.Service, fn.Module
		}
	}
	for i := range resp.Functions {
		r := &resp.Functions[i]
		r.SelfSamples, r.SelfMarginJ = self[i].Samples, resp.Window.Margin(r.SelfJ, self[i])
		r.TotalSamples, r.TotalMarginJ = total[i].Samples, resp.Window.Margin(r.TotalJ, total[i])
		if r.Processes = len(pids[i]); r.Processes > 1 {
			r.PID = 0
		}
	}
	sort.Slice(resp.Functions, func(i, j int) bool {
		a, b := resp.Functions[i], resp.Functions[j]
		if a.SelfJ != b.SelfJ {
			return a.SelfJ > b.SelfJ
		}
		if a.TotalJ != b.TotalJ {
			return a.TotalJ > b.TotalJ
		}
		return cmp.Or(cmp.Compare(a.PID, b.PID), cmp.Compare(a.Comm, b.Comm), cmp.Compare(a.Service.Name, b.Service.Name), cmp.Compare(a.Function, b.Function)) < 0
	})
	resp.Count = len(resp.Functions)
	if n > 0 && len(resp.Functions) > n {
		resp.Functions = resp.Functions[:n]
	}
	shown := resp.Window.ShownJ
	for i := range resp.Functions {
		r := &resp.Functions[i]
		r.Rank = i + 1
		if shown > 0 {
			r.SelfPct, r.TotalPct = 100*r.SelfJ/shown, 100*r.TotalJ/shown
		}
	}
	return resp
}

// Curves adds the power over time to an answer of Functions for the same time and the same
// rows: about points values for the machine and for every function in it.
func Curves(resp *api.FunctionsResponse, ivs []Interval, span Span, pick Pick, points int) {
	rows := make(map[rowKey]*api.Function, len(resp.Functions))
	for i := range resp.Functions {
		r := &resp.Functions[i]
		rows[pick.key(api.ProcessEnergy{PID: r.PID, Comm: r.Comm, Service: r.Service}, r.Function)] = r
	}
	sel := Select(ivs, span)
	c := newCurve(len(sel), points, 2*len(resp.Functions))
	for _, iv := range sel {
		i := c.interval(iv, pick.Filter)
		procs := iv.byPID()
		for _, fn := range iv.Funcs {
			if r := rows[pick.key(procs[fn.PID], fn.Name)]; r != nil && keep(pick.Filter, procs[fn.PID]) {
				c.add(&r.SelfCurve, i, fn.SelfJ)
				c.add(&r.TotalCurve, i, fn.TotalJ)
			}
		}
	}
	for i := range resp.Functions {
		c.watts(&resp.Functions[i].SelfCurve)
		c.watts(&resp.Functions[i].TotalCurve)
	}
	resp.Window.Curve = c.finish()
}

// curve collects joules for the parts of an api.Curve and then turns them into watts.
type curve struct {
	api.Curve
	seconds []float64 // of each part
	size    int       // how many intervals go into one part
	group   int       // of the part being filled
}

// maxValues is how many values all curves of an answer can have together (8 MB). A busy machine
// runs 50,000 functions in five minutes, and nobody looks at a long curve for each of them.
const maxValues = 1 << 20

// newCurve is a curve over n intervals with about points parts, or fewer if there are very many
// curves. There can be one part more, because the first and the last one can be shorter.
func newCurve(n, points, curves int) curve {
	points = min(points, max(1, maxValues/max(1, curves)))
	return curve{size: (n + points - 1) / points}
}

// interval adds the energy of the machine in one interval, and returns the part it belongs to.
func (c *curve) interval(iv Interval, f api.Filter) int {
	i := c.part(int(iv.Seq), iv.Time, iv.Time.Sub(iv.Start).Seconds())
	c.add(&c.Package, i, iv.PackageJ)
	c.add(&c.Idle, i, iv.IdleJ)
	for _, p := range iv.Processes {
		if keep(f, p) {
			c.add(&c.Shown, i, p.EnergyJ)
		}
	}
	return i
}

// part returns the part that the interval with this number belongs to, and adds its time.
// Parts go by the number and not by the position in the window: then a curve that is drawn
// every second moves, but keeps its shape.
func (c *curve) part(number int, end time.Time, seconds float64) int {
	if group := number / c.size; len(c.seconds) == 0 || group != c.group {
		c.group = group
		c.seconds, c.Times = append(c.seconds, 0), append(c.Times, end)
	}
	i := len(c.seconds) - 1
	c.seconds[i] += seconds
	c.Times[i] = end
	return i
}

// add adds joules to one part of a line. Parts without any stay 0.
func (c *curve) add(line *[]float64, part int, joules float64) {
	for len(*line) <= part {
		*line = append(*line, 0)
	}
	(*line)[part] += joules
}

// watts turns the joules of a line into watts and fills it up to the end.
func (c *curve) watts(line *[]float64) {
	for i, s := range c.seconds {
		c.add(line, i, 0)
		if s > 0 {
			(*line)[i] /= s
		}
	}
}

func (c *curve) finish() *api.Curve {
	if c.Times == nil {
		c.Times = []time.Time{}
	}
	for _, line := range []*[]float64{&c.Package, &c.Idle, &c.Shown} {
		if c.watts(line); *line == nil {
			*line = []float64{}
		}
	}
	return &c.Curve
}

// addSat adds two weights, saturating at MaxUint64 like attrib does.
func addSat(a, b uint64) uint64 {
	if s := a + b; s >= a {
		return s
	}
	return math.MaxUint64
}

// Processes sums joules per process over the window, by energy descending; n > 0
// keeps the first n. Percentages are of the window's shown energy.
func Processes(ivs []Interval, span Span, f api.Filter, n int) api.ProcessesResponse {
	sel := Select(ivs, span)
	resp := api.ProcessesResponse{Window: windowOf(sel, span, f), Processes: []api.ProcessEnergy{}}
	idx := map[uint32]int{}
	var bases []chance.Basis // of each of resp.Processes
	for _, iv := range sel {
		for n, p := range iv.Processes {
			if !keep(f, p) {
				continue
			}
			i, ok := idx[p.PID]
			if !ok {
				i = len(resp.Processes)
				idx[p.PID] = i
				resp.Processes = append(resp.Processes, api.ProcessEnergy{PID: p.PID})
				bases = append(bases, chance.Basis{})
			}
			bases[i].Add(iv.ProcessesBasis[n])
			resp.Processes[i].EnergyJ += p.EnergyJ
			resp.Processes[i].Comm, resp.Processes[i].Service = p.Comm, p.Service
		}
	}
	for i := range resp.Processes {
		p := &resp.Processes[i]
		p.Samples, p.MarginJ = bases[i].Samples, resp.Window.Margin(p.EnergyJ, bases[i])
	}
	sort.Slice(resp.Processes, func(i, j int) bool {
		a, b := resp.Processes[i], resp.Processes[j]
		if a.EnergyJ != b.EnergyJ {
			return a.EnergyJ > b.EnergyJ
		}
		return a.PID < b.PID
	})
	resp.Count = len(resp.Processes)
	if n > 0 && len(resp.Processes) > n {
		resp.Processes = resp.Processes[:n]
	}
	for i := range resp.Processes {
		if resp.Window.ShownJ > 0 {
			resp.Processes[i].Pct = 100 * resp.Processes[i].EnergyJ / resp.Window.ShownJ
		}
	}
	return resp
}

// Services sums joules per container, pod and systemd service over the window, by energy
// descending; n > 0 keeps the first n. Its cgroup is the newest seen: a container that is
// made again under the same name gets a new one.
func Services(ivs []Interval, span Span, f api.Filter, n int) api.ServicesResponse {
	sel := Select(ivs, span)
	resp := api.ServicesResponse{Window: windowOf(sel, span, f), Services: []api.ServiceEnergy{}}
	type key struct{ name, kind string }
	idx := map[key]int{}
	var bases []chance.Basis // of each of resp.Services
	for _, iv := range sel {
		for n, p := range iv.Processes {
			if !keep(f, p) {
				continue
			}
			k := key{p.Service.Name, p.Service.Kind}
			i, ok := idx[k]
			if !ok {
				i = len(resp.Services)
				idx[k] = i
				resp.Services = append(resp.Services, api.ServiceEnergy{})
				bases = append(bases, chance.Basis{})
			}
			bases[i].Add(iv.ProcessesBasis[n])
			resp.Services[i].EnergyJ += p.EnergyJ
			resp.Services[i].Service = p.Service
		}
	}
	for i := range resp.Services {
		s := &resp.Services[i]
		s.Samples, s.MarginJ = bases[i].Samples, resp.Window.Margin(s.EnergyJ, bases[i])
	}
	sort.Slice(resp.Services, func(i, j int) bool {
		a, b := resp.Services[i], resp.Services[j]
		if a.EnergyJ != b.EnergyJ {
			return a.EnergyJ > b.EnergyJ
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Kind < b.Kind
	})
	resp.Count = len(resp.Services)
	if n > 0 && len(resp.Services) > n {
		resp.Services = resp.Services[:n]
	}
	for i := range resp.Services {
		resp.Services[i].Rank = i + 1
		if resp.Window.ShownJ > 0 {
			resp.Services[i].Pct = 100 * resp.Services[i].EnergyJ / resp.Window.ShownJ
		}
	}
	return resp
}

// Flame sums joules per folded stack (pid + frames root→leaf) over the window, by
// energy descending. Over all processes Σ energy_j = Σ self = active − unattributed.
func Flame(ivs []Interval, span Span, f api.Filter) api.FlameResponse {
	sel := Select(ivs, span)
	resp := api.FlameResponse{Window: windowOf(sel, span, f), Stacks: []api.Stack{}}
	type key struct {
		pid  uint32
		path string
	}
	idx := map[key]int{}
	for _, iv := range sel {
		procs := iv.byPID()
		for _, s := range iv.Stacks {
			p := procs[s.PID]
			if !keep(f, p) {
				continue
			}
			k := key{s.PID, strings.Join(s.Frames, "\x00")}
			i, ok := idx[k]
			if !ok {
				i = len(resp.Stacks)
				idx[k] = i
				resp.Stacks = append(resp.Stacks, api.Stack{PID: s.PID, Frames: s.Frames})
			}
			resp.Stacks[i].EnergyJ += s.EnergyJ
			resp.Stacks[i].Basis.Add(s.Basis)
			resp.Stacks[i].Comm, resp.Stacks[i].Service = p.Comm, p.Service.Name
		}
	}
	sort.Slice(resp.Stacks, func(i, j int) bool {
		a, b := resp.Stacks[i], resp.Stacks[j]
		if a.EnergyJ != b.EnergyJ {
			return a.EnergyJ > b.EnergyJ
		}
		if a.PID != b.PID {
			return a.PID < b.PID
		}
		return strings.Join(a.Frames, "\x00") < strings.Join(b.Frames, "\x00")
	})
	resp.Count = len(resp.Stacks)
	return resp
}

// FlameCurves adds the power over time to an answer of Flame for the same time and filter:
// about points values for the machine and for every stack in it.
func FlameCurves(resp *api.FlameResponse, ivs []Interval, span Span, f api.Filter, points int) {
	type key struct {
		pid  uint32
		path string
	}
	rows := make(map[key]*api.Stack, len(resp.Stacks))
	for i := range resp.Stacks {
		s := &resp.Stacks[i]
		rows[key{s.PID, strings.Join(s.Frames, "\x00")}] = s
	}
	sel := Select(ivs, span)
	c := newCurve(len(sel), points, len(resp.Stacks))
	for _, iv := range sel {
		i := c.interval(iv, f)
		procs := iv.byPID()
		for _, s := range iv.Stacks {
			if keep(f, procs[s.PID]) {
				c.add(&rows[key{s.PID, strings.Join(s.Frames, "\x00")}].Curve, i, s.EnergyJ)
			}
		}
	}
	for i := range resp.Stacks {
		c.watts(&resp.Stacks[i].Curve)
	}
	resp.Window.Curve = c.finish()
}

// Flow follows the energy of a window through every program (package flow). With points > 0,
// everything in it also has its power over time.
func Flow(ivs []Interval, span Span, f api.Filter, find endpoint.Finder, points int) api.FlowResponse {
	flame := Flame(ivs, span, f)
	if points > 0 {
		FlameCurves(&flame, ivs, span, f, points)
	}
	return api.FlowResponse{Window: flame.Window, Programs: flow.Build(flame.Stacks, find, flame.Window.Margin)}
}

// Endpoints returns joules per request handler summed over a window: every stored
// stack that passes the filter goes to the handler find picks in it, or to OtherJ
// when it has none. Σ endpoints + OtherJ = the window's shown energy.
func Endpoints(ivs []Interval, span Span, f api.Filter, n int, find endpoint.Finder) api.EndpointsResponse {
	sel := Select(ivs, span)
	resp := api.EndpointsResponse{Window: windowOf(sel, span, f), Endpoints: []api.EndpointEnergy{}, Note: EndpointsNote}
	type key struct {
		pid    uint32
		method string
	}
	idx := map[key]int{}
	var bases []chance.Basis // of each of resp.Endpoints
	for _, iv := range sel {
		procs := iv.byPID()
		for _, s := range iv.Stacks {
			p := procs[s.PID]
			if !keep(f, p) {
				continue
			}
			h, ok := find.Handler(s.Frames)
			if !ok {
				resp.OtherJ += s.EnergyJ
				continue
			}
			k := key{s.PID, endpoint.Method(h)}
			i, seen := idx[k]
			if !seen {
				i = len(resp.Endpoints)
				idx[k] = i
				resp.Endpoints = append(resp.Endpoints, api.EndpointEnergy{Endpoint: endpoint.Label(h), Handler: h, PID: s.PID})
				bases = append(bases, chance.Basis{})
			}
			bases[i].Add(s.Basis)
			row := &resp.Endpoints[i]
			row.EnergyJ += s.EnergyJ
			row.Comm, row.Service = p.Comm, p.Service
			if len(h) < len(row.Handler) { // the method itself, not its (*T) wrapper
				row.Endpoint, row.Handler = endpoint.Label(h), h
			}
		}
	}
	for i := range resp.Endpoints {
		e := &resp.Endpoints[i]
		e.Samples, e.MarginJ = bases[i].Samples, resp.Window.Margin(e.EnergyJ, bases[i])
	}
	sort.Slice(resp.Endpoints, func(i, j int) bool {
		a, b := resp.Endpoints[i], resp.Endpoints[j]
		if a.EnergyJ != b.EnergyJ {
			return a.EnergyJ > b.EnergyJ
		}
		if a.PID != b.PID {
			return a.PID < b.PID
		}
		return a.Handler < b.Handler
	})
	resp.Count = len(resp.Endpoints)
	if n > 0 && len(resp.Endpoints) > n {
		resp.Endpoints = resp.Endpoints[:n]
	}
	for i := range resp.Endpoints {
		resp.Endpoints[i].Rank = i + 1
		if resp.Window.ShownJ > 0 {
			resp.Endpoints[i].Pct = 100 * resp.Endpoints[i].EnergyJ / resp.Window.ShownJ
		}
	}
	return resp
}
