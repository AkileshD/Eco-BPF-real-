package rapl

import (
	"errors"
	"fmt"
	"runtime"
	"time"
)

// EnergySource is a monotonically increasing energy counter that wraps at MaxRangeUJ.
// Implementations: Mock (this package), sysfs RAPL (S3), later model-based or GPU sources.
type EnergySource interface {
	// ReadUJ returns the current counter value in microjoules.
	ReadUJ() (uint64, error)
	// MaxRangeUJ is the value at which the counter wraps back to zero.
	MaxRangeUJ() uint64
	// Name identifies the source in output and logs, e.g. "mock" or "intel-rapl:0".
	Name() string
}

var (
	// ErrZeroRange means the source reported a max range of 0, so no delta can be computed.
	ErrZeroRange = errors.New("rapl: max range is 0")
	// ErrImplausible means a reading or delta cannot be real energy use.
	ErrImplausible = errors.New("rapl: implausible energy reading")
	// ErrUnsupported is what Open returns off Linux: no RAPL powercap interface.
	// It is declared for every OS so callers can test for it anywhere.
	ErrUnsupported = errors.New("rapl: no RAPL on " + runtime.GOOS + " (Linux only)")
)

// Delta returns the energy used between two counter readings, in microjoules.
//
// If cur < prev the counter is assumed to have wrapped once: maxRange - prev + cur.
// A counter reset (for example after suspend) also looks like a wrap and cannot be
// told apart here. Callers that know the elapsed time should pass the result
// through CheckPlausible to catch it.
func Delta(prev, cur, maxRange uint64) (uint64, error) {
	if maxRange == 0 {
		return 0, ErrZeroRange
	}
	if prev > maxRange || cur > maxRange {
		return 0, fmt.Errorf("%w: reading above max range (prev=%d cur=%d max=%d)",
			ErrImplausible, prev, cur, maxRange)
	}
	if cur >= prev {
		return cur - prev, nil
	}
	return maxRange - prev + cur, nil
}

// CheckPlausible returns ErrImplausible if deltaUJ over dt implies an average
// power above maxWatts. It catches counter resets that Delta reports as wraps.
func CheckPlausible(deltaUJ uint64, dt time.Duration, maxWatts float64) error {
	if dt <= 0 {
		return fmt.Errorf("%w: non-positive interval %v", ErrImplausible, dt)
	}
	watts := float64(deltaUJ) / 1e6 / dt.Seconds()
	if watts > maxWatts {
		return fmt.Errorf("%w: %.1f W over %v exceeds %.1f W", ErrImplausible, watts, dt, maxWatts)
	}
	return nil
}
