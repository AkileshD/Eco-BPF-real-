package symbol

import (
	"debug/elf"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

// testProgram is the Go program the ELF tests build. Its functions are noinline so
// they exist as real symbols at fixed addresses.
const testProgram = `package main

type worker struct{ n int }

//go:noinline
func burnCPU(n int) int {
	s := 0
	for i := 0; i < n; i++ {
		s += i * i
	}
	return s
}

//go:noinline
func (w *worker) step() int { w.n++; return burnCPU(w.n) }

func main() {
	w := &worker{}
	println(burnCPU(1000) + w.step())
}
`

// knownFuncs are functions of testProgram that every build must resolve.
var knownFuncs = []string{"main.burnCPU", "main.(*worker).step", "main.main"}

// variant is one way of building testProgram. All are linux/amd64 ELF, cross-compiled,
// so the tests run the same on the Mac and on Linux.
type variant struct {
	name  string
	flags []string
	// symbolsFrom names the unstripped variant whose .symtab gives the expected
	// addresses (stripping does not move code; TestStrippedKeepsLayout checks that).
	symbolsFrom string
	cgo         bool // needs a C compiler for linux/amd64
}

var variants = []variant{
	{name: "exe", flags: nil, symbolsFrom: "exe"},
	{name: "stripped", flags: []string{"-ldflags=-s -w"}, symbolsFrom: "exe"},
	{name: "pie", flags: []string{"-buildmode=pie"}, symbolsFrom: "pie"},
	{name: "pie-stripped", flags: []string{"-buildmode=pie", "-ldflags=-s -w"}, symbolsFrom: "pie"},
}

// testBuildID is the build ID of the next two, a stripped program and its debug file.
const testBuildID = "c0ffee00112233445566778899aabbccddeeff01"

var debugVariants = []variant{
	{name: "id-stripped", flags: []string{"-buildmode=pie", "-ldflags=-s -w -B=0x" + testBuildID}, symbolsFrom: "id"},
	{name: "id", flags: []string{"-buildmode=pie", "-ldflags=-B=0x" + testBuildID}, symbolsFrom: "id"},
	{name: "other-id", flags: []string{"-buildmode=pie", "-ldflags=-B=0xc0ffee00"}, symbolsFrom: "other-id"},
}

// externalVariants are linked by the system's C toolchain, like most distribution
// packages: C start-up code comes before the Go code. Linux only (TestExternalLinker).
var externalVariants = []variant{
	{name: "ext", flags: []string{"-ldflags=-linkmode=external"}, symbolsFrom: "ext", cgo: true},
	{name: "ext-stripped", flags: []string{"-ldflags=-linkmode=external -s -w"}, symbolsFrom: "ext", cgo: true},
	{name: "ext-pie", flags: []string{"-buildmode=pie", "-ldflags=-linkmode=external"}, symbolsFrom: "ext-pie", cgo: true},
	{name: "ext-pie-stripped", flags: []string{"-buildmode=pie", "-ldflags=-linkmode=external -s -w"}, symbolsFrom: "ext-pie", cgo: true},
}

var (
	buildDir  string
	buildMu   sync.Mutex
	buildDone = map[string]string{}
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ecobpf-symbol-test")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	buildDir = dir
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// buildVariant builds testProgram once per variant (per test run) and returns its path.
func buildVariant(t *testing.T, name string) string {
	t.Helper()
	buildMu.Lock()
	defer buildMu.Unlock()
	if p, ok := buildDone[name]; ok {
		return p
	}
	all := slices.Concat(variants, externalVariants, debugVariants)
	i := slices.IndexFunc(all, func(v variant) bool { return v.name == name })
	if i < 0 {
		t.Fatalf("no variant %q", name)
	}
	v, cgo := all[i], "CGO_ENABLED=0"
	if v.cgo {
		cgo = "CGO_ENABLED=1"
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go tool not on PATH: %v", err)
	}
	src := filepath.Join(buildDir, "main.go")
	if err := os.WriteFile(src, []byte(testProgram), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(buildDir, name)
	args := append([]string{"build", "-o", out}, v.flags...)
	cmd := exec.Command(goTool, append(args, "main.go")...)
	cmd.Dir = buildDir
	cmd.Env = append(os.Environ(), cgo, "GOOS=linux", "GOARCH=amd64",
		"GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", name, err, b)
	}
	buildDone[name] = out
	return out
}

// funcSym reads a function's address and size straight from a binary's .symtab with
// debug/elf, independently of the code under test.
func funcSym(t *testing.T, binPath, name string) (addr, size uint64) {
	t.Helper()
	f, err := elf.Open(binPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	syms, err := f.Symbols()
	if err != nil {
		t.Fatalf("%s: %v", binPath, err)
	}
	for _, s := range syms {
		if s.Name == name {
			return s.Value, s.Size
		}
	}
	t.Fatalf("%s: no symbol %q", binPath, name)
	return 0, 0
}

// expectedFuncs returns name -> (addr, size) for knownFuncs in a variant.
func expectedFuncs(t *testing.T, v variant) map[string][2]uint64 {
	ref := buildVariant(t, v.symbolsFrom)
	out := map[string][2]uint64{}
	for _, n := range knownFuncs {
		a, s := funcSym(t, ref, n)
		if s == 0 {
			t.Fatalf("%s has size 0", n)
		}
		out[n] = [2]uint64{a, s}
	}
	return out
}
