package attrib

import (
	"fmt"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
)

// Sample is one aggregated eBPF map entry: a (thread, cgroup, user stack, kernel stack)
// key and what was seen of it during the interval.
//
// Stacks hold raw instruction addresses, innermost frame first (index 0 is the leaf),
// which is the order bpf_get_stackid writes them in.
type Sample struct {
	TGID, PID uint32
	CgroupID  uint64
	User      []uint64
	Kernel    []uint64
	// Weight is the summed ctx->sample_period (cycles) for this key. It alone splits the energy.
	Weight uint64
	// Count is how many samples that was. It says how sure the split is (package chance). 0 if
	// it is not known.
	Count uint64
	// Tag is the web request it worked for (package gohttp), or 0 if that is not known. It
	// changes nothing about the split.
	Tag uint32
	// Step says when in that request, or that it was only taken beside it (StepBeside). 0 if
	// that is not known.
	Step Step
}

// Interval is one attribution window: the package energy used between Start and End
// (already wrap-fixed by rapl.Delta) and the samples collected over the same window.
type Interval struct {
	Start, End time.Time
	EnergyUJ   uint64
	Samples    []Sample
}

// Symbolizer turns a user-space address of a process into a function name. The name "" means
// that there is no code at the address: as a caller, it is left out of the stack.
// Package symbol has the ELF/Go implementation; Raw is the fallback without one.
type Symbolizer interface {
	Resolve(tgid uint32, addr uint64) string
}

// KernelSymbolizer is a Symbolizer that names the kernel's functions too. They come below
// KernelFrame, which then stands for all that the kernel did. With any other Symbolizer,
// the whole kernel is that one function.
type KernelSymbolizer interface {
	Symbolizer
	ResolveKernel(addr uint64) string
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

	// Basis says what the split comes from: all samples. Every part below has its own, and
	// both together give its ± (Margin).
	Basis chance.Basis

	Functions []FunctionEnergy // sorted by SelfUJ, then TotalUJ, descending
	Stacks    []StackEnergy    // folded stacks, sorted by EnergyUJ descending
	Processes []ProcessEnergy  // sorted by EnergyUJ descending
	Cgroups   []CgroupEnergy   // sorted by EnergyUJ descending
	Requests  []RequestEnergy  // sorted by EnergyUJ descending; the rest of a process has no tag
	Moments   []MomentEnergy   // of the samples with a Step, sorted by process, tag and step
}

// Margin is the ± of a part of the energy that was split, in µJ.
func (r Report) Margin(energyUJ float64, b chance.Basis) float64 {
	return chance.Margin(energyUJ, b, r.ActiveUJ-r.UnattributedUJ, r.Basis)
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
	SelfBasis, TotalBasis   chance.Basis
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
	Basis    chance.Basis
}

// ProcessEnergy is the estimated energy of one process (all its threads).
type ProcessEnergy struct {
	TGID     uint32
	CgroupID uint64 // where it ran; the one with the most weight if it was moved meanwhile
	EnergyUJ float64
	Weight   uint64
	Basis    chance.Basis
}

// RequestEnergy is the estimated energy of one kind of request to one web server.
type RequestEnergy struct {
	TGID     uint32
	Tag      uint32
	EnergyUJ float64
	Basis    chance.Basis
}

// MomentEnergy is the estimated energy of one stack at one time of a kind of request. With
// StepBeside it is not part of that request's RequestEnergy.
type MomentEnergy struct {
	TGID     uint32
	Tag      uint32
	Step     Step
	Frames   []string // the same as in Stacks
	EnergyUJ float64
	Basis    chance.Basis
}

// CgroupEnergy is the estimated energy of one cgroup.
type CgroupEnergy struct {
	CgroupID uint64
	EnergyUJ float64
	Weight   uint64
	Basis    chance.Basis
}
