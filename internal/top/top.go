// Package top ranks functions by their share of sampled cycles, for `ecobpf top`.
//
// Aggregate is pure: it gets the samples, a Symbolizer and a comm lookup, and does no
// I/O itself. It uses the same self/total rule as attrib (self = leaf frame, total =
// anywhere on the stack, once per stack), so its percentages match the energy shares
// `ecobpf energy` reports for the same samples. Every number is an estimate.
package top

import (
	"math"
	"sort"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// KernelModule is the module shown for the collapsed attrib.KernelFrame row.
const KernelModule = "[kernel]"

// CommFunc returns the command name of a process ("" if unknown).
type CommFunc func(tgid uint32) string

// Options filter and shape a Table. The zero value shows every function, with kernel
// frames collapsed into one "[kernel]" row per process.
type Options struct {
	// KernelDetail names kernel frames (via the Symbolizer, i.e. /proc/kallsyms) instead
	// of collapsing them into attrib.KernelFrame.
	KernelDetail bool
	PID          uint32 // keep only this process (TGID); 0 = all
	Comm         string // keep only processes with this comm; "" = all
	N            int    // keep the first N rows; 0 = all
	ByTotal      bool   // the biggest total first, not the biggest self
	ByProgram    bool   // one row for all processes with the same name, not one for each
}

// Row is one function of one process, or with ByProgram of one program.
type Row struct {
	Rank        int     `json:"rank"`
	SelfPct     float64 `json:"self_pct"`  // share of Table.ShownWeight where it is the leaf
	TotalPct    float64 `json:"total_pct"` // share of Table.ShownWeight where it is on the stack
	SelfWeight  uint64  `json:"self_weight"`
	TotalWeight uint64  `json:"total_weight"`
	Function    string  `json:"function"`
	Module      string  `json:"module"`
	PID         uint32  `json:"pid"` // the process (TGID), 0 if there are several
	Comm        string  `json:"comm"`
	Processes   int     `json:"processes,omitempty"` // how many this adds up; only with ByProgram
}

// Table is one interval's ranking.
type Table struct {
	Weight      uint64 `json:"weight"`       // Σ weight of all samples (saturating)
	ShownWeight uint64 `json:"shown_weight"` // Σ weight of samples that passed the filters
	Samples     int    `json:"samples"`      // sample keys that passed the filters
	Functions   int    `json:"functions"`    // rows before the N cut
	Rows        []Row  `json:"rows"`         // by self, then total, descending; with ByTotal the other way round
}

type rowKey struct {
	pid     uint32
	fn, mod string
}

type frame struct{ fn, mod string }

// Aggregate ranks the functions in samples. sym names every frame: user frames through
// the process's binaries, kernel frames (with KernelDetail) through kallsyms. comm may
// be nil when no Comm filter is set; names then stay empty.
func Aggregate(samples []attrib.Sample, sym symbol.Symbolizer, comm CommFunc, opt Options) Table {
	var t Table
	rows := map[rowKey]*Row{}
	comms := map[uint32]string{}
	commOf := func(pid uint32) string {
		c, ok := comms[pid]
		if !ok && comm != nil {
			c = comm(pid)
			comms[pid] = c
		}
		return c
	}
	programs := map[string]uint32{} // with ByProgram: the first process with this name
	counted := map[rowKey]bool{}    // and which processes are in Row.Processes
	get := func(pid uint32, f frame) *Row {
		k := rowKey{pid, f.fn, f.mod}
		own := k
		if opt.ByProgram {
			if _, ok := programs[commOf(pid)]; !ok {
				programs[commOf(pid)] = pid
			}
			k.pid = programs[commOf(pid)]
		}
		r, ok := rows[k]
		if !ok {
			r = &Row{Function: f.fn, Module: f.mod, PID: pid, Comm: commOf(pid)}
			rows[k] = r
		}
		if opt.ByProgram && !counted[own] {
			counted[own] = true
			if r.Processes++; r.Processes > 1 {
				r.PID = 0
			}
		}
		return r
	}

	for _, s := range samples {
		if s.Weight == 0 {
			continue
		}
		t.Weight = addSat(t.Weight, s.Weight)
		if opt.PID != 0 && s.TGID != opt.PID {
			continue
		}
		if opt.Comm != "" && commOf(s.TGID) != opt.Comm {
			continue
		}
		t.ShownWeight = addSat(t.ShownWeight, s.Weight)
		t.Samples++

		leaf, onStack := stackFrames(s, sym, opt.KernelDetail)
		r := get(s.TGID, leaf)
		r.SelfWeight = addSat(r.SelfWeight, s.Weight)
		for f := range onStack {
			r := get(s.TGID, f)
			r.TotalWeight = addSat(r.TotalWeight, s.Weight)
		}
	}

	t.Rows = make([]Row, 0, len(rows))
	for _, r := range rows {
		if t.ShownWeight > 0 {
			r.SelfPct = 100 * float64(r.SelfWeight) / float64(t.ShownWeight)
			r.TotalPct = 100 * float64(r.TotalWeight) / float64(t.ShownWeight)
		}
		t.Rows = append(t.Rows, *r)
	}
	sort.Slice(t.Rows, func(i, j int) bool {
		a, b := t.Rows[i], t.Rows[j]
		if opt.ByTotal && a.TotalWeight != b.TotalWeight {
			return a.TotalWeight > b.TotalWeight
		}
		if a.SelfWeight != b.SelfWeight {
			return a.SelfWeight > b.SelfWeight
		}
		if a.TotalWeight != b.TotalWeight {
			return a.TotalWeight > b.TotalWeight
		}
		if a.PID != b.PID {
			return a.PID < b.PID
		}
		if a.Function != b.Function {
			return a.Function < b.Function
		}
		return a.Module < b.Module
	})
	t.Functions = len(t.Rows)
	if opt.N > 0 && len(t.Rows) > opt.N {
		t.Rows = t.Rows[:opt.N]
	}
	for i := range t.Rows {
		t.Rows[i].Rank = i + 1
	}
	return t
}

// stackFrames returns a sample's leaf and the set of distinct frames on its stack, with
// attrib's rule: the kernel part sits below the user part, so the innermost kernel frame
// (or the collapsed "[kernel]") is the leaf whenever the kernel stack is non-empty.
// Frame 0 of each stack is resolved exactly, the others as return addresses
// (attrib.LookupAddr).
func stackFrames(s attrib.Sample, sym symbol.Symbolizer, kernelDetail bool) (frame, map[frame]struct{}) {
	on := make(map[frame]struct{}, len(s.User)+len(s.Kernel)+1)
	resolve := func(addr uint64, i int) frame {
		fn, mod, _ := sym.Resolve(s.TGID, attrib.LookupAddr(addr, i))
		return frame{fn, mod}
	}
	for i, a := range s.User {
		if f := resolve(a, i); i == 0 || symbol.Caller(a, f.mod) {
			on[f] = struct{}{}
		}
	}
	var leaf frame
	switch {
	case len(s.Kernel) > 0 && kernelDetail:
		for i, a := range s.Kernel {
			on[resolve(a, i)] = struct{}{}
		}
		leaf = resolve(s.Kernel[0], 0)
	case len(s.Kernel) > 0:
		leaf = frame{attrib.KernelFrame, KernelModule}
	case len(s.User) > 0:
		leaf = resolve(s.User[0], 0)
	default:
		leaf = frame{fn: attrib.UnknownFrame}
	}
	on[leaf] = struct{}{}
	return leaf, on
}

func addSat(a, b uint64) uint64 {
	if a > math.MaxUint64-b {
		return math.MaxUint64
	}
	return a + b
}
