package rapl

import (
	"errors"
	"math"
	"runtime"
	"testing"
	"time"
)

// ErrUnsupported is declared for every OS (the CLI tests for it on Linux too);
// only Open off Linux returns it.
func TestOpenOffLinux(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("Open reads the real powercap tree on Linux")
	}
	if _, err := Open(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Open() error = %v, want ErrUnsupported", err)
	}
}

func TestDelta(t *testing.T) {
	const max = uint64(1_000_000)
	tests := []struct {
		name      string
		prev, cur uint64
		maxRange  uint64
		want      uint64
		wantErr   error
	}{
		{"normal", 100, 350, max, 250, nil},
		{"zero delta", 500, 500, max, 0, nil},
		{"wraparound", max - 100, 50, max, 150, nil},
		{"wrap from exactly max", max, 40, max, 40, nil},
		{"wrap to exactly zero", max - 10, 0, max, 10, nil},
		{"up to exactly max", 0, max, max, max, nil},
		// A reset looks like a wrap: the delta is huge. CheckPlausible catches it.
		{"reset", 900_000, 5, max, 100_005, nil},
		{"max range zero", 1, 2, 0, 0, ErrZeroRange},
		{"cur above max", 1, max + 1, max, 0, ErrImplausible},
		{"prev above max", max + 1, 1, max, 0, ErrImplausible},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Delta(tc.prev, tc.cur, tc.maxRange)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("Delta(%d, %d, %d) = %d, want %d", tc.prev, tc.cur, tc.maxRange, got, tc.want)
			}
		})
	}
}

func TestCheckPlausible(t *testing.T) {
	tests := []struct {
		name    string
		deltaUJ uint64
		dt      time.Duration
		wantErr bool
	}{
		{"15 W for 1 s", 15_000_000, time.Second, false},
		{"exactly at limit", 200_000_000, time.Second, false},
		{"above limit", 200_000_001, time.Second, true},
		{"reset seen as wrap", DefaultMockMaxRangeUJ - 1_000, time.Second, true},
		{"zero interval", 1, 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckPlausible(tc.deltaUJ, tc.dt, 200)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if err != nil && !errors.Is(err, ErrImplausible) {
				t.Errorf("err = %v, want ErrImplausible", err)
			}
		})
	}
}

// newTestMock returns a mock on a manual clock.
func newTestMock(t *testing.T, cfg MockConfig) (*Mock, *ManualClock) {
	t.Helper()
	clk := NewManualClock(time.Unix(1_700_000_000, 0))
	cfg.Now = clk.Now
	m, err := NewMock(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return m, clk
}

// measure reads the mock, advances the clock by d, reads again and returns the delta.
func measure(t *testing.T, m *Mock, clk *ManualClock, d time.Duration) uint64 {
	t.Helper()
	prev, _ := m.ReadUJ()
	clk.Advance(d)
	cur, _ := m.ReadUJ()
	delta, err := Delta(prev, cur, m.MaxRangeUJ())
	if err != nil {
		t.Fatal(err)
	}
	return delta
}

func TestMockEnergyIsWattsTimesSeconds(t *testing.T) {
	tests := []struct {
		watts float64
		d     time.Duration
	}{
		{15, 2 * time.Second},
		{0, 5 * time.Second},
		{42.5, 100 * time.Millisecond},
		{8, 30 * time.Second},
	}
	for _, tc := range tests {
		m, clk := newTestMock(t, MockConfig{Watts: tc.watts})
		got := float64(measure(t, m, clk, tc.d))
		want := tc.watts * tc.d.Seconds() * 1e6
		if math.Abs(got-want) > 1 { // floor() may lose under 1 µJ
			t.Errorf("%v W for %v: got %.0f µJ, want %.0f µJ", tc.watts, tc.d, got, want)
		}
	}
}

func TestMockForcedWraparound(t *testing.T) {
	const max = uint64(100_000_000) // 100 J
	m, clk := newTestMock(t, MockConfig{Watts: 10, MaxRangeUJ: max, StartUJ: max - 3_000_000})
	prev, _ := m.ReadUJ()
	clk.Advance(time.Second) // 10 J used, crosses the wrap point
	cur, _ := m.ReadUJ()
	if cur >= prev {
		t.Fatalf("expected the counter to wrap: prev=%d cur=%d", prev, cur)
	}
	delta, err := Delta(prev, cur, max)
	if err != nil || delta != 10_000_000 {
		t.Errorf("Delta = %d, %v; want 10000000", delta, err)
	}
}

func TestMockReset(t *testing.T) {
	m, clk := newTestMock(t, MockConfig{Watts: 10, StartUJ: 50_000_000_000})
	prev, _ := m.ReadUJ()
	clk.Advance(time.Second)
	m.Reset()
	cur, _ := m.ReadUJ()
	if cur != 0 {
		t.Fatalf("after Reset, counter = %d, want 0", cur)
	}
	delta, err := Delta(prev, cur, m.MaxRangeUJ())
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckPlausible(delta, time.Second, 500); !errors.Is(err, ErrImplausible) {
		t.Errorf("reset delta %d µJ passed the plausibility check", delta)
	}
}

func TestMockSetWatts(t *testing.T) {
	m, clk := newTestMock(t, MockConfig{Watts: 10})
	prev, _ := m.ReadUJ()
	clk.Advance(time.Second) // 10 J
	m.SetWatts(30)
	clk.Advance(time.Second) // 30 J
	cur, _ := m.ReadUJ()
	if d, _ := Delta(prev, cur, m.MaxRangeUJ()); d != 40_000_000 {
		t.Errorf("delta = %d, want 40000000", d)
	}
}

func TestNewMockRejectsBadConfig(t *testing.T) {
	if _, err := NewMock(MockConfig{Watts: -1}); err == nil {
		t.Error("negative watts accepted")
	}
	if _, err := NewMock(MockConfig{MaxRangeUJ: 10, StartUJ: 11}); err == nil {
		t.Error("start above max range accepted")
	}
	m, err := NewMock(MockConfig{})
	if err != nil || m.MaxRangeUJ() != DefaultMockMaxRangeUJ || m.Name() != "mock" {
		t.Errorf("defaults: max=%d name=%q err=%v", m.MaxRangeUJ(), m.Name(), err)
	}
}

// Compile-time check that Mock satisfies the interface.
var _ EnergySource = (*Mock)(nil)
