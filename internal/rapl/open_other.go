//go:build !linux

package rapl

import (
	"errors"
	"runtime"
)

// ErrUnsupported means this OS has no RAPL powercap interface.
var ErrUnsupported = errors.New("rapl: no RAPL on " + runtime.GOOS + " (Linux only)")

// Open always fails off Linux. Use NewMock for development.
func Open() (EnergySource, error) {
	return nil, ErrUnsupported
}
