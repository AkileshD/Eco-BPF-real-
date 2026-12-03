package top

import (
	"debug/elf"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// TestBusyloopThroughResolver runs Aggregate with the real symbol.Resolver on the real
// busyloop binary (cross-built to linux/amd64), behind a fake /proc. Stacks are built
// the way the kernel reports them: the leaf is an address inside main.hot or main.warm,
// the caller frame is a return address. The one used for main.round is the entry of the
// next function, the worst case: as is, it does not name main.round; minus one, it does.
func TestBusyloopThroughResolver(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "busyloop")
	cmd := exec.Command("go", "build", "-o", bin, "../../demo/busyloop")
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build busyloop: %v\n%s", err, out)
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	f, err := elf.Open(bin)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	syms, err := f.Symbols()
	if err != nil {
		t.Fatal(err)
	}
	fn := map[string]elf.Symbol{}
	for _, s := range syms {
		fn[s.Name] = s
	}
	for _, name := range []string{"main.hot", "main.warm", "main.round", "main.main"} {
		if _, ok := fn[name]; !ok {
			t.Fatalf("%s not in the symbol table", name)
		}
	}

	// /proc/<pid>/maps as the loader maps the PT_LOAD segments (non-PIE: no bias).
	const pid, path = 4242, "/usr/local/bin/busyloop"
	var maps strings.Builder
	for _, p := range f.Progs {
		if p.Type == elf.PT_LOAD && p.Flags&elf.PF_X != 0 {
			fmt.Fprintf(&maps, "%x-%x r-xp %08x fd:01 77 %s\n",
				p.Vaddr&^0xfff, (p.Vaddr+p.Memsz+0xfff)&^0xfff, p.Off&^0xfff, path)
		}
	}
	res := symbol.New(fstest.MapFS{
		fmt.Sprintf("proc/%d/maps", pid):         {Data: []byte(maps.String())},
		fmt.Sprintf("proc/%d/root%s", pid, path): {Data: data},
		fmt.Sprintf("proc/%d/comm", pid):         {Data: []byte("busyloop\n")},
	}, symbol.Config{})

	// The first function after main.round: its entry is where a return address points
	// when main.round's call is its last instruction.
	retRound := uint64(0)
	for _, s := range syms {
		if elf.ST_TYPE(s.Info) == elf.STT_FUNC && s.Value > fn["main.round"].Value && (retRound == 0 || s.Value < retRound) {
			retRound = s.Value
		}
	}
	if name, _, _ := res.Resolve(pid, retRound); name == "main.round" {
		t.Fatalf("test setup: 0x%x already names main.round", retRound)
	}
	retMain := fn["main.main"].Value + 0x20
	stack := func(leaf string) []uint64 {
		return []uint64{fn[leaf].Value + 4, retRound, retMain}
	}
	samples := []attrib.Sample{
		{TGID: pid, PID: pid, User: stack("main.hot"), Weight: 700},
		{TGID: pid, PID: pid, User: stack("main.warm"), Weight: 300},
	}
	tb := Aggregate(samples, res, ProcComm(fstest.MapFS{
		fmt.Sprintf("proc/%d/comm", pid): {Data: []byte("busyloop\n")},
	}), Options{Comm: "busyloop"})

	want := map[string][2]float64{
		"main.hot":   {70, 70},
		"main.warm":  {30, 30},
		"main.round": {0, 100},
		"main.main":  {0, 100},
	}
	if len(tb.Rows) != len(want) {
		t.Fatalf("rows = %+v", tb.Rows)
	}
	for _, r := range tb.Rows {
		w, ok := want[r.Function]
		if !ok {
			t.Errorf("unexpected row %+v", r)
			continue
		}
		if !near(r.SelfPct, w[0]) || !near(r.TotalPct, w[1]) || r.Module != path || r.Comm != "busyloop" {
			t.Errorf("%+v, want self %v%% total %v%%", r, w[0], w[1])
		}
	}
	if tb.Rows[0].Function != "main.hot" {
		t.Errorf("top row = %+v, want main.hot", tb.Rows[0])
	}
}
