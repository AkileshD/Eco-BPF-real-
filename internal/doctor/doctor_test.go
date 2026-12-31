package doctor

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/AkileshD/Eco-BPF-real-/internal/rapl"
)

// pathRAPLDir is the usual package-0 zone; doctor itself does not assume it.
const pathRAPLDir = rapl.PowercapDir + "/intel-rapl:0"

// addZone adds a powercap zone to a fake tree.
func addZone(m fstest.MapFS, dir, name string) {
	f := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	d := rapl.PowercapDir + "/" + dir
	m[d+"/name"] = f(name + "\n")
	m[d+"/energy_uj"] = f("1000\n")
	m[d+"/max_energy_range_uj"] = f("262143328850\n")
}

// goodLinux is a fake root of a machine where every check passes.
func goodLinux() fstest.MapFS {
	f := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	return fstest.MapFS{
		pathOSRelease:                        f("6.8.0-45-generic\n"),
		pathRAPLDir + "/energy_uj":           f("123456\n"),
		pathRAPLDir + "/name":                f("package-0\n"),
		pathRAPLDir + "/max_energy_range_uj": f("262143328850\n"),
		pathParanoid:                         f("2\n"),
		pathBTF:                              f("btf"),
		pathCPUInfo:                          f("processor\t: 0\nvendor_id\t: GenuineIntel\n"),
		pathPMUs + "/cpu/type":               f("4\n"),
		pathMaxRate:                          f("100000\n"),
		pathKptr:                             f("0\n"),
		pathKallsyms:                         f(kallsymsVisible),
		"sys/fs/cgroup/cgroup.controllers":   f("cpu memory\n"),
	}
}

// Real kallsyms starts with per-CPU symbols at address 0 even when addresses are
// visible; the first text symbol decides.
const (
	kallsymsVisible = "0000000000000000 A fixed_percpu_data\n0000000000000000 A __per_cpu_start\nffffffff81000000 T _stext\nffffffff81000040 t startup_64\n"
	kallsymsHidden  = "0000000000000000 A fixed_percpu_data\n0000000000000000 T _stext\n0000000000000000 t startup_64\n"
)

// denyFS wraps a MapFS and refuses to open one path, like a root-only sysfs file.
type denyFS struct {
	fstest.MapFS
	deny string
}

func (d denyFS) Open(name string) (fs.File, error) {
	if name == d.deny {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrPermission}
	}
	return d.MapFS.Open(name)
}

// ReadFile must go through Open, or MapFS.ReadFile would bypass the denial.
func (d denyFS) ReadFile(name string) ([]byte, error) {
	f, err := d.Open(name)
	if err != nil {
		return nil, err
	}
	f.Close()
	return d.MapFS.ReadFile(name)
}

// statusOf returns the status and detail of the named check.
func statusOf(t *testing.T, checks []Check, name string) (Status, string) {
	t.Helper()
	for _, c := range checks {
		if c.Name == name {
			return c.Status, c.Detail
		}
	}
	t.Fatalf("no check named %q", name)
	return "", ""
}

func linuxEnv(fsys fs.FS, euid int) Env {
	fine := func(bool) error { return nil }
	return Env{GOOS: "linux", GOARCH: "amd64", EUID: euid, FS: fsys, Cycles: func() error { return nil }, Load: fine}
}

func TestAllOKAsRoot(t *testing.T) {
	for _, c := range Run(linuxEnv(goodLinux(), 0)) {
		if c.Status != OK {
			t.Errorf("%s = %s (%s), want OK", c.Name, c.Status, c.Detail)
		}
	}
}

