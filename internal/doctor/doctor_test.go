package doctor

import (
	"bytes"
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
	}
}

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
	return Env{GOOS: "linux", GOARCH: "amd64", EUID: euid, FS: fsys}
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
		{"old kernel", func() fs.FS {
			m := goodLinux()
			m[pathOSRelease] = &fstest.MapFile{Data: []byte("5.4.0-150-generic\n")}
			return m
		}, 0, "kernel", Warn, "need 5.15+"},
		{"kernel 5.15 exactly", func() fs.FS {
			m := goodLinux()
			m[pathOSRelease] = &fstest.MapFile{Data: []byte("5.15.0-91-generic\n")}
			return m
		}, 0, "kernel", OK, "5.15.0"},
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

func TestNotLinux(t *testing.T) {
	checks := Run(Env{GOOS: "darwin", GOARCH: "arm64", EUID: 501, FS: fstest.MapFS{}})
	if len(checks) != 7 {
		t.Fatalf("got %d checks, want 7", len(checks))
	}
	var out bytes.Buffer
	Write(&out, checks)
	if !strings.Contains(out.String(), "no RAPL (not Linux)") {
		t.Errorf("output lacks %q:\n%s", "no RAPL (not Linux)", out.String())
	}
	if s, _ := statusOf(t, checks, "platform"); s != Warn {
		t.Errorf("platform = %s, want WARN", s)
	}
}
