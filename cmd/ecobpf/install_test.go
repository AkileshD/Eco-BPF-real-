package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/calibrate"
	"github.com/AkileshD/Eco-BPF-real-/internal/install"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
)

// fakeSystem is a machine in a temporary folder. Its systemctl does what systemd would:
// restart stops the running `ecobpf serve` and starts it with the installed config.
type fakeSystem struct {
	t    *testing.T
	root string
	stop func()
	dead bool // restart starts nothing, like a service that fails at once
}

func newFakeSystem(t *testing.T) *fakeSystem {
	f := &fakeSystem{t: t, root: t.TempDir(), stop: func() {}}
	realHost, realOK, realIdle, realTimeout, realCtx := installHost, installable, idleTime, startTimeout, serveContext
	t.Cleanup(func() {
		f.stop()
		installHost, installable, idleTime, startTimeout, serveContext = realHost, realOK, realIdle, realTimeout, realCtx
	})
	installHost = install.Host{Root: f.root, Systemctl: f.systemctl}
	installable = func() error { return nil }
	idleTime = 300 * time.Millisecond
	startTimeout = 5 * time.Second
	return f
}

func (f *fakeSystem) systemctl(args ...string) error {
	switch args[0] {
	case "restart", "disable":
		f.stop()
		f.stop = func() {}
	}
	if args[0] != "restart" || f.dead {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	serveContext = func() (context.Context, context.CancelFunc) { return ctx, cancel }
	done := make(chan int, 1)
	var log bytes.Buffer
	serve := []string{"serve", "-config", installHost.Path(install.Config), "-calibration", installHost.Path(install.Calibration)}
	if cfg, _ := os.ReadFile(installHost.Path(install.Config)); strings.Contains(string(cfg), `"history": "`+install.History) {
		serve = append(serve, "-history", installHost.Path(install.History))
	}
	go func() { done <- run(serve, &log, &log) }()
	f.stop = func() {
		cancel()
		if code := <-done; code != 0 {
			f.t.Errorf("serve exited %d:\n%s", code, log.String())
		}
	}
	return nil
}

func (f *fakeSystem) files() []string {
	var out []string
	filepath.Walk(f.root, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			out = append(out, strings.TrimPrefix(p, f.root))
		}
		return nil
	})
	return out
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func runCLI(args ...string) (stdout, stderr string, code int) {
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return out.String(), errOut.String(), code
}

// One command to a working service, a second one changes a setting, a third removes it.
func TestInstallCommand(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	f := newFakeSystem(t)
	addr := freeAddr(t)

	out, errOut, code := runCLI("install", "-addr", addr, "-interval", "100ms", "-keep", "5")
	if code != 0 {
		t.Fatalf("install: exit %d\n%s\n%s", code, out, errOut)
	}
	for _, want := range []string{"event cpu-clock on 2 CPUs", "energy:   script\n", "calibration.json)", "http://" + addr + "/\n", "ecobpf uninstall"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut, "measuring idle power") {
		t.Errorf("the idle baseline was not measured:\n%s", errOut)
	}
	cfg, _ := os.ReadFile(installHost.Path(install.Config))
	for _, want := range []string{`"addr": "` + addr + `"`, `"interval": "100ms"`, `"keep": 5`, `"calibration": "/etc/ecobpf/calibration.json"`, `"history": "/var/lib/ecobpf"`} {
		if !strings.Contains(string(cfg), want) {
			t.Errorf("config lacks %s:\n%s", want, cfg)
		}
	}

	out, errOut, code = runCLI("install", "-keep", "7") // the address and the baseline stay
	cfg, _ = os.ReadFile(installHost.Path(install.Config))
	if code != 0 || !strings.Contains(out, "http://"+addr+"/\n") || strings.Contains(errOut, "measuring") ||
		!strings.Contains(string(cfg), `"keep": 7`) || !strings.Contains(string(cfg), `"interval": "100ms"`) {
		t.Errorf("update: exit %d\n%s\n%s\n%s", code, out, errOut, cfg)
	}

	// Idle watts of an earlier install stay, too, until a calibration file is given.
	out, _, _ = runCLI("install", "-idle-watts", "3.5") // Red Hat's sudo has no /usr/local/bin in PATH
	if !strings.Contains(out, "3.50 W (-idle-watts)") || !strings.Contains(out, "then: sudo /usr/local/bin/ecobpf install -calibration /etc/ecobpf/calibration.json") {
		t.Errorf("install with idle watts:\n%s", out)
	}
	other := getenv
	getenv = func(k string) string {
		if k == "PATH" {
			return "/usr/sbin:/usr/local/bin:/bin"
		}
		return other(k)
	}
	if out, _, _ = runCLI("install", "-keep", "7"); !strings.Contains(out, "3.50 W (-idle-watts)") || !strings.Contains(out, "sudo ecobpf uninstall") {
		t.Errorf("the idle watts have not stayed:\n%s", out)
	}
	out, _, _ = runCLI("install", "-calibration", installHost.Path(install.Calibration))
	if !strings.Contains(out, "calibration.json)") || !strings.Contains(out, "calibration.json, then restart") {
		t.Errorf("the calibration file does not count:\n%s", out)
	}

	if _, errOut, code := runCLI("install", "-history", "/srv/h"); code != 1 || !strings.Contains(errOut, "can only write to /var/lib/ecobpf") {
		t.Errorf("a folder the service can't write to: exit %d\n%s", code, errOut)
	}
	if _, errOut, code := runCLI("install", "-history", ""); code != 0 {
		t.Errorf("install without a history: exit %d\n%s", code, errOut)
	}
	runCLI("install", "-keep", "8") // and it stays off
	if cfg, _ = os.ReadFile(installHost.Path(install.Config)); !strings.Contains(string(cfg), `"history": ""`) {
		t.Errorf("the history is on again:\n%s", cfg)
	}

	out, errOut, code = runCLI("uninstall")
	if code != 0 || strings.Count(out, "removed ") != 5 || !strings.Contains(out, "removed "+install.History+" (") || len(f.files()) != 0 {
		t.Errorf("uninstall: exit %d\n%s\n%s\nleft: %v", code, out, errOut, f.files())
	}
	if out, _, code = runCLI("uninstall"); code != 0 || !strings.Contains(out, "nothing to remove") {
		t.Errorf("second uninstall: exit %d\n%s", code, out)
	}
}

