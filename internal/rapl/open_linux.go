//go:build linux

package rapl

import (
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Open returns the system's RAPL package energy source (all packages summed).
// Reading energy_uj needs root on kernels with the 2020 RAPL access fix.
func Open() (EnergySource, error) {
	return NewSysfs(os.DirFS("/"))
}

// asleep is how long the computer has slept since its start: Linux has one clock that goes on
// then, and one that does not.
func asleep() time.Duration {
	var all, awake unix.Timespec
	unix.ClockGettime(unix.CLOCK_BOOTTIME, &all)
	unix.ClockGettime(unix.CLOCK_MONOTONIC, &awake)
	return time.Duration(all.Nano() - awake.Nano())
}
