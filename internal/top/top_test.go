package top

import (
	"fmt"
	"io/fs"
	"math"
	"testing"
	"testing/fstest"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// fakeSym names exact addresses only, so a test fails if a caller frame is not looked
// up as return address − 1.
type fakeSym map[uint64][2]string

func (f fakeSym) Resolve(_ uint32, addr uint64) (string, string, bool) {
	if v, ok := f[addr]; ok {
		return v[0], v[1], true
	}
	return fmt.Sprintf("[unknown] 0x%x", addr), "", false
}

// Leaves are exact addresses; callers are given as return addresses (caller + 1).
const (
	aHot, aWarm = 0x1000, 0x2000 // leaves
	rLoop       = 0x3001         // return address into loop (resolves at 0x3000)
	rMain       = 0x4001         // return address into main
	kLeaf       = 0xffffffff81000100
	rKCaller    = 0xffffffff81000201
)

var sym = fakeSym{
	aHot:         {"main.hot", "/bin/app"},
	aWarm:        {"main.warm", "/bin/app"},
	rLoop - 1:    {"main.loop", "/bin/app"},
	rMain - 1:    {"main.main", "/bin/app"},
	kLeaf:        {"clear_page", "vmlinux"},
	rKCaller - 1: {"do_fault", "vmlinux"},
	// What the return addresses would wrongly name if looked up as is.
	rLoop: {"WRONG.next", "/bin/app"},
	rMain: {"WRONG.next", "/bin/app"},
}

var comms = map[uint32]string{10: "app", 20: "other"}

func comm(pid uint32) string { return comms[pid] }

func rowsByName(t Table) map[string]Row {
	m := map[string]Row{}
	for _, r := range t.Rows {
		m[fmt.Sprintf("%d/%s", r.PID, r.Function)] = r
	}
	return m
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestAggregate(t *testing.T) {
	samples := []attrib.Sample{
		{TGID: 10, PID: 10, User: []uint64{aHot, rLoop, rMain}, Weight: 70},
		{TGID: 10, PID: 11, User: []uint64{aWarm, rLoop, rMain}, Weight: 20},
		// In the kernel on behalf of warm: [kernel] is the leaf, warm gets it in total.
		{TGID: 10, PID: 11, User: []uint64{aWarm, rLoop, rMain}, Kernel: []uint64{kLeaf, rKCaller}, Weight: 10},
		{TGID: 20, PID: 20, User: []uint64{aHot}, Weight: 100},
		{TGID: 20, PID: 20, Weight: 0}, // zero weight: skipped
	}
	type want struct{ self, total float64 }
	tests := []struct {
		name  string
		opt   Options
		shown uint64
		rows  map[string]want
		first string
	}{
		{
			name: "all processes, kernel collapsed", shown: 200, first: "20/main.hot",
			rows: map[string]want{
				"20/main.hot":  {50, 50},
				"10/main.hot":  {35, 35},
				"10/main.warm": {10, 15},
				"10/[kernel]":  {5, 5},
				"10/main.loop": {0, 50},
				"10/main.main": {0, 50},
			},
		},
		{
			name: "pid filter: percentages of that process", opt: Options{PID: 10}, shown: 100, first: "10/main.hot",
			rows: map[string]want{
				"10/main.hot":  {70, 70},
				"10/main.warm": {20, 30},
				"10/[kernel]":  {10, 10},
				"10/main.loop": {0, 100},
			},
		},
		{
			name: "comm filter", opt: Options{Comm: "other"}, shown: 100, first: "20/main.hot",
			rows: map[string]want{"20/main.hot": {100, 100}},
		},
		{
			name: "kernel detail names kernel frames", opt: Options{PID: 10, KernelDetail: true}, shown: 100, first: "10/main.hot",
			rows: map[string]want{
				"10/clear_page": {10, 10},
				"10/do_fault":   {0, 10},
				"10/main.warm":  {20, 30},
			},
		},
		{name: "no match", opt: Options{PID: 99}, shown: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tb := Aggregate(samples, sym, comm, tc.opt)
			if tb.Weight != 200 || tb.ShownWeight != tc.shown {
				t.Errorf("weight %d shown %d, want 200 and %d", tb.Weight, tb.ShownWeight, tc.shown)
			}
			got := rowsByName(tb)
			for k, w := range tc.rows {
				r, ok := got[k]
				if !ok {
					t.Errorf("row %s missing; rows %+v", k, tb.Rows)
					continue
				}
				if !near(r.SelfPct, w.self) || !near(r.TotalPct, w.total) {
					t.Errorf("%s = self %.2f%% total %.2f%%, want %.2f/%.2f", k, r.SelfPct, r.TotalPct, w.self, w.total)
				}
			}
			for k := range got {
				if k == "10/WRONG.next" || k == "20/WRONG.next" {
					t.Errorf("a return address was resolved without −1: %s", k)
				}
				if tc.opt.KernelDetail && k == "10/[kernel]" {
					t.Error("-kernel-detail still shows [kernel]")
				}
			}
			if tc.first != "" && fmt.Sprintf("%d/%s", tb.Rows[0].PID, tb.Rows[0].Function) != tc.first {
				t.Errorf("first row = %+v, want %s", tb.Rows[0], tc.first)
			}
			// Self sums to 100% of what is shown (one leaf per stack), ranks are 1..n,
			// rows are sorted by self then total, and self <= total.
			var self float64
			for i, r := range tb.Rows {
				self += r.SelfPct
				if r.Rank != i+1 {
					t.Errorf("row %d has rank %d", i, r.Rank)
				}
				if r.SelfWeight > r.TotalWeight {
					t.Errorf("%s: self %d > total %d", r.Function, r.SelfWeight, r.TotalWeight)
				}
				if i > 0 {
					p := tb.Rows[i-1]
					if p.SelfWeight < r.SelfWeight || (p.SelfWeight == r.SelfWeight && p.TotalWeight < r.TotalWeight) {
						t.Errorf("rows out of order at %d: %+v then %+v", i, p, r)
					}
				}
			}
			if tc.shown > 0 && !near(self, 100) {
				t.Errorf("Σ self = %v%%, want 100", self)
			}
			if tb.Functions != len(tb.Rows) {
				t.Errorf("Functions = %d, rows %d", tb.Functions, len(tb.Rows))
			}
		})
	}
}

func TestAggregateDetails(t *testing.T) {
	// Recursion counts once per stack in total; the comm is attached to every row.
	rec := []attrib.Sample{{TGID: 10, User: []uint64{aHot, rLoop, rLoop, rLoop}, Weight: 4}}
	tb := Aggregate(rec, sym, comm, Options{})
	r := rowsByName(tb)["10/main.loop"]
	if r.TotalWeight != 4 || !near(r.TotalPct, 100) || r.Comm != "app" || r.Module != "/bin/app" {
		t.Errorf("recursive loop row = %+v", r)
	}

	// A caller must be code: what is left out here is a value of the stack and no kernel function.
	noCode := fakeSym{aHot: sym[aHot], 0x7ffc1233: {"[unknown] 0x7ffc1233", symbol.NoCode}, kLeaf - 1: {"clear_page", "vmlinux"}}
	tb = Aggregate([]attrib.Sample{{TGID: 10, User: []uint64{aHot, 0x7ffc1234, kLeaf}, Weight: 4}}, noCode, comm, Options{})
	if len(tb.Rows) != 1 || tb.Rows[0].Function != "main.hot" {
		t.Errorf("a stack without frame pointers: %+v", tb.Rows)
	}

	// Empty stacks go to [unknown]; kernel-only stacks to [kernel]; N cuts rows but
	// Functions counts all.
	tb = Aggregate([]attrib.Sample{
		{TGID: 10, Weight: 1},
		{TGID: 10, Kernel: []uint64{kLeaf}, Weight: 2},
		{TGID: 10, User: []uint64{aHot}, Weight: 3},
	}, sym, nil, Options{N: 2})
	if tb.Functions != 3 || len(tb.Rows) != 2 || tb.Samples != 3 {
		t.Fatalf("table = %+v", tb)
	}
	if tb.Rows[0].Function != "main.hot" || tb.Rows[1].Function != attrib.KernelFrame || tb.Rows[1].Module != KernelModule {
		t.Errorf("rows = %+v", tb.Rows)
	}
	if tb.Rows[0].Comm != "" {
		t.Errorf("nil comm func gave comm %q", tb.Rows[0].Comm)
	}
	tb = Aggregate([]attrib.Sample{{TGID: 10, Weight: 1}}, sym, nil, Options{})
	if tb.Rows[0].Function != attrib.UnknownFrame {
		t.Errorf("empty stack row = %+v", tb.Rows[0])
	}

	// Ties break by pid, then name: output is stable.
	tb = Aggregate([]attrib.Sample{
		{TGID: 20, User: []uint64{aHot}, Weight: 1},
		{TGID: 10, User: []uint64{aWarm}, Weight: 1},
		{TGID: 10, User: []uint64{aHot}, Weight: 1},
	}, sym, nil, Options{})
	order := ""
	for _, r := range tb.Rows {
		order += fmt.Sprintf("%d/%s ", r.PID, r.Function)
	}
	if order != "10/main.hot 10/main.warm 20/main.hot " {
		t.Errorf("tie order = %q", order)
	}
	// Same function name in two modules stays two rows.
	two := fakeSym{1: {"f", "a.so"}, 2: {"f", "b.so"}}
	tb = Aggregate([]attrib.Sample{{TGID: 1, User: []uint64{1}, Weight: 1}, {TGID: 1, User: []uint64{2}, Weight: 1}}, two, nil, Options{})
	if len(tb.Rows) != 2 || tb.Rows[0].Module != "a.so" {
		t.Errorf("module split rows = %+v", tb.Rows)
	}

	// Nothing at all: no rows, no division by zero.
	tb = Aggregate(nil, sym, comm, Options{})
	if len(tb.Rows) != 0 || tb.Weight != 0 {
		t.Errorf("empty = %+v", tb)
	}
	// Saturating weights.
	tb = Aggregate([]attrib.Sample{
		{TGID: 1, User: []uint64{aHot}, Weight: math.MaxUint64},
		{TGID: 1, User: []uint64{aHot}, Weight: math.MaxUint64},
	}, sym, nil, Options{})
	if tb.Weight != math.MaxUint64 || tb.Rows[0].SelfWeight != math.MaxUint64 {
		t.Errorf("saturation: %+v", tb)
	}
}

// A program with many processes has the shares it would have as one process.
func TestAggregateByProgram(t *testing.T) {
	name := func(pid uint32) string { return []string{"cc1", "sh"}[pid%2] }
	var many, one []attrib.Sample
	for pid := uint32(2); pid < 12; pid++ {
		for i, leaf := range []uint64{aHot, aWarm} {
			s := attrib.Sample{TGID: pid, User: []uint64{leaf, rLoop, rMain}, Weight: uint64(10*pid) + uint64(i)}
			many = append(many, s)
			s.TGID = pid % 2
			one = append(one, s)
		}
	}
	got, want := Aggregate(many, sym, name, Options{ByProgram: true}), Aggregate(one, sym, name, Options{})
	if len(got.Rows) != 8 || got.Functions != 8 {
		t.Fatalf("rows: %+v", got.Rows)
	}
	for i, g := range got.Rows {
		w := want.Rows[i]
		w.PID, w.Processes = 0, 5
		if g != w {
			t.Errorf("row %d = %+v, want %+v", i, g, w)
		}
	}
	if r := Aggregate(many[:1], sym, name, Options{ByProgram: true}).Rows[0]; r.PID != 2 || r.Processes != 1 {
		t.Errorf("a program with one process keeps its pid: %+v", r)
	}
}

func TestProcComm(t *testing.T) {
	c := ProcComm(fstest.MapFS{"proc/7/comm": {Data: []byte("busyloop\n")}})
	if got := c(7); got != "busyloop" {
		t.Errorf("comm(7) = %q", got)
	}
	if got := c(8); got != "?" {
		t.Errorf("comm of a gone process = %q, want ?", got)
	}
}

type noAccess struct{ fstest.MapFS }

func (noAccess) ReadLink(string) (string, error) { return "", fs.ErrPermission }

func TestProcFile(t *testing.T) {
	proc := fstest.MapFS{
		"proc/2/comm": {Data: []byte("kthreadd\n")},
		"proc/7/exe":  {Data: []byte("/usr/bin/app (deleted)"), Mode: fs.ModeSymlink},
		"proc/8/exe":  {Data: []byte("/tmp/\x1b]0;hello\a"), Mode: fs.ModeSymlink},
	}
	for pid, want := range map[uint32]string{2: "", 7: "/usr/bin/app (deleted)", 8: "/tmp/?]0;hello?", 9: ""} {
		if got := ProcFile(proc)(pid); got != want {
			t.Errorf("the file of %d = %q, want %q", pid, got, want)
		}
	}
	if got := ProcFile(noAccess{proc})(7); got != "?" {
		t.Errorf("without the right to read it: %q, want ?", got)
	}
}
