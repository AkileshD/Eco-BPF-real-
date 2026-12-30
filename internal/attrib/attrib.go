package attrib

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
)

// AttributionModel splits an interval's energy across sampled stacks.
// CycleShare is the v1 model; a multi-counter model can be added as another implementation.
type AttributionModel interface {
	Attribute(iv Interval, idleW float64, sym Symbolizer) Report
}

// CycleShare gives each stack a share of active energy equal to its share of cycles.
type CycleShare struct{}

// Attribute implements AttributionModel. See the package function Attribute.
func (CycleShare) Attribute(iv Interval, idleW float64, sym Symbolizer) Report {
	return Attribute(iv, idleW, sym)
}

// Attribute splits one interval's active energy across its samples by cycle share.
// idleW is the calibrated idle power in watts; it is turned into idle energy over
// End−Start. A nil sym means Raw (hex addresses). Attribute is pure: no I/O.
func Attribute(iv Interval, idleW float64, sym Symbolizer) Report {
	secs := iv.End.Sub(iv.Start).Seconds()
	if secs < 0 || idleW < 0 {
		secs = 0
	}
	r := Compute(iv.Samples, iv.EnergyUJ, idleW*secs*1e6, sym)
	r.Start, r.End = iv.Start, iv.End
	return r
}

type funcKey struct {
	tgid uint32
	name string
}

// Compute is the core of Attribute with energies given directly in microjoules:
//
//	Active   = max(0, pkgUJ − idleUJ)
//	E(stack) = Active · w(stack) / Σw
//
// Each stack's energy goes to its leaf's self and to the total of every distinct
// function on it, then to its process and cgroup. With Σw = 0 all active energy
// is reported as unattributed.
func Compute(samples []Sample, pkgUJ uint64, idleUJ float64, sym Symbolizer) Report {
	if sym == nil {
		sym = Raw{}
	}
	if idleUJ < 0 || math.IsNaN(idleUJ) {
		idleUJ = 0
	}
	r := Report{PackageUJ: float64(pkgUJ), IdleUJ: idleUJ}
	r.ActiveUJ = r.PackageUJ - idleUJ
	if r.ActiveUJ < 0 {
		r.ActiveUJ = 0
		r.IdleExceedsPackage = true
	}

	// Σw in float64 so the share math cannot overflow; TotalWeight saturates.
	var sumW float64
	for _, s := range samples {
		sumW += float64(s.Weight)
		r.TotalWeight = addSat(r.TotalWeight, s.Weight)
	}
	if sumW == 0 {
		r.UnattributedUJ = r.ActiveUJ
		return r
	}

	funcs := map[funcKey]*FunctionEnergy{}
	stacks := map[stackKey]*StackEnergy{}
	procs := map[uint32]*ProcessEnergy{}
	cgs := map[uint64]*CgroupEnergy{}
	type home struct {
		tgid   uint32
		cgroup uint64
	}
	homes := map[home]uint64{} // weight of a process in a cgroup
	type served struct{ tgid, tag uint32 }
	requests := map[served]*RequestEnergy{}
	moments := map[momentKey]*MomentEnergy{}
	fn := func(k funcKey) *FunctionEnergy {
		f, ok := funcs[k]
		if !ok {
			f = &FunctionEnergy{TGID: k.tgid, Name: k.name}
			funcs[k] = f
		}
		return f
	}

	for _, s := range samples {
		if s.Weight == 0 {
			continue
		}
		e := r.ActiveUJ * float64(s.Weight) / sumW
		b := chance.Of(e, s.Count)
		r.Basis.Add(b)
		path := frames(s, sym)
		leaf := path[len(path)-1]

		f := fn(funcKey{s.TGID, leaf})
		f.SelfUJ += e
		f.SelfWeight = addSat(f.SelfWeight, s.Weight)
		f.SelfBasis.Add(b)
		seen := make(map[string]struct{}, len(path))
		for _, name := range path {
			if _, dup := seen[name]; dup {
				continue // recursion: count a function once per stack
			}
			seen[name] = struct{}{}
			f := fn(funcKey{s.TGID, name})
			f.TotalUJ += e
			f.TotalWeight = addSat(f.TotalWeight, s.Weight)
			f.TotalBasis.Add(b)
		}

		sk := stackKey{s.TGID, strings.Join(path, "\x00")}
		st, ok := stacks[sk]
		if !ok {
			st = &StackEnergy{TGID: s.TGID, Frames: path}
			stacks[sk] = st
		}
		st.EnergyUJ += e
		st.Weight = addSat(st.Weight, s.Weight)
		st.Basis.Add(b)

		p, ok := procs[s.TGID]
		if !ok {
			p = &ProcessEnergy{TGID: s.TGID}
			procs[s.TGID] = p
		}
		p.EnergyUJ += e
		p.Weight = addSat(p.Weight, s.Weight)
		p.Basis.Add(b)
		if s.Tag != 0 && !s.Step.Beside() {
			q, ok := requests[served{s.TGID, s.Tag}]
			if !ok {
				q = &RequestEnergy{TGID: s.TGID, Tag: s.Tag}
				requests[served{s.TGID, s.Tag}] = q
			}
			q.EnergyUJ += e
			q.Basis.Add(b)
		}
		if s.Step != 0 {
			k := momentKey{sk, s.Tag, s.Step}
			m, ok := moments[k]
			if !ok {
				m = &MomentEnergy{TGID: s.TGID, Tag: s.Tag, Step: s.Step, Frames: st.Frames}
				moments[k] = m
			}
			m.EnergyUJ += e
			m.Basis.Add(b)
		}
		homes[home{s.TGID, s.CgroupID}] = addSat(homes[home{s.TGID, s.CgroupID}], s.Weight)

		c, ok := cgs[s.CgroupID]
		if !ok {
			c = &CgroupEnergy{CgroupID: s.CgroupID}
			cgs[s.CgroupID] = c
		}
		c.EnergyUJ += e
		c.Weight = addSat(c.Weight, s.Weight)
		c.Basis.Add(b)
	}

	most := map[uint32]uint64{}
	for h, w := range homes {
		if p := procs[h.tgid]; w > most[h.tgid] || w == most[h.tgid] && h.cgroup < p.CgroupID {
			p.CgroupID, most[h.tgid] = h.cgroup, w
		}
	}

	r.Functions = sortedFunctions(funcs)
	r.Stacks = sortedStacks(stacks)
	r.Processes = sortedProcesses(procs)
	r.Cgroups = sortedCgroups(cgs)
	r.Requests = sortedRequests(requests)
	r.Moments = sortedMoments(moments)
	return r
}

