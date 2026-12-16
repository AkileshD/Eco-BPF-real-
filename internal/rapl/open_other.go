//go:build !linux

package rapl

// Open always fails off Linux with ErrUnsupported. Use NewMock for development.
func Open() (EnergySource, error) {
	return nil, ErrUnsupported
}
