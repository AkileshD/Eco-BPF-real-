package rapl

import (
	"errors"
	"math"
	"strings"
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

func TestMeterSleep(t *testing.T) {
	clk := NewManualClock(time.Unix(0, 0))
	mock, _ := NewMock(MockConfig{Watts: 10, Now: clk.Now})
	m, err := NewMeter(mock, clk.Now, 0)
	if err != nil {
		t.Fatal(err)
	}
	var slept time.Duration
	m.asleep = func() time.Duration { return slept }
	for i, want := range []string{"", "the computer slept for 8h0m2s", "", ""} {
		switch i {
		case 1: // the power of this interval looks fine
			slept += 8*time.Hour + 2*time.Second
		case 3: // the two clocks are not read at the same time
			slept += 3 * time.Millisecond
		}
		clk.Advance(time.Second)
		r, err := m.Next()
		if want == "" && (err != nil || r.DeltaUJ != 10_000_000) {
			t.Errorf("interval %d: %+v, %v", i, r, err)
		}
		if want != "" && (!errors.Is(err, ErrImplausible) || !strings.Contains(err.Error(), want)) {
			t.Errorf("interval %d: %v, want %q", i, err, want)
		}
	}
}

// The clock of a laptop can be hours off when it starts, until the network corrects it.
func TestMeterClockSet(t *testing.T) {
	clk := NewManualClock(time.Unix(1e9, 0))
	power := NewManualClock(time.Unix(0, 0)) // it goes on when the other one is set
	mock, _ := NewMock(MockConfig{Watts: 10, Now: power.Now})
	m, err := NewMeter(mock, clk.Now, 0)
	if err != nil {
		t.Fatal(err)
	}
	var slept, set time.Duration
	start := clk.Now()
	m.asleep, m.prevSlept, m.firstSlept = func() time.Duration { return slept }, 0, 0 // on Linux it has read the real one
	total := time.Duration(0)                                                         // how far the clock was set at each time
	at := map[time.Time]time.Duration{start: 0}
	m.awake = func(from, to time.Time) time.Duration {
		return to.Sub(from) - (at[to] - at[from])
	}
	for i, c := range []struct {
		set, sleep, want time.Duration
	}{{0, 0, 0}, {-330 * time.Minute, 0, -330 * time.Minute}, {0, 0, -330 * time.Minute}, {40 * time.Millisecond, 0, -330 * time.Minute}, {0, 8 * time.Hour, 0}, {time.Hour, 0, -270*time.Minute + 40*time.Millisecond}} {
		clk.Advance(time.Second + c.set + c.sleep)
		power.Advance(time.Second)
		slept += c.sleep
		set += c.set
		total += c.set + c.sleep // to the clock that stands still in a sleep, both look the same
		at[clk.Now()] = total
		r, err := m.Next()
		if c.sleep > 0 {
			if !errors.Is(err, ErrImplausible) {
				t.Errorf("interval %d: %+v, %v", i, r, err)
			}
			continue
		}
		if err != nil || r.Dt != time.Second || r.Watts != 10 || r.ClockSet != c.want {
			t.Errorf("interval %d: %+v, %v, want the clock set by %v", i, r, err, c.want)
		}
	}
	m.asleep = nil // a system that does not say when it slept
	clk.Advance(time.Hour)
	power.Advance(time.Second)
	at[clk.Now()] = total + time.Hour - time.Second
	if r, err := m.Next(); err != nil || r.ClockSet != set-40*time.Millisecond && r.ClockSet != set {
		t.Errorf("without a clock for sleep: %+v, %v", r, err)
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
