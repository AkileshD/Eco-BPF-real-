//go:build !linux

package rapl

import "time"

// Open always fails off Linux with ErrUnsupported. Use NewMock for development.
func Open() (EnergySource, error) {
	return nil, ErrUnsupported
}

// asleep is not known off Linux, where the energy is made up anyway.
func asleep() time.Duration { return 0 }
