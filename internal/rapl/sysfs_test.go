package rapl

import (
	"errors"
	"io/fs"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

func file(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s + "\n")} }

// addZone adds a powercap zone directory to m.
func addZone(m fstest.MapFS, dir, name string, energy, maxRange uint64) {
	p := PowercapDir + "/" + dir + "/"
	m[p+"name"] = file(name)
	m[p+"energy_uj"] = file(strconv.FormatUint(energy, 10))
	m[p+"max_energy_range_uj"] = file(strconv.FormatUint(maxRange, 10))
}

func setEnergy(m fstest.MapFS, dir string, energy uint64) {
	m[PowercapDir+"/"+dir+"/energy_uj"] = file(strconv.FormatUint(energy, 10))
}

// laptop is a typical single-package Intel laptop: package, core/uncore subzones,
// and the mmio duplicate of package-0.
func laptop() fstest.MapFS {
	m := fstest.MapFS{}
	addZone(m, "intel-rapl:0", "package-0", 1000, 1_000_000)
	addZone(m, "intel-rapl:0:0", "core", 500, 1_000_000)
	addZone(m, "intel-rapl:0:1", "uncore", 10, 1_000_000)
	addZone(m, "intel-rapl:1", "psys", 9999, 1_000_000)
	addZone(m, "intel-rapl-mmio:0", "package-0", 77, 1_000_000)
	return m
}

func TestSysfsSinglePackage(t *testing.T) {
	m := laptop()
	s, err := NewSysfs(m)
	if err != nil {
		t.Fatal(err)
	}
	if s.Name() != "package-0" || s.MaxRangeUJ() != 1_000_000 {
		t.Fatalf("name %q max %d", s.Name(), s.MaxRangeUJ())
	}
	steps := []struct {
		energy uint64 // raw package-0 counter
		want   uint64 // virtual counter
	}{
		{1000, 0},   // no change since discovery
		{1500, 500}, // +500
		{999_900, 998_900},
		{100, 999_100},    // wrap: +200
		{100_000, 99_000}, // +99_900, virtual counter wraps too
	}
	for i, st := range steps {
		setEnergy(m, "intel-rapl:0", st.energy)
		got, err := s.ReadUJ()
		if err != nil || got != st.want {
			t.Fatalf("step %d: ReadUJ = %d, %v; want %d", i, got, err, st.want)
		}
	}
}

func TestSysfsMultiPackageSums(t *testing.T) {
	m := fstest.MapFS{}
	addZone(m, "intel-rapl:1", "package-1", 0, 2000)
	addZone(m, "intel-rapl:0", "package-0", 900, 1000)
	s, err := NewSysfs(m)
	if err != nil {
		t.Fatal(err)
	}
	if s.Name() != "package-0+package-1" || s.MaxRangeUJ() != 3000 {
		t.Fatalf("name %q max %d", s.Name(), s.MaxRangeUJ())
	}
	setEnergy(m, "intel-rapl:0", 50) // wrap: +150
	setEnergy(m, "intel-rapl:1", 300)
	prev := uint64(0)
	got, err := s.ReadUJ()
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := Delta(prev, got, s.MaxRangeUJ()); d != 450 {
		t.Errorf("delta = %d, want 450 (150 + 300)", d)
	}
}

// A package with two dies has two counters, and none for the whole package.
func TestSysfsDies(t *testing.T) {
	m := fstest.MapFS{}
	addZone(m, "intel-rapl:0", "package-0-die-0", 900, 1000)
	addZone(m, "intel-rapl:0:0", "core", 5, 1000)
	addZone(m, "intel-rapl:1", "package-0-die-1", 0, 1000)
	s, err := NewSysfs(m)
	if err != nil {
		t.Fatal(err)
	}
	setEnergy(m, "intel-rapl:0", 950)
	setEnergy(m, "intel-rapl:1", 7)
	if uj, err := s.ReadUJ(); err != nil || uj != 57 || s.Name() != "package-0-die-0+package-0-die-1" {
		t.Errorf("%s: %d uJ, %v, want 57 from both dies", s.Name(), uj, err)
	}
}

func TestSysfsErrors(t *testing.T) {
	withName := func(name string) fstest.MapFS {
		m := fstest.MapFS{}
		addZone(m, "intel-rapl:0", name, 1, 10)
		return m
	}
	tests := []struct {
		name    string
		fsys    fs.FS
		wantErr error
		wantMsg string
	}{
		{"no powercap dir", fstest.MapFS{}, ErrNoPackage, ""},
		{"only non-package zones", withName("psys"), ErrNoPackage, ""},
		{"only mmio package", func() fs.FS {
			m := fstest.MapFS{}
			addZone(m, "intel-rapl-mmio:0", "package-0", 1, 10)
			return m
		}(), ErrNoPackage, ""},
		{"zero max range", func() fs.FS {
			m := withName("package-0")
			m[PowercapDir+"/intel-rapl:0/max_energy_range_uj"] = file("0")
			return m
		}(), ErrZeroRange, ""},
		{"garbage energy", func() fs.FS {
			m := withName("package-0")
			m[PowercapDir+"/intel-rapl:0/energy_uj"] = file("abc")
			return m
		}(), ErrImplausible, "not a number"},
		{"missing max range", func() fs.FS {
			m := withName("package-0")
			delete(m, PowercapDir+"/intel-rapl:0/max_energy_range_uj")
			return m
		}(), fs.ErrNotExist, ""},
		{"energy not readable", denyFS{withName("package-0"), PowercapDir + "/intel-rapl:0/energy_uj"},
			fs.ErrPermission, "run as root"},
		{"powercap not listable", denyFS{withName("package-0"), PowercapDir}, fs.ErrPermission, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewSysfs(tc.fsys)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("err %q does not contain %q", err, tc.wantMsg)
			}
		})
	}
}

func TestSysfsReadErrorsKeepState(t *testing.T) {
	m := laptop()
	s, err := NewSysfs(m)
	if err != nil {
		t.Fatal(err)
	}
	setEnergy(m, "intel-rapl:0", 2_000_000) // above max range
	if _, err := s.ReadUJ(); !errors.Is(err, ErrImplausible) {
		t.Fatalf("err = %v, want ErrImplausible", err)
	}
	delete(m, PowercapDir+"/intel-rapl:0/energy_uj")
	if _, err := s.ReadUJ(); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want ErrNotExist", err)
	}
	setEnergy(m, "intel-rapl:0", 1600) // last good raw value is still 1000
	if got, err := s.ReadUJ(); err != nil || got != 600 {
		t.Errorf("ReadUJ = %d, %v; want 600", got, err)
	}
}

// denyFS wraps a MapFS and refuses one path, like a root-only sysfs file.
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

func (d denyFS) ReadFile(name string) ([]byte, error) {
	f, err := d.Open(name)
	if err != nil {
		return nil, err
	}
	f.Close()
	return d.MapFS.ReadFile(name)
}

func (d denyFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == d.deny {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrPermission}
	}
	return d.MapFS.ReadDir(name)
}
