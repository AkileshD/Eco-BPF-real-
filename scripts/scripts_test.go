// Package scripts holds the repo's shell and Python tools; it has no Go code. This
// test runs their checks from `go test ./...`, so `make check` and CI cover them: the
// Python unit tests of the Victus runner's pass/fail checks, of the energy git blame and of
// the check for pull requests, and a syntax check of every shell script.
package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// readScripts opens every script. `go test` repeats a passed test only when a file that
// the test itself opened has changed; it can't see what python3 or bash read.
func readScripts(t *testing.T) {
	t.Helper()
	files, _ := filepath.Glob("*.*")
	for _, f := range files {
		if _, err := os.ReadFile(f); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVictusCheckPy(t *testing.T) { runPython(t, "victus_check_test.py") }

func TestBlamePy(t *testing.T) { runPython(t, "blame_test.py") }

func TestPRCheckPy(t *testing.T) { runPython(t, "prcheck_test.py") }

func runPython(t *testing.T, file string) {
	t.Helper()
	readScripts(t)
	py, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("ECOBPF_REQUIRE_PYTHON") != "" {
			t.Fatal("python3 not found and ECOBPF_REQUIRE_PYTHON is set")
		}
		t.Skip("python3 not found")
	}
	cmd := exec.Command(py, "-B", file)
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", file, err, out)
	}
}

func TestShellSyntax(t *testing.T) {
	readScripts(t)
	for _, s := range []struct{ shell, file string }{{"bash", "victus.sh"}, {"sh", "doctor.sh"}} {
		sh, err := exec.LookPath(s.shell)
		if err != nil {
			t.Logf("%s not found; %s not checked", s.shell, s.file)
			continue
		}
		if out, err := exec.Command(sh, "-n", s.file).CombinedOutput(); err != nil {
			t.Errorf("%s -n %s: %v\n%s", s.shell, s.file, err, out)
		}
	}
}