// frames returns a sample's stack as function names, root first and leaf last.
// All kernel frames collapse into KernelFrame, which sits below the user frames, so it
// is the leaf whenever the kernel stack is non-empty. Only a KernelSymbolizer has them
// below it by name. A sample with no frames at all is the one-frame path [UnknownFrame].
// The path is never empty.
func frames(s Sample, sym Symbolizer) []string {
	path := make([]string, 0, len(s.User)+1)
	for i := len(s.User) - 1; i >= 0; i-- {
		name := sym.Resolve(s.TGID, LookupAddr(s.User[i], i))
		if name == "" && i > 0 {
			continue
		}
		path = append(path, cmp.Or(name, UnknownFrame))
	}
	switch {
	case len(s.Kernel) > 0:
		path = append(path, KernelFrame)
		if sym, ok := sym.(KernelSymbolizer); ok {
			for i := len(s.Kernel) - 1; i >= 0; i-- {
				path = append(path, sym.ResolveKernel(LookupAddr(s.Kernel[i], i)))
			}
		}
	case len(s.User) == 0:
		path = append(path, UnknownFrame)
	}
	return path
}

type stackKey struct {
	tgid uint32
	path string // frame names joined by NUL
}

type momentKey struct {
	stack stackKey
	tag   uint32
	step  Step
}

// LookupAddr is the address to symbolize for frame i of a stack (i = 0 is the leaf).
// Frames above the leaf are return addresses: they point at the instruction after the
// call. When the call is the caller's last instruction (a call to a function that never
// returns, such as panic), that is already the next function. addr−1 lies inside the
// call instruction, so it always names the caller. The leaf is the interrupted
// instruction itself and stays exact. perf and pprof use the same rule.
func LookupAddr(addr uint64, i int) uint64 {
	if i > 0 && addr > 0 {
		return addr - 1
	}
	return addr
}

func addSat(a, b uint64) uint64 {
	if a > math.MaxUint64-b {
		return math.MaxUint64
	}
	return a + b
}

func sortedFunctions(m map[funcKey]*FunctionEnergy) []FunctionEnergy {
	out := make([]FunctionEnergy, 0, len(m))
	for _, f := range m {
		out = append(out, *f)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.SelfUJ != b.SelfUJ {
			return a.SelfUJ > b.SelfUJ
		}
		if a.TotalUJ != b.TotalUJ {
			return a.TotalUJ > b.TotalUJ
		}
		if a.TGID != b.TGID {
			return a.TGID < b.TGID
		}
		return a.Name < b.Name
	})
	return out
}

func sortedStacks(m map[stackKey]*StackEnergy) []StackEnergy {
	out := make([]StackEnergy, 0, len(m))
	for _, st := range m {
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.EnergyUJ != b.EnergyUJ {
			return a.EnergyUJ > b.EnergyUJ
		}
		if a.TGID != b.TGID {
			return a.TGID < b.TGID
		}
		return strings.Join(a.Frames, "\x00") < strings.Join(b.Frames, "\x00")
	})
	return out
}

func sortedProcesses(m map[uint32]*ProcessEnergy) []ProcessEnergy {
	out := make([]ProcessEnergy, 0, len(m))
	for _, p := range m {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].EnergyUJ != out[j].EnergyUJ {
			return out[i].EnergyUJ > out[j].EnergyUJ
		}
		return out[i].TGID < out[j].TGID
	})
	return out
}

func sortedRequests[K comparable](m map[K]*RequestEnergy) []RequestEnergy {
	out := make([]RequestEnergy, 0, len(m))
	for _, q := range m {
		out = append(out, *q)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.EnergyUJ != b.EnergyUJ {
			return a.EnergyUJ > b.EnergyUJ
		}
		if a.TGID != b.TGID {
			return a.TGID < b.TGID
		}
		return a.Tag < b.Tag
	})
	return out
}

func sortedMoments(m map[momentKey]*MomentEnergy) []MomentEnergy {
	keys := slices.SortedFunc(maps.Keys(m), func(a, b momentKey) int {
		return cmp.Or(cmp.Compare(a.stack.tgid, b.stack.tgid), cmp.Compare(a.tag, b.tag),
			cmp.Compare(a.step, b.step), cmp.Compare(a.stack.path, b.stack.path))
	})
	out := make([]MomentEnergy, 0, len(keys))
	for _, k := range keys {
		out = append(out, *m[k])
	}
	return out
}

func sortedCgroups(m map[uint64]*CgroupEnergy) []CgroupEnergy {
	out := make([]CgroupEnergy, 0, len(m))
	for _, c := range m {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].EnergyUJ != out[j].EnergyUJ {
			return out[i].EnergyUJ > out[j].EnergyUJ
		}
		return out[i].CgroupID < out[j].CgroupID
	})
	return out
}
