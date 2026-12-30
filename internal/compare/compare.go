package compare

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

// Options say what to compare.
type Options struct {
	Comm string // only this program; "" = everything on the machine
	// Requests per second in each run. With both, energy is per request. Without, it is
	// per second, which is only fair when both runs had the same load.
	RateBefore, RateAfter float64
}

// Energy is what one thing used in both runs: watts, or joules per request.
type Energy struct {
	Before float64 `json:"before"`
	After  float64 `json:"after"`
	// Margin is the ± of the change: a smaller one can be chance, or a load that comes and goes
	// (package chance). It is 0 if one of the runs is from before 2026-12-26 and has no number
	// of samples.
	Margin float64 `json:"margin,omitempty"`

	basisBefore, basisAfter chance.Basis
	partsBefore, partsAfter []float64 // the energy in each part of the time; nil if the run has no curves
}

// Change is negative when the thing used less in the second run.
func (e Energy) Change() float64 { return e.After - e.Before }

// ByChance says whether the change can be chance alone.
func (e Energy) ByChance() bool { return e.Margin > 0 && math.Abs(e.Change()) < e.Margin }

func (e *Energy) add(x Energy) {
	e.Before += x.Before
	e.After += x.After
	e.basisBefore.Add(x.basisBefore)
	e.basisAfter.Add(x.basisAfter)
	e.partsBefore = addParts(e.partsBefore, x.partsBefore)
	e.partsAfter = addParts(e.partsAfter, x.partsAfter)
}

func addParts(sum, x []float64) []float64 {
	if sum == nil && x != nil {
		sum = make([]float64, len(x))
	}
	for i := range x {
		sum[i] += x[i]
	}
	return sum
}

// whole is what a margin has to know about the two runs.
type whole struct {
	Energy                                // of the machine: all that was split
	secondsBefore, secondsAfter []float64 // of each part of the time
}

// judge sets the margin. In each run, chance is one reason for another value the next time, and
// a load that comes and goes is another. The bigger one of the two counts: a spread has chance
// in it too.
func (e *Energy) judge(w whole) {
	e.Margin = chance.Change(
		max(chance.Margin(e.Before, e.basisBefore, w.Before, w.basisBefore), chance.Spread(e.partsBefore, w.secondsBefore)),
		max(chance.Margin(e.After, e.basisAfter, w.After, w.basisAfter), chance.Spread(e.partsAfter, w.secondsAfter)))
}

// Diff is what changed between two runs. `ecobpf compare -json` prints it.
type Diff struct {
	Name       string `json:"name"` // the program compared, or "all programs"
	PerRequest bool   `json:"per_request"`
	Energy            // of everything compared
	// Rows say where the change is, the biggest first. Every stack is in exactly one row,
	// so their changes add up to the change of the whole.
	Rows []Row `json:"rows"`
	Tree *Node `json:"-"` // both runs' call trees in one, for the flamegraph

	whole whole
}

// Row is a function of the program's own code with all the library code it called, or
// work that none of its own functions asked for (package owner).
type Row struct {
	Program  string `json:"program"`
	Function string `json:"function"`
	Caller   string `json:"caller,omitempty"` // the program's own function that called it, or ""
	Kind     string `json:"kind,omitempty"`   // for work that is not the program's own: whose it is (owner.Kind)
	Energy
}

// Node is a function at one place in the call tree, with everything it called.
type Node struct {
	Name string
	Energy
	Callees []*Node // the biggest first, by the larger of the two runs
}

