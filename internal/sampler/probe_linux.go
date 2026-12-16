//go:build linux

package sampler

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ProbeCycles opens, and closes at once, a CPU-cycles sampling event on every online
// CPU, the way Open does, but loads no eBPF. `ecobpf doctor` uses it to tell ahead of
// time whether `-event auto` will get cycles or fall back to cpu-clock (on hybrid
// CPUs this covers the E-cores too, because every online CPU is tried).
func ProbeCycles() error {
	raw, err := os.ReadFile(onlineCPUsPath)
	if err != nil {
		return err
	}
	cpus, err := ParseCPUList(string(raw))
	if err != nil {
		return err
	}
	attr := &unix.PerfEventAttr{
		Type:   unix.PERF_TYPE_HARDWARE,
		Config: unix.PERF_COUNT_HW_CPU_CYCLES,
		Size:   uint32(unsafe.Sizeof(unix.PerfEventAttr{})),
		Sample: DefaultFreqHz,
		Bits:   unix.PerfBitFreq | unix.PerfBitDisabled,
	}
	for _, cpu := range cpus {
		fd, err := unix.PerfEventOpen(attr, -1, cpu, -1, unix.PERF_FLAG_FD_CLOEXEC)
		if err != nil {
			return fmt.Errorf("perf_event_open cycles on cpu %d: %w", cpu, err)
		}
		unix.Close(fd)
	}
	return nil
}
