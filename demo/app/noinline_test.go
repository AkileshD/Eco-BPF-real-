package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/web"
)

// TestVariantsNotInlined guards the //go:noinline convention (M1). EcoBPF names the
// function whose frame a sample lands in; an inlined variant has no frame of its own,
// so its energy would go to the caller and Compare would find nothing. For every
// registered variant, and every goroutine helper of one, it checks that
//   - the compiler does not consider the function inlinable (go build -gcflags=-m), and
//   - the On Campus binary has it as a text symbol under the name EcoBPF reports
//     (go tool nm), i.e. variant.Info.Func.
func TestVariantsNotInlined(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal("go not on PATH:", err)
	}
	var funcs []string
	for _, sw := range web.NewRegistry().Switches() {
		for _, v := range sw.Variants() {
			funcs = append(funcs, v.Func)
			funcs = append(funcs, v.Helpers...) // goroutine helpers are named by EcoBPF too (M2)
		}
	}
	if len(funcs) < 20 {
		t.Fatalf("only %d variants registered: %v", len(funcs), funcs)
	}

	// 1. Inlinability, per package. -m output is replayed from the build cache.
	byPkg := map[string][]string{}
	for _, f := range funcs {
		dot := strings.LastIndex(f, ".")
		if dot < strings.LastIndex(f, "/") {
			t.Fatalf("odd symbol %q", f)
		}
		byPkg[f[:dot]] = append(byPkg[f[:dot]], f[dot+1:])
	}
	for pkg, names := range byPkg {
		for _, name := range inlinable(t, goBin, ".", pkg, names) {
			t.Errorf("%s.%s is inlinable: add //go:noinline above it", pkg, name)
		}
	}

	// 2. The symbol is in the built binary.
	bin := filepath.Join(t.TempDir(), "oncampus")
	if out, err := exec.Command(goBin, "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	out, err := exec.Command(goBin, "tool", "nm", bin).Output()
	if err != nil {
		t.Fatalf("go tool nm: %v", err)
	}
	text := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) >= 3 && f[1] == "T" {
			text[strings.Join(f[2:], " ")] = true
		}
	}
	for _, f := range funcs {
		if !text[f] {
			t.Errorf("%s is not a text symbol in the On Campus binary", f)
		}
	}
}

// inlinable builds pkg (from dir) with -m and returns the names the compiler says it
// can inline. The -m output is replayed from the build cache.
func inlinable(t *testing.T, goBin, dir, pkg string, names []string) []string {
	t.Helper()
	cmd := exec.Command(goBin, "build", "-gcflags="+pkg+"=-m", pkg)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build -m %s: %v\n%s", pkg, err, out)
	}
	var bad []string
	for _, name := range names {
		if regexp.MustCompile(`(?m): can inline ` + regexp.QuoteMeta(name) + `$`).Match(out) {
			bad = append(bad, name)
		}
	}
	return bad
}

// The check must catch a small function without //go:noinline, or a pass means
// nothing (the real variants are too big to inline even without the directive).
func TestInlineCheckCatches(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal("go not on PATH:", err)
	}
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module fixture\n\ngo 1.21\n",
		"f.go": "package fixture\n\nfunc small(x int) int { return x + 1 }\n\n" +
			"//go:noinline\nfunc kept(x int) int { return x + 2 }\n\n" +
			"func smallHelper(x int) int { return small(x) + kept(x) }\n\nvar F = smallHelper\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := inlinable(t, goBin, dir, "fixture", []string{"small", "kept"})
	if len(got) != 1 || got[0] != "small" {
		t.Fatalf("inlinable = %v, want [small] (kept has //go:noinline; smallHelper must not match small)", got)
	}
}
