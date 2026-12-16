//go:build !linux

package sampler

// ProbeCycles always fails here: perf events need Linux.
func ProbeCycles() error { return ErrUnsupported }
