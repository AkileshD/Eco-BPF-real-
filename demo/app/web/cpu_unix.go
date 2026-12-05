//go:build unix

package web

import (
	"syscall"
	"time"
)

// processCPU is the CPU time On Campus has used so far (user + system, all threads).
// The Staff Room turns it into "cores busy". It includes the built-in traffic, which
// runs in the same process.
func processCPU() (time.Duration, bool) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, false
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano()), true
}
