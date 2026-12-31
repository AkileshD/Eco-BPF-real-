// Package sampler collects weighted stack samples system-wide with eBPF.
//
// On Linux (amd64) Open loads internal/bpf's program and attaches it to one perf event
// per online CPU. On other systems Open returns ErrUnsupported. Everything in this
// file is OS-independent and tested on the Mac.
package sampler

import (
	"errors"
	"fmt"
	"math/bits"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/gohttp"
)

// ErrUnsupported means this OS or architecture cannot run the eBPF sampler.
var ErrUnsupported = errors.New("sampler: eBPF sampling needs Linux on amd64 (this is " +
	runtime.GOOS + "/" + runtime.GOARCH + ")")

// Event is the perf event the sampler is driven by.
type Event int

const (
	// EventAuto tries CPU cycles and falls back to cpu-clock with a warning.
	EventAuto Event = iota
	// EventCycles is PERF_TYPE_HARDWARE / PERF_COUNT_HW_CPU_CYCLES (locked decision 2).
	EventCycles
	// EventCPUClock is PERF_TYPE_SOFTWARE / PERF_COUNT_SW_CPU_CLOCK. Its weight is in
	// nanoseconds of CPU time, not cycles. Used when the PMU is unavailable (VMs).
	EventCPUClock
)

func (e Event) String() string {
	switch e {
	case EventAuto:
		return "auto"
	case EventCycles:
		return "cycles"
	case EventCPUClock:
		return "cpu-clock"
	}
	return "Event(" + strconv.Itoa(int(e)) + ")"
}

// ParseEvent is the inverse of Event.String, for flags.
func ParseEvent(s string) (Event, error) {
	for _, e := range []Event{EventAuto, EventCycles, EventCPUClock} {
		if s == e.String() {
			return e, nil
		}
	}
	return 0, fmt.Errorf("unknown event %q (want auto, cycles or cpu-clock)", s)
}

// DefaultFreqHz is the per-CPU sampling frequency (locked decision 2: ~99 Hz, chosen
// off 100 Hz so sampling does not lock step with timer ticks).
const DefaultFreqHz = 99

// Config configures Open.
type Config struct {
	FreqHz int   // samples per second per CPU; 0 means DefaultFreqHz
	Event  Event // EventAuto unless forced by a flag
	// Interval is the time between two Reads; 0 means a second. The more samples can come in
	// it, the larger the kernel's tables are.
	Interval time.Duration
	// Requests tells the requests of Go web servers apart. It puts a probe into every
	// running program with Go's net/http.
	Requests bool
	// Xray also finds out when their answers are out, with a second probe. It switches
	// Requests on.
	Xray bool
	// Warn receives non-fatal problems, such as the cycles → cpu-clock fallback.
	// nil drops them.
	Warn func(msg string)
}

// tableSizes says how many places the kernel's tables get if so many samples can come between two
// Reads: for their counts and for their stacks. The kernel picks a stack's place by its hash and
// loses the stack if another one is there, so there are many more places than samples. Each one
// takes 1 KB: 17 MB up to 20 CPUs, 67 MB for 64, and never more than 270 MB.
func tableSizes(samples float64) (counts, stacks uint32) {
	size := func(places float64) uint32 { // a power of 2, as the kernel wants it
		return 1 << bits.Len(uint(min(max(places, 1<<14), 1<<18))-1)
	}
	return size(2 * samples), size(8 * samples)
}

// onlineCPUsPath lists the CPUs a perf event can be opened on (Linux).
const onlineCPUsPath = "/sys/devices/system/cpu/online"

// Sampler is a running sample source. Read drains everything collected since the
// previous Read (or since Open), so calling it once per interval gives that interval.
type Sampler interface {
	Read() (Batch, error)
	// Event is the event actually in use (never EventAuto).
	Event() Event
	// CPUs lists the CPUs a perf event is open on.
	CPUs() []int
	Close() error
}

// Record is one drained map entry: the sample plus the raw stack ids it came from.
type Record struct {
	Sample                   attrib.Sample
	UserStackID, KernStackID int32 // negative = no stack (errno from bpf_get_stackid)
}

// CPUStats are one CPU's counters for one Read (differences, not running totals).
type CPUStats struct {
	CPU         int
	Samples     uint64 // non-idle samples counted
	Weight      uint64 // Σ sample_period of those samples
	Idle        uint64 // samples on the idle task (skipped)
	Dropped     uint64 // samples lost because the counts map was full
	StackErrors uint64 // stack ids lost to stack-table collisions
}

