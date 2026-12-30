// Package energy is the per-interval pipeline of `ecobpf energy`: one RAPL energy
// delta plus one interval of samples in, attributed joules per function out.
//
// Compute is pure (no I/O; the Symbolizer and the comm lookup are passed in), so the
// CLI and S10's API can call the same function. Every per-function, per-process
// number it returns is an estimate.
package energy

import (
	"cmp"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
	"github.com/AkileshD/Eco-BPF-real-/internal/top"
)

// Input is one interval: the package energy over [Start, End] (wrap-fixed, from
// rapl.Meter) and the samples collected over the same window.
type Input struct {
	Start, End time.Time
	PackageUJ  uint64
	IdleWatts  float64 // calibrated idle power; idle energy = IdleWatts × (End − Start)
	Samples    []attrib.Sample
}

// Options filter and cut the rows. The zero value shows every function.
// Filters never change the attribution itself: energy is always split over all
// samples, and the filter only picks which rows are shown.
type Options struct {
	PID  uint32 // only this process (TGID); 0 = all
	Comm string // only processes with this comm; "" = all
	N    int    // keep the first N rows; 0 = all

	ByTotal bool // the biggest total first, not the biggest self

	KernelDetail bool // the kernel's functions by name; [kernel] is then their sum

	ByProgram bool // one row for all processes with the same name, not one for each
}

// Row is one function of one process, or with ByProgram of one program. Energies are in joules.
type Row struct {
	Rank     int     `json:"rank"`
	SelfJ    float64 `json:"self_j"`  // stacks where it is the leaf
	TotalJ   float64 `json:"total_j"` // stacks that contain it (once per stack)
	SelfPct  float64 `json:"self_pct"`
	TotalPct float64 `json:"total_pct"` // percentages are of Result.ShownJ
	Function string  `json:"function"`
	Module   string  `json:"module"`
	PID      uint32  `json:"pid"` // 0 if there are several
	Comm     string  `json:"comm"`
	// Processes is how many processes this adds up. Only with ByProgram.
	Processes int `json:"processes,omitempty"`
	// SelfWeight and TotalWeight are the sample weights behind SelfJ and TotalJ: CPU
	// cycles (or ns with the cpu-clock fallback). They are the exact share.
	SelfWeight  uint64 `json:"self_weight"`
	TotalWeight uint64 `json:"total_weight"`
	// The margins are the ± of SelfJ and TotalJ (package chance), from this many samples.
	SelfSamples  uint64  `json:"self_samples"`
	TotalSamples uint64  `json:"total_samples"`
	SelfMarginJ  float64 `json:"self_margin_j"`
	TotalMarginJ float64 `json:"total_margin_j"`
}

// Process is one process's estimated energy (all its threads), in joules.
type Process struct {
	PID      uint32  `json:"pid"`
	Comm     string  `json:"comm"`
	CgroupID uint64  `json:"cgroup_id"` // see internal/service for its name
	EnergyJ  float64 `json:"energy_j"`
}

// Result is one attributed interval. Report holds the full attrib result in µJ (for
// the API and for checks); the other fields are the CLI view, in joules.
type Result struct {
	Report attrib.Report `json:"-"`

	PackageJ           float64 `json:"package_j"`
	IdleJ              float64 `json:"idle_j"`
	ActiveJ            float64 `json:"active_j"`
	UnattributedJ      float64 `json:"unattributed_j"`
	IdleExceedsPackage bool    `json:"idle_exceeds_package"`

	// InvariantErrUJ is Σ self + unattributed − active over all functions, in µJ.
	// InvariantOK is false when it is outside the tolerance (see CheckInvariant).
	InvariantErrUJ float64 `json:"invariant_err_uj"`
	InvariantOK    bool    `json:"invariant_ok"`

	ShownJ    float64   `json:"shown_j"`   // energy of the processes that passed the filters
	Functions int       `json:"functions"` // rows before the N cut
	Rows      []Row     `json:"rows"`      // by self, then total, descending; with ByTotal the other way round
	Processes []Process `json:"processes"` // filtered, by energy descending
}