func TestChecks(t *testing.T) {
	tests := []struct {
		name       string
		fsys       func() fs.FS
		euid       int
		check      string
		want       Status
		wantDetail string
	}{
		{"rapl readable shows name and range", func() fs.FS { return goodLinux() }, 0, "rapl", OK, "package-0"},
		{"rapl not readable", func() fs.FS {
			return denyFS{goodLinux(), pathRAPLDir + "/energy_uj"}
		}, 1000, "rapl", Warn, "not readable"},
		{"rapl absent", func() fs.FS {
			m := goodLinux()
			for _, f := range []string{"energy_uj", "name", "max_energy_range_uj"} {
				delete(m, pathRAPLDir+"/"+f)
			}
			return m
		}, 0, "rapl", Missing, "no package-N zone"},
		{"package zone without energy_uj", func() fs.FS {
			m := goodLinux()
			delete(m, pathRAPLDir+"/energy_uj")
			return m
		}, 0, "rapl", Warn, "energy_uj"},
		// The bug M1 fixed: doctor read intel-rapl:0 whatever it was.
		{"psys at :0, package at :1", func() fs.FS {
			m := goodLinux()
			addZone(m, "intel-rapl:0", "psys")
			addZone(m, "intel-rapl:1", "package-0")
			return m
		}, 0, "rapl", OK, "package-0 readable (/sys/class/powercap/intel-rapl:1)"},
		{"only psys", func() fs.FS {
			m := goodLinux()
			addZone(m, "intel-rapl:0", "psys")
			return m
		}, 0, "rapl", Missing, "no package-N zone"},
		{"mmio duplicate skipped", func() fs.FS {
			m := goodLinux()
			addZone(m, "intel-rapl-mmio:0", "package-0")
			return m
		}, 0, "rapl", OK, "package-0 readable (/sys/class/powercap/intel-rapl:0)"},
		{"two packages", func() fs.FS {
			m := goodLinux()
			addZone(m, "intel-rapl:1", "package-1")
			return m
		}, 0, "rapl", OK, "package-0+package-1"},
		{"zero range", func() fs.FS {
			m := goodLinux()
			m[pathRAPLDir+"/max_energy_range_uj"] = &fstest.MapFile{Data: []byte("0\n")}
			return m
		}, 0, "rapl", Warn, "range"},
		{"not root", func() fs.FS { return goodLinux() }, 1000, "root", Warn, "euid 1000"},
		{"paranoid 2 non-root", func() fs.FS { return goodLinux() }, 1000, "perf_event_paranoid", Warn, ">1"},
		{"paranoid 1", func() fs.FS {
			m := goodLinux()
			m[pathParanoid] = &fstest.MapFile{Data: []byte("1\n")}
			return m
		}, 1000, "perf_event_paranoid", OK, "1"},
		{"a number that says little, RHEL 8", func() fs.FS {
			m := goodLinux()
			m[pathOSRelease] = &fstest.MapFile{Data: []byte("4.18.0-553.201.1.el8_10.x86_64\n")}
			return m
		}, 0, "kernel", OK, "4.18.0-553"},
		{"no btf", func() fs.FS {
			m := goodLinux()
			delete(m, pathBTF)
			return m
		}, 0, "btf", Missing, "CO-RE"},
		{"amd", func() fs.FS {
			m := goodLinux()
			m[pathCPUInfo] = &fstest.MapFile{Data: []byte("vendor_id : AuthenticAMD\n")}
			return m
		}, 0, "cpu vendor", Warn, "AuthenticAMD"},
		{"empty proc", func() fs.FS { return fstest.MapFS{} }, 0, "cpu vendor", Missing, "cannot read"},
		{"no cgroups", func() fs.FS { return fstest.MapFS{} }, 0, "cgroups", Warn, "have no names"},
		{"only version 1, RHEL 8", func() fs.FS {
			return fstest.MapFS{"sys/fs/cgroup/systemd/tasks": {}}
		}, 0, "cgroups", OK, "version 1 in /sys/fs/cgroup/systemd"},
		{"both versions, Ubuntu 20.04", func() fs.FS {
			return fstest.MapFS{"sys/fs/cgroup/unified/cgroup.controllers": {}}
		}, 0, "cgroups", OK, "/sys/fs/cgroup/unified"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, detail := statusOf(t, Run(linuxEnv(tc.fsys(), tc.euid)), tc.check)
			if got != tc.want || !strings.Contains(detail, tc.wantDetail) {
				t.Errorf("%s = %s %q, want %s containing %q", tc.check, got, detail, tc.want, tc.wantDetail)
			}
		})
	}
}

// An old kernel may take all of the agent's programs, only the main one, or none.
func TestOldKernels(t *testing.T) {
	verifier := errors.New("load program: permission denied: variable stack access")
	denied := fmt.Errorf("load program: %w", fs.ErrPermission)
	for _, tc := range []struct {
		name, release    string
		euid             int
		main, requests   error
		kernel, programs Status
		detail           string
	}{
		{"Debian 11", "5.10.0-32-amd64", 0, nil, nil, OK, OK, "also those for -requests"},
		{"Ubuntu 20.04", "5.4.0-216-generic", 0, nil, verifier, Warn, Warn, "without -requests and -xray"},
		{"Debian 10", "4.19.0-27-amd64", 0, verifier, verifier, Warn, Missing, "variable stack access"},
		{"not root", "6.8.0-45-generic", 1000, denied, denied, OK, Warn, "run as root"},
		{"root, but the kernel says no", "6.8.0-45-generic", 0, denied, denied, OK, Missing, "does not take"},
	} {
		m := goodLinux()
		m[pathOSRelease] = &fstest.MapFile{Data: []byte(tc.release + "\n")}
		env := linuxEnv(m, tc.euid)
		env.Load = func(requests bool) error {
			if requests {
				return tc.requests
			}
			return tc.main
		}
		checks := Run(env)
		if got, detail := statusOf(t, checks, "kernel"); got != tc.kernel {
			t.Errorf("%s: kernel = %s %q, want %s", tc.name, got, detail, tc.kernel)
		}
		if got, detail := statusOf(t, checks, "ebpf"); got != tc.programs || !strings.Contains(detail, tc.detail) {
			t.Errorf("%s: ebpf = %s %q, want %s with %q", tc.name, got, detail, tc.programs, tc.detail)
		}
	}
}

