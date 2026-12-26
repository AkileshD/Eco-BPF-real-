package attrib

import (
	"fmt"
	"time"
)

// Sample is one aggregated eBPF map entry: a (thread, cgroup, user stack, kernel stack)
// key and the summed cycle weight seen for it during the interval.
//
// Stacks hold raw instruction addresses, innermost frame first (index 0 is the leaf),
// which is the order bpf_get_stackid writes them in.
type Sample struct {
	TGID, PID uint32
	CgroupID  uint64
	User      []uint64
	Kernel    []uint64
	// Weight is the summed ctx->sample_period (cycles) for this key. Never a sample count.
	Weight uint64
}

// Interval is one attribution window: the package energy used between Start and End
// (already wrap-fixed by rapl.Delta) and the samples collected over the same window.
type Interval struct {
	Start, End time.Time
	EnergyUJ   uint64
	Samples    []Sample
}

// Symbolizer turns a user-space address of a process into a function name.
// S6 provides the ELF/Go implementation; Raw is the fallback until then.
type Symbolizer interface {
	Resolve(tgid uint32, addr uint64) string
}

// Raw is a Symbolizer that does no symbolization: it names a frame by its hex address.
// Functions are keyed by (TGID, Name), so equal addresses in different processes stay apart.
type Raw struct{}

// Resolve returns addr as a hex string, e.g. "0x401000".
func (Raw) Resolve(_ uint32, addr uint64) string { return fmt.Sprintf("0x%x", addr) }

// Pseudo-function names used in reports.
const (
	// KernelFrame stands for all kernel frames of a stack. It is the leaf (self) of any
	// stack with a non-empty kernel part, so kernel time also counts toward every user
	// caller's total.
	KernelFrame = "[kernel]"
	// UnknownFrame is the leaf of a sample whose user and kernel stacks are both empty.
	UnknownFrame = "[unknown]"
)

// Report is the result of attributing one Interval. Every per-function, per-process and
// per-cgroup number is an estimate. All energies are in microjoules.
type Report struct {
	Start, End time.Time

	PackageUJ float64 // RAPL package energy for the interval
	IdleUJ    float64 // idle baseline energy for the interval (idle watts × duration)
	ActiveUJ  float64 // max(0, PackageUJ − IdleUJ): the energy that is split below

	// IdleExceedsPackage is set when the idle baseline was larger than the package
	// energy, so ActiveUJ was clamped to 0. Frequent hits mean the calibration is stale.
	IdleExceedsPackage bool

	// UnattributedUJ is active energy with no samples to split it over (total weight 0).
	// Invariant: Σ Functions[i].SelfUJ + UnattributedUJ == ActiveUJ.
	UnattributedUJ float64

	TotalWeight uint64 // Σ sample weight (cycles); saturates at MaxUint64

	Functions []FunctionEnergy // sorted by SelfUJ, then TotalUJ, descending
	Stacks    []StackEnergy    // folded stacks, sorted by EnergyUJ descending
	Processes []ProcessEnergy  // sorted by EnergyUJ descending
	Cgroups   []CgroupEnergy   // sorted by EnergyUJ descending
}

// FunctionEnergy is the estimated energy of one function in one process.
type FunctionEnergy struct {
	TGID uint32
	Name string
	// SelfUJ is energy of stacks where this function is the leaf.
	SelfUJ float64
	// TotalUJ is energy of stacks that contain this function anywhere, counted once per
	// stack even when the function is on it more than once (recursion).
	TotalUJ float64
	// SelfWeight and TotalWeight are the matching cycle weights.
	SelfWeight, TotalWeight uint64
}

// StackEnergy is one folded stack of one process: the energy of every sample whose
// stack resolves to the same function names (flame graph input). Frames run from the
// root to the leaf; the leaf is the function that gets this energy as self, so
// Σ Stacks[i].EnergyUJ == Σ Functions[i].SelfUJ.
type StackEnergy struct {
	TGID     uint32
	Frames   []string
	EnergyUJ float64
	Weight   uint64
}

// ProcessEnergy is the estimated energy of one process (all its threads).
type ProcessEnergy struct {
	TGID     uint32
	CgroupID uint64 // where it ran; the one with the most weight if it was moved meanwhile
	EnergyUJ float64
	Weight   uint64
}

// CgroupEnergy is the estimated energy of one cgroup.
type CgroupEnergy struct {
	CgroupID uint64
	EnergyUJ float64
	Weight   uint64
}