// Batch is the result of one Read.
type Batch struct {
	Records []Record
	CPUs    []CPUStats // one per CPU in Sampler.CPUs, same order
	// MissingStacks counts stack ids that were in a key but not in the stack table any
	// more (the previous Read took them just after the sample). Those frames come back empty.
	MissingStacks int
	// Gap says why samples are missing: the counters of some CPUs had stopped. They run again
	// from now on. "" if nothing is missing.
	Gap string
	// Requests are the requests that the samples' tags mean, and those that began without
	// getting a sample. nil without Config.Requests.
	Requests []gohttp.Request
}

// Samples returns the batch's samples, ready for an attrib.Interval.
func (b Batch) Samples() []attrib.Sample {
	out := make([]attrib.Sample, len(b.Records))
	for i, r := range b.Records {
		out[i] = r.Sample
	}
	return out
}

// RawKey mirrors the eBPF struct sample_key (data contract in CLAUDE.md).
type RawKey struct {
	PID, TGID                uint32
	CgroupID                 uint64
	UserStackID, KernStackID int32
	Tag, Step                uint32
}

// RawValue mirrors the eBPF struct sample_value: what one key has added up.
type RawValue struct {
	Cycles  uint64 // summed sample_period
	Samples uint64
}

// StackLookup returns the frames stored under a stack id, or ok=false if it is gone.
type StackLookup func(id int32) (frames []uint64, ok bool)

// BuildRecords turns drained keys and values into Records, resolving stack ids with
// lookup. It asks for each stack only once, so lookup can delete it. Records with the same
// stack share its frames. Negative ids mean "no stack" and give nil frames. Entries without
// cycles are skipped. It returns how many non-negative ids were missing from the stack table.
func BuildRecords(keys []RawKey, values []RawValue, lookup StackLookup) ([]Record, int) {
	recs := make([]Record, 0, len(keys))
	stacks := make(map[int32][]uint64, len(keys))
	missing := 0
	resolve := func(id int32) []uint64 {
		if id < 0 {
			return nil
		}
		frames, ok := stacks[id]
		if ok {
			return frames
		}
		if frames, ok = lookup(id); !ok {
			missing++
			return nil
		}
		stacks[id] = frames
		return frames
	}
	for i, k := range keys {
		user, kernel := resolve(k.UserStackID), resolve(k.KernStackID)
		if values[i].Cycles == 0 {
			continue
		}
		recs = append(recs, Record{
			Sample: attrib.Sample{
				TGID: k.TGID, PID: k.PID, CgroupID: k.CgroupID,
				User:   user,
				Kernel: kernel,
				Weight: values[i].Cycles,
				Count:  values[i].Samples,
				Tag:    k.Tag,
				Step:   attrib.Step(k.Step),
			},
			UserStackID: k.UserStackID,
			KernStackID: k.KernStackID,
		})
	}
	return recs, missing
}

// TrimStack cuts a fixed-size stack-table value at its first zero address. The kernel
// stores frames innermost first and pads the rest with zeros, so the result keeps the
// leaf-first order attrib expects.
func TrimStack(frames []uint64) []uint64 {
	for i, a := range frames {
		if a == 0 {
			return frames[:i:i]
		}
	}
	return frames
}

// statsDelta subtracts prev from cur field by field. A counter that went backwards
// (map recreated) is reported as its current value.
func statsDelta(cur, prev CPUStats) CPUStats {
	sub := func(c, p uint64) uint64 {
		if c < p {
			return c
		}
		return c - p
	}
	return CPUStats{
		CPU:         cur.CPU,
		Samples:     sub(cur.Samples, prev.Samples),
		Weight:      sub(cur.Weight, prev.Weight),
		Idle:        sub(cur.Idle, prev.Idle),
		Dropped:     sub(cur.Dropped, prev.Dropped),
		StackErrors: sub(cur.StackErrors, prev.StackErrors),
	}
}

// ParseCPUList parses a kernel CPU list such as "0-3,6,8-9" (the format of
// /sys/devices/system/cpu/online) into sorted CPU numbers.
func ParseCPUList(s string) ([]int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("empty cpu list")
	}
	var cpus []int
	last := -1
	for _, part := range strings.Split(s, ",") {
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			return nil, fmt.Errorf("cpu list %q: %w", s, err)
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil {
				return nil, fmt.Errorf("cpu list %q: %w", s, err)
			}
		}
		if a < 0 || b < a || a <= last {
			return nil, fmt.Errorf("cpu list %q: bad or unsorted range %q", s, part)
		}
		for c := a; c <= b; c++ {
			cpus = append(cpus, c)
		}
		last = b
	}
	return cpus, nil
}