// A mock source is named as such, and is not calibrated (it has no idle power).
func TestInstallMock(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, nil)
	newFakeSystem(t)
	out, errOut, code := runCLI("install", "-addr", freeAddr(t), "-interval", "100ms", "-mock-watts", "20", "-idle-watts", "5")
	if code != 0 || !strings.Contains(out, "MOCK, 20 W made up") || !strings.Contains(out, "5.00 W (-idle-watts)") || strings.Contains(errOut, "measuring") {
		t.Errorf("exit %d\n%s\n%s", code, out, errOut)
	}
}

// What can't work is refused before anything is written.
func TestInstallRefuses(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	own, other := filepath.Join(t.TempDir(), "own.json"), filepath.Join(t.TempDir(), "calibration.json")
	if err := os.WriteFile(own, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := calibrate.Save(other, calibrate.Calibration{Version: calibrate.SchemaVersion, Watts: 15, Source: "mock"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		prep func()
		args []string
		code int
		want string
	}{
		{"not root", func() { installable = func() error { return os.ErrPermission } }, nil, 1, "run it as root"},
		{"no eBPF", func() {
			openSampler = func(sampler.Config) (sampler.Sampler, error) { return nil, errors.New("no BTF") }
		}, nil, 1, "no BTF"},
		{"port taken", func() {}, []string{"-addr", busy.Addr().String()}, 1, "pick another with -addr"},
		{"own config file", func() {}, []string{"-config", own}, 1, "give its settings as flags"},
		{"calibration file missing", func() {}, []string{"-calibration", "/no/such/file"}, 1, "/no/such/file"},
		{"calibration of made-up watts", func() {}, []string{"-calibration", other}, 1, "was taken from mock, and the energy comes from script"},
		{"bad flag", func() {}, []string{"-keep", "0"}, 2, "-keep must be >= 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
			f := newFakeSystem(t)
			tc.prep()
			args := append([]string{"install", "-addr", freeAddr(t)}, tc.args...)
			out, errOut, code := runCLI(args...)
			if code != tc.code || !strings.Contains(errOut, tc.want) {
				t.Errorf("exit %d, want %d and %q\n%s\n%s", code, tc.code, tc.want, out, errOut)
			}
			if len(f.files()) != 0 {
				t.Errorf("written anyway: %v", f.files())
			}
		})
	}
}

// A service that does not come up is an error, and says how to remove it.
func TestInstallServiceDead(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	f := newFakeSystem(t)
	f.dead, startTimeout = true, 300*time.Millisecond
	_, errOut, code := runCLI("install", "-addr", freeAddr(t), "-interval", "100ms", "-idle-watts", "1")
	if code != 1 || !strings.Contains(errOut, "does not answer") || !strings.Contains(errOut, "ecobpf uninstall") {
		t.Errorf("exit %d\n%s", code, errOut)
	}
}

func TestLocalAddr(t *testing.T) {
	for in, want := range map[string]string{
		"127.0.0.1:7070": "127.0.0.1:7070", ":7070": "127.0.0.1:7070", "0.0.0.0:80": "127.0.0.1:80",
		"[::]:80": "127.0.0.1:80", "10.0.0.5:80": "10.0.0.5:80", "myhost:80": "myhost:80",
	} {
		if got := localAddr(in); got != want {
			t.Errorf("localAddr(%q) = %q, want %q", in, got, want)
		}
	}
}