func TestNotLinux(t *testing.T) {
	checks := Run(Env{GOOS: "darwin", GOARCH: "arm64", EUID: 501, FS: fstest.MapFS{}})
	if len(checks) != 12 {
		t.Fatalf("got %d checks, want 12", len(checks))
	}
	var out bytes.Buffer
	Write(&out, checks)
	if !strings.Contains(out.String(), "\nsummary: not Linux") {
		t.Errorf("output lacks the not-Linux summary:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "no RAPL (not Linux)") {
		t.Errorf("output lacks %q:\n%s", "no RAPL (not Linux)", out.String())
	}
	if s, _ := statusOf(t, checks, "platform"); s != Warn {
		t.Errorf("platform = %s, want WARN", s)
	}
}

func TestPreflightChecks(t *testing.T) {
	f := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	withFS := func(edit func(m fstest.MapFS)) fs.FS {
		m := goodLinux()
		edit(m)
		return m
	}
	permErr := &fs.PathError{Op: "perf_event_open", Path: "cpu 0", Err: fs.ErrPermission}
	tests := []struct {
		name       string
		fsys       fs.FS
		euid       int
		cycles     func() error
		noProbe    bool
		check      string
		want       Status
		wantDetail string
	}{
		{"pmu cpu with rate", goodLinux(), 0, nil, false, "pmu", OK, "cpu, max sample rate 100000 Hz"},
		{"pmu hybrid", withFS(func(m fstest.MapFS) {
			delete(m, pathPMUs+"/cpu/type")
			m[pathPMUs+"/cpu_core/type"] = f("4\n")
			m[pathPMUs+"/cpu_atom/type"] = f("10\n")
		}), 0, nil, false, "pmu", Warn, "hybrid CPU"},
		{"pmu cpu_core only", withFS(func(m fstest.MapFS) {
			delete(m, pathPMUs+"/cpu/type")
			m[pathPMUs+"/cpu_core/type"] = f("4\n")
		}), 0, nil, false, "pmu", OK, "cpu_core"},
		{"pmu none (VM)", withFS(func(m fstest.MapFS) {
			delete(m, pathPMUs+"/cpu/type")
			delete(m, pathMaxRate)
			m[pathPMUs+"/software/type"] = f("1\n")
		}), 0, nil, false, "pmu", Warn, "falls back to cpu-clock"},
		{"cycles opens", goodLinux(), 0, nil, false, "cycles", OK, "every online CPU"},
		{"cycles not checked", goodLinux(), 0, nil, true, "cycles", Warn, "not checked"},
		{"cycles permission", goodLinux(), 1000, func() error { return permErr }, false, "cycles", Warn, "run as root"},
		{"cycles no PMU", goodLinux(), 0, func() error { return errors.New("perf_event_open cycles on cpu 0: no such file or directory") }, false, "cycles", Warn, "fall back to cpu-clock"},
		{"kallsyms visible", goodLinux(), 0, nil, false, "kallsyms", OK, "kptr_restrict 0, kernel addresses visible"},
		{"kallsyms hidden", withFS(func(m fstest.MapFS) {
			m[pathKptr] = f("1\n")
			m[pathKallsyms] = f(kallsymsHidden)
		}), 1000, nil, false, "kallsyms", Warn, "hidden (kptr_restrict 1, euid 1000)"},
		{"kallsyms missing", withFS(func(m fstest.MapFS) { delete(m, pathKallsyms) }), 0, nil, false, "kallsyms", Missing, "cannot read"},
		{"kallsyms unparsable", withFS(func(m fstest.MapFS) { m[pathKallsyms] = f("zz T _stext\n") }), 0, nil, false, "kallsyms", Warn, "unparsable"},
		{"kallsyms no text symbol", withFS(func(m fstest.MapFS) { m[pathKallsyms] = f("0000000000000000 A x\n") }), 0, nil, false, "kallsyms", Warn, "no text symbol"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := linuxEnv(tc.fsys, tc.euid)
			if tc.cycles != nil {
				env.Cycles = tc.cycles
			}
			if tc.noProbe {
				env.Cycles = nil
			}
			got, detail := statusOf(t, Run(env), tc.check)
			if got != tc.want || !strings.Contains(detail, tc.wantDetail) {
				t.Errorf("%s = %s (%q), want %s containing %q", tc.check, got, detail, tc.want, tc.wantDetail)
			}
		})
	}
}

func TestSummary(t *testing.T) {
	tests := []struct {
		checks []Check
		want   string
	}{
		{[]Check{{"platform", OK, ""}, {"rapl", OK, ""}}, "summary: all 2 checks OK"},
		{[]Check{{"platform", OK, ""}, {"root", Warn, ""}}, "summary: no checks missing, 1 warning; read the WARN lines"},
		{[]Check{{"platform", OK, ""}, {"btf", Missing, ""}, {"pmu", Warn, ""}, {"root", Warn, ""}}, "summary: 1 missing, 2 warnings; fix the MISSING lines first"},
		{[]Check{{"platform", Warn, ""}, {"kernel", Missing, ""}}, "summary: not Linux"},
	}
	for _, tc := range tests {
		if got := Summary(tc.checks); !strings.HasPrefix(got, tc.want) {
			t.Errorf("Summary = %q, want prefix %q", got, tc.want)
		}
	}
}
