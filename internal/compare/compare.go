package compare

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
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
}

// Change is negative when the thing used less in the second run.
func (e Energy) Change() float64 { return e.After - e.Before }

func (e *Energy) add(x Energy) {
	e.Before += x.Before
	e.After += x.After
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
	oneJoule := Energy{1 / before.Seconds(), 1 / after.Seconds()} // in watts
	if d.PerRequest {
		oneJoule.Before /= opt.RateBefore
		oneJoule.After /= opt.RateAfter
	}

	programs := owner.LearnAll(slices.Concat(before.Flame.Stacks, after.Flame.Stacks))
	rows := map[Row]*Row{} // the key is a row without its energy
	add := func(s api.Stack, e Energy) {
		if opt.Comm != "" && s.Comm != opt.Comm {
			return
		}
		frames := mergeUnnamed(s.Frames)
		function, caller, own := programs[s.Comm].Of(frames)
		key := Row{Program: s.Comm, Function: function, Caller: caller}
		if !own {
			key.Kind = owner.Kind(function)
		}
		if rows[key] == nil {
			row := key
			rows[key] = &row
		}
		rows[key].add(e)
		if opt.Comm == "" { // several programs: each is a branch of the tree
			frames = append([]string{s.Comm}, frames...)
		}
		d.Tree.addStack(frames, e)
	}
	for _, s := range before.Flame.Stacks {
		add(s, Energy{Before: s.EnergyJ * oneJoule.Before})
	}
	for _, s := range after.Flame.Stacks {
		add(s, Energy{After: s.EnergyJ * oneJoule.After})
	}

	d.Energy = d.Tree.Energy
	d.Tree.sort()
	for _, r := range rows {
		d.Rows = append(d.Rows, *r)
	}
	slices.SortFunc(d.Rows, func(a, b Row) int {
		return cmp.Or(cmp.Compare(math.Abs(b.Change()), math.Abs(a.Change())), cmp.Compare(a.Program, b.Program),
			cmp.Compare(a.Function, b.Function), cmp.Compare(a.Caller, b.Caller))
	})
	return d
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

func (n *Node) sort() {
	slices.SortFunc(n.Callees, func(a, b *Node) int {
		return cmp.Or(cmp.Compare(max(b.Before, b.After), max(a.Before, a.After)), cmp.Compare(a.Name, b.Name))
	})
	for _, c := range n.Callees {
		c.sort()
	}
}
