package rapl

import (
	"errors"
	"math"
	"sync"
	"time"
)

// DefaultMockMaxRangeUJ is a typical Intel package max_energy_range_uj (about 262 kJ).
const DefaultMockMaxRangeUJ uint64 = 262143328850

// MockConfig configures a Mock energy source.
type MockConfig struct {
	Watts      float64          // constant power draw; change later with SetWatts
	MaxRangeUJ uint64           // wrap point; 0 means DefaultMockMaxRangeUJ
	StartUJ    uint64           // initial counter value; set near MaxRangeUJ to force a wrap
	Now        func() time.Time // clock; nil means time.Now. Tests pass ManualClock.Now
}

// Mock is an EnergySource that integrates a configurable power draw over a clock.
// It is safe for concurrent use.
type Mock struct {
	mu       sync.Mutex
	watts    float64
	maxRange uint64
	now      func() time.Time
	last     time.Time
	uj       float64 // energy counted since start/reset, not yet wrapped
}

// NewMock returns a Mock whose counter starts at cfg.StartUJ.
func NewMock(cfg MockConfig) (*Mock, error) {
	if cfg.Watts < 0 {
		return nil, errors.New("rapl: mock watts must be >= 0")
	}
	if cfg.MaxRangeUJ == 0 {
		cfg.MaxRangeUJ = DefaultMockMaxRangeUJ
	}
	if cfg.StartUJ > cfg.MaxRangeUJ {
		return nil, errors.New("rapl: mock start above max range")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Mock{
		watts:    cfg.Watts,
		maxRange: cfg.MaxRangeUJ,
		now:      cfg.Now,
		last:     cfg.Now(),
		uj:       float64(cfg.StartUJ),
	}, nil
}

// advance adds the energy used since the last call. Caller holds mu.
func (m *Mock) advance() {
	t := m.now()
	if dt := t.Sub(m.last); dt > 0 {
		m.uj += m.watts * dt.Seconds() * 1e6
	}
	m.last = t
}

// ReadUJ returns the counter, wrapped into [0, MaxRangeUJ).
func (m *Mock) ReadUJ() (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.advance()
	return uint64(math.Floor(m.uj)) % m.maxRange, nil
}

// SetWatts changes the power draw from now on. Energy used so far is kept.
func (m *Mock) SetWatts(w float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.advance()
	m.watts = math.Max(0, w)
}

// Reset sets the counter to 0, as a firmware reset or resume from suspend would.
func (m *Mock) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.advance()
	m.uj = 0
}

func (m *Mock) MaxRangeUJ() uint64 { return m.maxRange }
func (m *Mock) Name() string       { return "mock" }

// ManualClock is a clock that only moves when Advance is called, so tests never sleep.
type ManualClock struct {
	mu sync.Mutex
	t  time.Time
}

// NewManualClock returns a clock stopped at t.
func NewManualClock(t time.Time) *ManualClock { return &ManualClock{t: t} }

// Now returns the clock's current time.
func (c *ManualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// Advance moves the clock forward by d.
func (c *ManualClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}
