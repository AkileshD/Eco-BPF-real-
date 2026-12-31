//go:build !linux || !amd64

package sampler

// Open always fails here: the eBPF sampler needs Linux on amd64. Tests and the Mac
// build use this stub.
func Open(Config) (Sampler, error) {
	return nil, ErrUnsupported
}

// ProbeLoad always fails here, too.
func ProbeLoad(bool) error { return ErrUnsupported }