// Compare compares two runs.
func Compare(before, after Run, opt Options) Diff {
	d := Diff{Name: "all programs", PerRequest: opt.RateBefore > 0 && opt.RateAfter > 0}
	if opt.Comm != "" {
		d.Name = opt.Comm
	}
	d.Tree = &Node{Name: d.Name}
	oneJoule := Energy{Before: 1 / before.Seconds(), After: 1 / after.Seconds()} // in watts
	if d.PerRequest {
		oneJoule.Before /= opt.RateBefore
		oneJoule.After /= opt.RateAfter
	}

	b, a := before.Flame.Window, after.Flame.Window
	d.whole = whole{Energy: Energy{Before: (b.ActiveJ - b.UnattributedJ) * oneJoule.Before, After: (a.ActiveJ - a.UnattributedJ) * oneJoule.After,
		basisBefore: b.Basis.In(oneJoule.Before), basisAfter: a.Basis.In(oneJoule.After)},
		secondsBefore: partsOf(b), secondsAfter: partsOf(a)}

	programs := owner.LearnAll(slices.Concat(before.Flame.Stacks, after.Flame.Stacks))
	type place struct {
		program, function, caller string
		own                       bool
	}
	rows := map[place]*Row{}
	add := func(s api.Stack, e Energy) {
		if opt.Comm != "" && s.Comm != opt.Comm {
			return
		}
		frames := mergeUnnamed(s.Frames)
		function, caller, own := programs[s.Comm].Of(frames)
		at := place{s.Comm, function, caller, own}
		if rows[at] == nil {
			rows[at] = &Row{Program: s.Comm, Function: function, Caller: caller}
			if !own {
				rows[at].Kind = owner.Kind(function)
			}
		}
		rows[at].add(e)
		if opt.Comm == "" { // several programs: each is a branch of the tree
			frames = append([]string{s.Comm}, frames...)
		}
		d.Tree.addStack(frames, e)
	}
	for _, s := range before.Flame.Stacks {
		add(s, Energy{Before: s.EnergyJ * oneJoule.Before, basisBefore: s.Basis.In(oneJoule.Before), partsBefore: inParts(s, d.whole.secondsBefore, oneJoule.Before)})
	}
	for _, s := range after.Flame.Stacks {
		add(s, Energy{After: s.EnergyJ * oneJoule.After, basisAfter: s.Basis.In(oneJoule.After), partsAfter: inParts(s, d.whole.secondsAfter, oneJoule.After)})
	}

	d.Tree.finish(d.whole)
	d.Energy = d.Tree.Energy
	for _, r := range rows {
		r.judge(d.whole)
		d.Rows = append(d.Rows, *r)
	}
	slices.SortFunc(d.Rows, func(a, b Row) int {
		return cmp.Or(cmp.Compare(math.Abs(b.Change()), math.Abs(a.Change())), cmp.Compare(a.Program, b.Program),
			cmp.Compare(a.Function, b.Function), cmp.Compare(a.Caller, b.Caller))
	})
	return d
}

// partsOf returns the length of each part of a run's curves in seconds, nil if it has none.
func partsOf(w api.Window) []float64 {
	if w.Curve == nil {
		return nil
	}
	var seconds []float64
	start := w.From
	for _, end := range w.Curve.Times {
		seconds = append(seconds, end.Sub(start).Seconds())
		start = end
	}
	return seconds
}

// inParts is the energy of a stack in each part, in the unit of oneJoule.
func inParts(s api.Stack, seconds []float64, oneJoule float64) []float64 {
	if len(s.Curve) != len(seconds) {
		return nil
	}
	parts := make([]float64, len(seconds))
	for i, watts := range s.Curve {
		parts[i] = watts * seconds[i] * oneJoule
	}
	return parts
}

// address is the end of an unnamed function's label: "[unknown] libc.so.6+0x1a2b".
var address = regexp.MustCompile(`[+ ]0x[0-9a-f]+$`)

// mergeUnnamed makes one function of all unnamed code in a file, "[unknown] libc.so.6",
// because its addresses differ from build to build.
func mergeUnnamed(frames []string) []string {
	var out []string
	for _, f := range frames {
		if strings.HasPrefix(f, "[unknown] ") {
			f = address.ReplaceAllString(f, "")
			if len(out) > 0 && out[len(out)-1] == f {
				continue
			}
		}
		out = append(out, f)
	}
	return out
}

// addStack adds one stack's energy to every function along it.
func (n *Node) addStack(frames []string, e Energy) {
	n.add(e)
	if len(frames) == 0 {
		return
	}
	i := slices.IndexFunc(n.Callees, func(c *Node) bool { return c.Name == frames[0] })
	if i < 0 {
		i = len(n.Callees)
		n.Callees = append(n.Callees, &Node{Name: frames[0]})
	}
	n.Callees[i].addStack(frames[1:], e)
}

// finish sets the margins, and sorts what every function calls.
func (n *Node) finish(w whole) {
	n.judge(w)
	slices.SortFunc(n.Callees, func(a, b *Node) int {
		return cmp.Or(cmp.Compare(max(b.Before, b.After), max(a.Before, a.After)), cmp.Compare(a.Name, b.Name))
	})
	for _, c := range n.Callees {
		c.finish(w)
	}
}
