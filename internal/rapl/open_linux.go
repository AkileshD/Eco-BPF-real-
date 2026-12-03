//go:build linux

package rapl

import "os"

// Open returns the system's RAPL package energy source (all packages summed).
// Reading energy_uj needs root on kernels with the 2020 RAPL access fix.
func Open() (EnergySource, error) {
	return NewSysfs(os.DirFS("/"))
}
