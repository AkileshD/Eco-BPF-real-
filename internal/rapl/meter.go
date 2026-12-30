package rapl

import (
	"errors"
	"fmt"
	"time"
)

// DefaultMaxWatts is the default plausibility limit for package power. A laptop or
// desktop package stays far below it; a counter reset implies far more.
const DefaultMaxWatts = 500

// Reading is the average package power over one interval.
type Reading struct {
	At      time.Time     // end of the interval
	Dt      time.Duration // interval length
	DeltaUJ uint64        // energy used in the interval, wrap-fixed
	Watts   float64
	// ClockSet is how far the clock has been set since the first reading, by a person or over
	// the network. A time from before that is wrong by the difference. Off Linux it is 0.
	ClockSet time.Duration
}

// Meter turns successive counter readings into watts. Every interval goes through
// Delta (wraparound) and CheckPlausible (resets, bogus values).
type Meter struct {
	src      EnergySource
	now      func() time.Time
	asleep   func() time.Duration                   // how long the computer has slept so far; nil if the system does not say
	awake    func(from, to time.Time) time.Duration // the time between two readings without sleep, also if the clock was set
	maxWatts float64

	prevUJ                uint64
	prevT, firstT         time.Time
	prevSlept, firstSlept time.Duration
	clockSet              time.Duration
}

// shortestSleep is less than any real sleep, and more than two clocks can differ that are read
// one after the other.
const shortestSleep = 500 * time.Millisecond

// NewMeter takes a first reading of src. now nil means time.Now; maxWatts <= 0 means
// DefaultMaxWatts.
func NewMeter(src EnergySource, now func() time.Time, maxWatts float64) (*Meter, error) {
	if src == nil {
		return nil, errors.New("rapl: nil energy source")
	}
	if now == nil {
		now = time.Now
	}
	if maxWatts <= 0 {
		maxWatts = DefaultMaxWatts
	}
	m := &Meter{src: src, now: now, asleep: asleep, maxWatts: maxWatts}
	m.awake = func(from, to time.Time) time.Duration { return to.Sub(from) } // Go uses the clock that nobody can set
	uj, err := src.ReadUJ()
	if err != nil {
		return nil, err
	}
	m.prevUJ, m.prevT, m.prevSlept = uj, now(), m.slept()
	m.firstT, m.firstSlept = m.prevT, m.prevSlept
	return m, nil
}

func (m *Meter) slept() time.Duration {
	if m.asleep == nil {
		return 0
	}
	return m.asleep()
}

// readClock finds out if the clock was set: it then shows more or less time since the first
// reading than there was.
func (m *Meter) readClock(t time.Time, slept time.Duration) {
	if m.asleep == nil {
		return // a sleep would look the same
	}
	set := t.Round(0).Sub(m.firstT.Round(0)) - m.awake(m.firstT, t) - (slept - m.firstSlept)
	if (set - m.clockSet).Abs() > shortestSleep {
		m.clockSet = set
	}
}

// Next reads the counter and returns the power since the previous call.
//
// An implausible interval (ErrImplausible, e.g. a counter reset, or the computer slept in it)
// returns an error but still moves the baseline forward, so the next interval is measured
// cleanly.
// A failed read leaves the baseline unchanged.
func (m *Meter) Next() (Reading, error) {
	uj, err := m.src.ReadUJ()
	if err != nil {
		return Reading{}, err
	}
	t, slept := m.now(), m.slept()
	m.readClock(t, slept)
	prevUJ, prevT, prevSlept := m.prevUJ, m.prevT, m.prevSlept
	m.prevUJ, m.prevT, m.prevSlept = uj, t, slept

	// The energy counter goes on in a sleep, or starts again after it, but the clock stands still.
	if d := slept - prevSlept; d > shortestSleep {
		return Reading{}, fmt.Errorf("%w: the computer slept for %v", ErrImplausible, d.Round(time.Second))
	}
	d, err := Delta(prevUJ, uj, m.src.MaxRangeUJ())
	if err != nil {
		return Reading{}, err
	}
	dt := m.awake(prevT, t)
	if err := CheckPlausible(d, dt, m.maxWatts); err != nil {
		return Reading{}, err
	}
	return Reading{At: t, Dt: dt, DeltaUJ: d, Watts: float64(d) / 1e6 / dt.Seconds(), ClockSet: m.clockSet}, nil
}
