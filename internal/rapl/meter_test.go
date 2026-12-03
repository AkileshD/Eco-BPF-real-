package rapl

import (
	"errors"
	"math"
	"testing"
	"time"
)

// failing is an EnergySource whose reads fail on demand.
type failing struct {
	EnergySource
	fail bool
}

func (f *failing) ReadUJ() (uint64, error) {
	if f.fail {
		return 0, errors.New("read failed")
	}
	return f.EnergySource.ReadUJ()
}

func TestMeter(t *testing.T) {
	clk := NewManualClock(time.Unix(0, 0))
	mock, err := NewMock(MockConfig{Watts: 12.5, Now: clk.Now, MaxRangeUJ: 50_000_000, StartUJ: 40_000_000})
	if err != nil {
		t.Fatal(err)
	}
	src := &failing{EnergySource: mock}
	m, err := NewMeter(src, clk.Now, 30) // a reset implies ~47 W here
	if err != nil {
		t.Fatal(err)
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

	// 1 s at 12.5 W, then a wrap (counter passes 50 J), both plausible.
	for i := 0; i < 2; i++ {
		clk.Advance(time.Second)
		r, err := m.Next()
		if err != nil || !near(r.Watts, 12.5) || r.Dt != time.Second || r.DeltaUJ != 12_500_000 {
			t.Fatalf("reading %d = %+v, %v", i, r, err)
		}
	}
	// A reset looks like a near-full wrap: rejected, but the next interval is clean.
	mock.Reset()
	clk.Advance(time.Second)
	if _, err := m.Next(); !errors.Is(err, ErrImplausible) {
		t.Fatalf("after reset err = %v, want ErrImplausible", err)
	}
	mock.SetWatts(20)
	clk.Advance(500 * time.Millisecond)
	if r, err := m.Next(); err != nil || !near(r.Watts, 20) {
		t.Fatalf("after reset reading = %+v, %v", r, err)
	}
	// A failed read keeps the baseline: the next reading spans both intervals.
	clk.Advance(time.Second)
	src.fail = true
	if _, err := m.Next(); err == nil {
		t.Fatal("want read error")
	}
	src.fail = false
	clk.Advance(time.Second)
	if r, err := m.Next(); err != nil || r.Dt != 2*time.Second || !near(r.Watts, 20) {
		t.Fatalf("after failed read = %+v, %v", r, err)
	}
	// No time passed: CheckPlausible rejects a zero interval.
	if _, err := m.Next(); !errors.Is(err, ErrImplausible) {
		t.Fatalf("zero dt err = %v, want ErrImplausible", err)
	}
}

func TestNewMeter(t *testing.T) {
	if _, err := NewMeter(nil, nil, 0); err == nil {
		t.Error("nil source: want error")
	}
	mock, _ := NewMock(MockConfig{Watts: 1})
	if _, err := NewMeter(&failing{EnergySource: mock, fail: true}, nil, 0); err == nil {
		t.Error("failing first read: want error")
	}
	m, err := NewMeter(mock, nil, 0)
	if err != nil || m.maxWatts != DefaultMaxWatts || m.now == nil {
		t.Errorf("defaults: %+v, %v", m, err)
	}
	// Above max range: Delta's error comes through.
	bad := &fakeSource{vals: []uint64{5, 50}, max: 10}
	m, _ = NewMeter(bad, nil, 0)
	if _, err := m.Next(); !errors.Is(err, ErrImplausible) {
		t.Errorf("above range err = %v", err)
	}
}

type fakeSource struct {
	vals []uint64
	max  uint64
}

func (f *fakeSource) ReadUJ() (uint64, error) {
	v := f.vals[0]
	f.vals = f.vals[1:]
	return v, nil
}
func (f *fakeSource) MaxRangeUJ() uint64 { return f.max }
func (f *fakeSource) Name() string       { return "fake" }
