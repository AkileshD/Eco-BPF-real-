package install

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// host is a machine in a temporary folder whose systemctl only writes down its calls.
func host(t *testing.T) (Host, *[]string) {
	t.Helper()
	var calls []string
	return Host{Root: t.TempDir(), Systemctl: func(args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}}, &calls
}

// program writes a stand-in for the running executable and returns its path.
func program(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ecobpf")
	if err := os.WriteFile(p, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

// files lists every file under root, as paths from root.
func files(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			out = append(out, strings.TrimPrefix(p, root))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func read(t *testing.T, h Host, file string) string {
	t.Helper()
	b, err := os.ReadFile(h.Path(file))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInstallUpdateUninstall(t *testing.T) {
	h, calls := host(t)
	if h.Installed() {
		t.Error("installed before install")
	}
	if err := h.Install(program(t, "v1"), map[string]string{"addr": "127.0.0.1:7070", "keep": "600"}); err != nil {
		t.Fatal(err)
	}
	if got, want := files(t, h.Root), []string{Config, Unit, Program}; !slices.Equal(got, want) {
		t.Errorf("files %v, want %v", got, want)
	}
	if want := []string{"daemon-reload", "enable --quiet ecobpf.service", "restart ecobpf.service"}; !slices.Equal(*calls, want) {
		t.Errorf("systemctl calls %q, want %q", *calls, want)
	}
	for f, mode := range map[string]os.FileMode{Program: 0o755, Unit: 0o644, Config: 0o644} {
		if fi, err := os.Stat(h.Path(f)); err != nil || fi.Mode().Perm() != mode {
			t.Errorf("%s: mode %v, want %v (%v)", f, fi.Mode(), mode, err)
		}
	}
	if !h.Installed() || read(t, h, Program) != "v1" {
		t.Errorf("installed %v, program %q", h.Installed(), read(t, h, Program))
	}

	// Again, with a newer program and one other setting: an update.
	if err := h.Install(program(t, "v2"), map[string]string{"addr": "127.0.0.1:7071"}); err != nil {
		t.Fatal(err)
	}
	if c := read(t, h, Config); read(t, h, Program) != "v2" || !strings.Contains(c, `"keep": 600`) || !strings.Contains(c, "7071") {
		t.Errorf("after the update: program %q, config\n%s", read(t, h, Program), c)
	}
	// Run from its own place, it does not copy itself onto itself.
	if err := h.Install(h.Path(Program), nil); err != nil || read(t, h, Program) != "v2" {
		t.Errorf("install from place: %v", err)
	}

	os.WriteFile(h.Path(Calibration), []byte("{}"), 0o644)
	*calls = nil
	removed, err := h.Uninstall()
	if err != nil || !slices.Equal(removed, []string{Program, Config, Calibration, Unit}) {
		t.Errorf("removed %v, %v", removed, err)
	}
	if left := files(t, h.Root); len(left) != 0 || h.Installed() {
		t.Errorf("left behind: %v", left)
	}
	if _, err := os.Stat(h.Path("/etc/ecobpf")); err == nil {
		t.Error("the empty config folder is still there")
	}
	if want := []string{"disable --quiet --now ecobpf.service", "reset-failed ecobpf.service", "daemon-reload"}; !slices.Equal(*calls, want) {
		t.Errorf("systemctl calls %q, want %q", *calls, want)
	}
}

// Without a calibration file (mock watts, -idle-watts) the config folder goes too. (A
// cloud run found it left behind.)
func TestUninstallWithoutCalibration(t *testing.T) {
	h, _ := host(t)
	if err := h.Install(program(t, "v1"), nil); err != nil {
		t.Fatal(err)
	}
	if removed, err := h.Uninstall(); err != nil || len(removed) != 3 {
		t.Errorf("removed %v, %v", removed, err)
	}
	if _, err := os.Stat(h.Path("/etc/ecobpf")); !os.IsNotExist(err) {
		t.Errorf("the config folder is still there (%v)", err)
	}
}

// Uninstall leaves files it does not know alone, and can run on a half-done install.
func TestUninstallRemovesTheHistory(t *testing.T) {
	for _, tc := range []struct {
		files []string
		want  string
		left  int
	}{
		{nil, "/var/lib/ecobpf (0 files)", 0},
		{[]string{"20270213T093000.000Z.json.gz", "20270213T093100.000Z.json.gz", "unfinished"}, "/var/lib/ecobpf (2 files)", 0},
		{[]string{"20270213T093000.000Z.json.gz", "mine.txt"}, "", 1}, // the folder stays for the file that is not ours
	} {
		h := Host{Root: t.TempDir(), Systemctl: func(...string) error { return nil }}
		os.MkdirAll(h.Path(History), 0o700)
		for _, f := range tc.files {
			os.WriteFile(h.Path(History+"/"+f), nil, 0o600)
		}
		removed, err := h.Uninstall()
		left, _ := os.ReadDir(h.Path(History))
		if err != nil || strings.Join(removed, ",") != tc.want || len(left) != tc.left {
			t.Errorf("%v: removed %v, %v, left %v", tc.files, removed, err, left)
		}
	}
}

func TestUninstallKeepsOthersFiles(t *testing.T) {
	h, _ := host(t)
	for _, f := range []string{Unit, "/etc/ecobpf/notes.txt"} {
		os.MkdirAll(filepath.Dir(h.Path(f)), 0o755)
		if err := os.WriteFile(h.Path(f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := h.Uninstall()
	if err != nil || !slices.Equal(removed, []string{Unit}) {
		t.Errorf("removed %v, %v", removed, err)
	}
	if left := files(t, h.Root); !slices.Equal(left, []string{"/etc/ecobpf/notes.txt"}) {
		t.Errorf("left: %v", left)
	}
}

// When a step fails, the unit is still there, so `ecobpf uninstall` can clean up.
func TestFailures(t *testing.T) {
	h, _ := host(t)
	broken := errors.New("systemctl: no bus")
	h.Systemctl = func(...string) error { return broken }
	if err := h.Install(program(t, "v1"), nil); !errors.Is(err, broken) || !h.Installed() {
		t.Errorf("install: %v, installed %v", err, h.Installed())
	}
	if _, err := h.Uninstall(); !errors.Is(err, broken) || !h.Installed() {
		t.Errorf("uninstall: %v, installed %v", err, h.Installed())
	}
	h.Systemctl = func(...string) error { return nil }
	os.WriteFile(h.Path(Config), []byte("{broken"), 0o644)
	if err := h.Install(program(t, "v1"), nil); err == nil || !strings.Contains(err.Error(), Config) || read(t, h, Config) != "{broken" {
		t.Errorf("a config file that is not JSON must be named and kept: %v", err)
	}
	if err := h.Install("/no/such/program", nil); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing program: %v", err)
	}
}

// What the unit starts and reads is what this package writes.
func TestUnitMatchesPaths(t *testing.T) {
	for _, want := range []string{"ExecStart=" + Program + " serve -config " + Config + "\n", "WantedBy=multi-user.target\n", "Restart=on-failure\n"} {
		if !strings.Contains(string(unit), want) {
			t.Errorf("unit lacks %q", want)
		}
	}
}