// Compute attributes one interval with attrib.Attribute (cycle share) and builds the
// rows. sym names user frames; kernel frames collapse into attrib.KernelFrame, unless
// opt.KernelDetail asks for their names. comm may be nil (names stay empty, and a Comm
// filter then matches nothing).
func Compute(in Input, sym symbol.Symbolizer, comm top.CommFunc, opt Options) Result {
	rec := &moduleRecorder{sym: sym, mods: map[fnKey]string{}}
	var names attrib.Symbolizer = rec
	if opt.KernelDetail {
		names = kernelRecorder{rec}
	}
	rep := attrib.Attribute(attrib.Interval{
		Start: in.Start, End: in.End, EnergyUJ: in.PackageUJ, Samples: in.Samples,
	}, in.IdleWatts, names)

	diff, ok := CheckInvariant(rep)
	res := Result{
		Report:             rep,
		PackageJ:           rep.PackageUJ / 1e6,
		IdleJ:              rep.IdleUJ / 1e6,
		ActiveJ:            rep.ActiveUJ / 1e6,
		UnattributedJ:      rep.UnattributedUJ / 1e6,
		IdleExceedsPackage: rep.IdleExceedsPackage,
		InvariantErrUJ:     diff,
		InvariantOK:        ok,
		Rows:               []Row{},
		Processes:          []Process{},
	}

	comms := map[uint32]string{}
	commOf := func(pid uint32) string {
		c, seen := comms[pid]
		if !seen && comm != nil {
			c = comm(pid)
			comms[pid] = c
		}
		return c
	}
	keep := func(pid uint32) bool {
		return (opt.PID == 0 || pid == opt.PID) && (opt.Comm == "" || commOf(pid) == opt.Comm)
	}

	var shownUJ float64
	for _, p := range rep.Processes {
		if keep(p.TGID) {
			shownUJ += p.EnergyUJ
			res.Processes = append(res.Processes, Process{PID: p.TGID, Comm: commOf(p.TGID), CgroupID: p.CgroupID, EnergyJ: p.EnergyUJ / 1e6})
		}
	}
	res.ShownJ = shownUJ / 1e6

	shown := make([]function, 0, len(rep.Functions)) // sorted by self, then total
	for _, f := range rep.Functions {
		if keep(f.TGID) {
			shown = append(shown, function{FunctionEnergy: f, module: rec.module(f.TGID, f.Name)})
		}
	}
	if opt.ByProgram {
		shown = byProgram(shown, commOf)
	}
	for _, f := range shown {
		r := Row{
			SelfJ: f.SelfUJ / 1e6, TotalJ: f.TotalUJ / 1e6,
			Function: strings.TrimPrefix(f.Name, inKernel), Module: f.module,
			PID: f.TGID, Comm: commOf(f.TGID), Processes: f.processes,
			SelfWeight: f.SelfWeight, TotalWeight: f.TotalWeight,
			SelfSamples: f.SelfBasis.Samples, TotalSamples: f.TotalBasis.Samples,
			SelfMarginJ:  rep.Margin(f.SelfUJ, f.SelfBasis) / 1e6,
			TotalMarginJ: rep.Margin(f.TotalUJ, f.TotalBasis) / 1e6,
		}
		if f.processes > 1 {
			r.PID = 0
		}
		if shownUJ > 0 {
			r.SelfPct = 100 * f.SelfUJ / shownUJ
			r.TotalPct = 100 * f.TotalUJ / shownUJ
		}
		res.Rows = append(res.Rows, r)
	}
	if opt.ByTotal {
		sort.SliceStable(res.Rows, func(i, j int) bool { return res.Rows[i].TotalJ > res.Rows[j].TotalJ })
	}
	res.Functions = len(res.Rows)
	if opt.N > 0 && len(res.Rows) > opt.N {
		res.Rows = res.Rows[:opt.N]
	}
	for i := range res.Rows {
		res.Rows[i].Rank = i + 1
	}
	return res
}

