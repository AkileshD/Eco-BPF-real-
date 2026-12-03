package calibrate

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/rapl"
)

func TestMedian(t *testing.T) {
	tests := []struct {
		in   []float64
		want float64
	}{
		{nil, 0},
		{[]float64{7}, 7},
		{[]float64{3, 1, 2}, 2},
		{[]float64{4, 1, 3, 2}, 2.5},
		{[]float64{5, 5, 100, 5}, 5}, // a spike does not move the median
	}
	for _, tc := range tests {
		in := append([]float64(nil), tc.in...)
		if got := Median(tc.in); got != tc.want {
			t.Errorf("Median(%v) = %v, want %v", tc.in, got, tc.want)
		}
		for i := range in {
			if in[i] != tc.in[i] {
				t.Errorf("Median modified its input: %v", tc.in)
			}
		}
	}
}

// setup returns a Meter on a mock that draws watts on a manual clock.
func setup(t *testing.T, watts, maxWatts float64) (*rapl.Meter, *rapl.Mock, *rapl.ManualClock) {
	t.Helper()
	clk := rapl.NewManualClock(time.Unix(1_700_000_000, 0))
	mock, err := rapl.NewMock(rapl.MockConfig{Watts: watts, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	m, err := rapl.NewMeter(mock, clk.Now, maxWatts)
	if err != nil {
		t.Fatal(err)
	}
	return m, mock, clk
}

func TestMeasureSteadyIdle(t *testing.T) {
	m, _, clk := setup(t, 4.2, 0)
	watts, rejected, err := Measure(m, clk.Advance, 30, time.Second)
	if err != nil || rejected != 0 || len(watts) != 30 {
		t.Fatalf("Measure = %d values, %d rejected, %v", len(watts), rejected, err)
	}
	if got := Median(watts); math.Abs(got-4.2) > 1e-6 {
		t.Errorf("median = %v, want 4.2", got)
	}
}

func TestMeasureSkipsResetAndSpike(t *testing.T) {
	m, mock, clk := setup(t, 5, 100)
	n := 0
	sleep := func(d time.Duration) {
		n++
		switch n {
		case 3:
			mock.SetWatts(60) // a short burst: plausible, but the median ignores it
		case 4:
			mock.SetWatts(5)
		case 6:
			mock.Reset() // implausible: rejected
		}
		clk.Advance(d)
	}
	watts, rejected, err := Measure(m, sleep, 9, time.Second)
	if err != nil || rejected != 1 || len(watts) != 8 {
		t.Fatalf("Measure = %v, %d rejected, %v", watts, rejected, err)
	}
	if got := Median(watts); math.Abs(got-5) > 1e-6 {
		t.Errorf("median = %v, want 5", got)
	}
}

func TestMeasureErrors(t *testing.T) {
	// Every interval implausible (max 1 W, mock draws 10 W).
	m, _, clk := setup(t, 10, 1)
	if _, rejected, err := Measure(m, clk.Advance, 3, time.Second); !errors.Is(err, ErrNoSamples) || rejected != 3 {
		t.Errorf("all rejected: err %v, rejected %d", err, rejected)
	}
	// A non-plausibility error stops the run.
	bad := &stepSource{vals: []uint64{1, 2, 99}, max: 10}
	mb, err := rapl.NewMeter(bad, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Measure(mb, func(time.Duration) {}, 3, time.Millisecond); err == nil {
		t.Error("want error from failing source")
	}
}

// stepSource returns fixed values, then fails once they run out.
type stepSource struct {
	vals []uint64
	max  uint64
}

func (s *stepSource) ReadUJ() (uint64, error) {
	if len(s.vals) == 0 {
		return 0, errors.New("no more values")
	}
	v := s.vals[0]
	s.vals = s.vals[1:]
	time.Sleep(2 * time.Millisecond) // real clock: keep dt > 0
	return v, nil
}
func (s *stepSource) MaxRangeUJ() uint64 { return s.max }
func (s *stepSource) Name() string       { return "step" }

func TestHostInfo(t *testing.T) {
	fsys := fstest.MapFS{
		"proc/sys/kernel/osrelease": {Data: []byte("6.8.0-45-generic\n")},
		"proc/cpuinfo": {Data: []byte("processor\t: 0\nvendor_id\t: GenuineIntel\n" +
			"model name\t: 12th Gen Intel(R) Core(TM) i5-12450H\n\nprocessor\t: 1\n" +
			"model name\t: 12th Gen Intel(R) Core(TM) i5-12450H\n")},
	}
	cpu, kernel := HostInfo(fsys)
	if cpu != "12th Gen Intel(R) Core(TM) i5-12450H" || kernel != "6.8.0-45-generic" {
		t.Errorf("HostInfo = %q, %q", cpu, kernel)
	}
	cpu, kernel = HostInfo(fstest.MapFS{"proc/sys/kernel/osrelease": {Data: []byte("\n")}})
	if cpu != "unknown" || kernel != "unknown" {
		t.Errorf("empty HostInfo = %q, %q", cpu, kernel)
	}
}

func TestDefaultPath(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	tests := []struct {
		env     map[string]string
		want    string
		wantErr bool
	}{
		{map[string]string{"XDG_CONFIG_HOME": "/x", "HOME": "/h"}, "/x/ecobpf/calibration.json", false},
		{map[string]string{"HOME": "/root"}, "/root/.config/ecobpf/calibration.json", false},
		{map[string]string{}, "", true},
	}
	for _, tc := range tests {
		got, err := DefaultPath(env(tc.env))
		if got != filepath.FromSlash(tc.want) || (err != nil) != tc.wantErr {
			t.Errorf("DefaultPath(%v) = %q, %v", tc.env, got, err)
		}
	}
}

func TestSaveLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "calibration.json")
	c := Calibration{Version: SchemaVersion, Watts: 4.25, Samples: 30, IntervalMS: 1000,
		Timestamp: time.Unix(1_700_000_000, 0).UTC(), Source: "package-0", CPUModel: "cpu", Kernel: "6.8"}
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || got != c {
		t.Fatalf("Load = %+v, %v; want %+v", got, err, c)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("temp file left behind: %v", err)
	}

	bad := map[string]string{
		"garbage":       "{",
		"old version":   `{"version": 0, "watts": 4}`,
		"negative watt": `{"version": 1, "watts": -1}`,
	}
	for name, content := range bad {
		p := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".json")
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if _, err := Load(filepath.Join(dir, "missing.json")); !os.IsNotExist(err) {
		t.Errorf("missing: err = %v", err)
	}
	// Save into a path whose parent is a file fails.
	if err := Save(filepath.Join(path, "x.json"), c); err == nil {
		t.Error("Save under a file: want error")
	}
}