// function is one row before it is written: a function of one process, or of several.
type function struct {
	attrib.FunctionEnergy // TGID is one of them
	module                string
	processes             int // 0 = not added up
}

// byProgram adds up the processes with the same name. It keeps the order of the rows: by self,
// then total.
func byProgram(rows []function, comm func(pid uint32) string) []function {
	type key struct{ comm, name string }
	at := map[key]int{}
	sums := rows[:0:0]
	for _, r := range rows {
		k := key{comm(r.TGID), r.Name}
		i, seen := at[k]
		if !seen {
			i = len(sums)
			at[k] = i
			sums = append(sums, function{FunctionEnergy: attrib.FunctionEnergy{TGID: r.TGID, Name: r.Name}, module: r.module})
		}
		s := &sums[i]
		s.processes++ // a process has a function once
		s.SelfUJ += r.SelfUJ
		s.TotalUJ += r.TotalUJ
		s.SelfWeight += r.SelfWeight
		s.TotalWeight += r.TotalWeight
		s.SelfBasis.Add(r.SelfBasis)
		s.TotalBasis.Add(r.TotalBasis)
	}
	slices.SortStableFunc(sums, func(a, b function) int {
		return cmp.Or(cmp.Compare(b.SelfUJ, a.SelfUJ), cmp.Compare(b.TotalUJ, a.TotalUJ))
	})
	return sums
}

// CheckInvariant checks the attribution invariant of one report:
//
//	Σ self energy over all functions + unattributed = active energy
//
// within 1e-9 relative (at least 1e-6 µJ, so float noise at active = 0 passes).
// It returns the difference in µJ and whether it is inside the tolerance.
func CheckInvariant(r attrib.Report) (diffUJ float64, ok bool) {
	// Sum smallest first: less float rounding with many small functions.
	selfs := make([]float64, len(r.Functions))
	for i, f := range r.Functions {
		selfs[i] = f.SelfUJ
	}
	sort.Float64s(selfs)
	sum := r.UnattributedUJ
	for _, s := range selfs {
		sum += s
	}
	diffUJ = sum - r.ActiveUJ
	tol := math.Max(1e-9*r.ActiveUJ, 1e-6)
	return diffUJ, math.Abs(diffUJ) <= tol && !math.IsNaN(diffUJ)
}

type fnKey struct {
	tgid uint32
	name string
}

// moduleRecorder adapts a symbol.Symbolizer to attrib.Symbolizer (names only) and
// remembers the module of every name it hands out, so rows can show it. If one
// process has the same name in two modules, the first one seen is kept (attrib keys
// functions by name, so their energy is merged anyway).
type moduleRecorder struct {
	sym  symbol.Symbolizer
	mods map[fnKey]string
}

func (m *moduleRecorder) Resolve(tgid uint32, addr uint64) string {
	fn, mod, _ := m.sym.Resolve(tgid, addr)
	if !symbol.Caller(addr, mod) {
		return ""
	}
	k := fnKey{tgid, fn}
	if _, seen := m.mods[k]; !seen {
		m.mods[k] = mod
	}
	return fn
}

func (m *moduleRecorder) module(tgid uint32, name string) string {
	switch {
	case name == attrib.KernelFrame:
		return top.KernelModule
	case name == attrib.UnknownFrame:
		return ""
	case strings.HasPrefix(name, inKernel):
		tgid = 0 // the same for every process
	}
	return m.mods[fnKey{tgid, name}]
}

// kernelRecorder names the kernel's functions too.
type kernelRecorder struct{ *moduleRecorder }

// inKernel marks their names, because a program can have a memcpy as well.
const inKernel = attrib.KernelFrame + " "

func (m kernelRecorder) ResolveKernel(addr uint64) string {
	fn, mod, _ := m.sym.Resolve(0, addr)
	m.mods[fnKey{0, inKernel + fn}] = mod
	return inKernel + fn
}
