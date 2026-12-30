//go:build linux && amd64

package sampler

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"unsafe"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/rlimit"
	"golang.org/x/sys/unix"

	"github.com/AkileshD/Eco-BPF-real-/internal/bpf"
)

// stackDepth must match MAX_STACK_DEPTH in sampler.bpf.c.
const stackDepth = 127

// maxFreqHz caps -freq. Far above this, sampling overhead itself shows up in the energy.
const maxFreqHz = 10000

type linuxSampler struct {
	loaded                *ebpf.Collection
	counts, stacks, stats *ebpf.Map
	requests              *requestReader // nil without Config.Requests
	fds                   []int          // one perf event per CPU, same order as cpus
	cpus                  []int
	event                 Event
	prev                  []CPUStats // running totals at the previous Read, same order as cpus
}

// Open loads the eBPF program and attaches it to a sampling perf event on every online
// CPU. It needs root (or CAP_BPF + CAP_PERFMON).
func Open(cfg Config) (Sampler, error) {
	freq := cfg.FreqHz
	if freq == 0 {
		freq = DefaultFreqHz
	}
	if freq < 1 || freq > maxFreqHz {
		return nil, fmt.Errorf("sampler: frequency %d Hz is outside 1 to %d", freq, maxFreqHz)
	}
	raw, err := os.ReadFile(onlineCPUsPath)
	if err != nil {
		return nil, fmt.Errorf("sampler: %w", err)
	}
	cpus, err := ParseCPUList(string(raw))
	if err != nil {
		return nil, fmt.Errorf("sampler: %w", err)
	}
	// Kernels before 5.11 charge BPF maps to RLIMIT_MEMLOCK.
	if err := rlimit.RemoveMemlock(); err != nil {
		return nil, fmt.Errorf("sampler: remove memlock limit: %w", err)
	}

	s := &linuxSampler{cpus: cpus, prev: make([]CPUStats, len(cpus))}
	cfg.Requests = cfg.Requests || cfg.Xray
	program, all := "on_sample", []string{"on_sample"}
	if cfg.Requests {
		program, all = "on_sample_requests", []string{"on_sample_requests", "on_request"}
	}
	if cfg.Xray {
		all = append(all, "on_answer")
	}
	if s.loaded, err = load(all); err != nil {
		return nil, fmt.Errorf("sampler: load eBPF program (run as root): %w", err)
	}
	s.counts, s.stacks, s.stats = s.loaded.Maps["counts"], s.loaded.Maps["stacks"], s.loaded.Maps["stats"]
	if cfg.Requests {
		s.requests = newRequestReader(s.loaded, cfg.Warn)
	}
	s.event, s.fds, err = openEvents(cfg, cpus, freq)
	if err != nil {
		s.loaded.Close()
		return nil, err
	}
	for i, fd := range s.fds {
		if err := attach(fd, s.loaded.Programs[program].FD()); err != nil {
			s.Close()
			return nil, fmt.Errorf("sampler: attach to cpu %d: %w", cpus[i], err)
		}
	}
	return s, nil
}

// load loads these programs, one for the samples and one for each probe. What isn't loaded
// costs nothing and can't fail.
func load(programs []string) (*ebpf.Collection, error) {
	spec, err := bpf.LoadSampler()
	if err != nil {
		return nil, err
	}
	for name := range spec.Programs {
		if !slices.Contains(programs, name) {
			delete(spec.Programs, name)
		}
	}
	if !slices.Contains(programs, "on_request") {
		for _, name := range []string{"servers", "goroutines", "requests"} {
			delete(spec.Maps, name)
		}
	}
	return ebpf.NewCollection(spec)
}

// openEvents opens the requested event on every CPU. EventAuto tries cycles first and
// falls back to cpu-clock (locked decision 2), reporting the reason through cfg.Warn.
func openEvents(cfg Config, cpus []int, freq int) (Event, []int, error) {
	if cfg.Event != EventAuto {
		fds, err := openAll(cfg.Event, cpus, freq)
		return cfg.Event, fds, err
	}
	fds, err := openAll(EventCycles, cpus, freq)
	if err == nil {
		return EventCycles, fds, nil
	}
	if cfg.Warn != nil {
		cfg.Warn(fmt.Sprintf("cpu cycles event unavailable (%v); falling back to cpu-clock, weights are CPU time", err))
	}
	fds, err2 := openAll(EventCPUClock, cpus, freq)
	if err2 != nil {
		return 0, nil, fmt.Errorf("%w; fallback: %w", err, err2)
	}
	return EventCPUClock, fds, nil
}

// perfAttr builds the perf_event_attr for a disabled, frequency-mode sampling event.
// The event is enabled only after the program is attached.
func perfAttr(ev Event, freq int) *unix.PerfEventAttr {
	attr := &unix.PerfEventAttr{
		Size:   uint32(unsafe.Sizeof(unix.PerfEventAttr{})),
		Sample: uint64(freq), // with PerfBitFreq this is sample_freq, not sample_period
		Bits:   unix.PerfBitFreq | unix.PerfBitDisabled,
	}
	switch ev {
	case EventCPUClock:
		attr.Type = unix.PERF_TYPE_SOFTWARE
		attr.Config = unix.PERF_COUNT_SW_CPU_CLOCK
	default:
		attr.Type = unix.PERF_TYPE_HARDWARE
		attr.Config = unix.PERF_COUNT_HW_CPU_CYCLES
	}
	return attr
}

// openAll opens ev on each CPU for all processes (pid -1). On error it closes what it
// opened.
func openAll(ev Event, cpus []int, freq int) ([]int, error) {
	attr := perfAttr(ev, freq)
	fds := make([]int, 0, len(cpus))
	for _, cpu := range cpus {
		fd, err := unix.PerfEventOpen(attr, -1, cpu, -1, unix.PERF_FLAG_FD_CLOEXEC)
		if err != nil {
			closeAll(fds)
			return nil, fmt.Errorf("perf_event_open %s on cpu %d: %w", ev, cpu, err)
		}
		fds = append(fds, fd)
	}
	return fds, nil
}

func closeAll(fds []int) {
	for _, fd := range fds {
		unix.Close(fd)
	}
}

// attach sets the program on a perf event and starts it. Closing fd detaches it.
func attach(fd, progFD int) error {
	if err := unix.IoctlSetInt(fd, unix.PERF_EVENT_IOC_SET_BPF, progFD); err != nil {
		return fmt.Errorf("PERF_EVENT_IOC_SET_BPF: %w", err)
	}
	if err := unix.IoctlSetInt(fd, unix.PERF_EVENT_IOC_ENABLE, 0); err != nil {
		return fmt.Errorf("PERF_EVENT_IOC_ENABLE: %w", err)
	}
	return nil
}

func (s *linuxSampler) Event() Event { return s.event }
func (s *linuxSampler) CPUs() []int  { return append([]int(nil), s.cpus...) }

// Close stops sampling and frees the eBPF objects.
func (s *linuxSampler) Close() error {
	closeAll(s.fds)
	s.fds = nil
	if s.requests != nil {
		s.requests.close()
	}
	s.loaded.Close()
	return nil
}

// Read drains the counts map, resolves its stack ids, clears the stack table and
// returns per-CPU counter differences since the previous Read.
func (s *linuxSampler) Read() (Batch, error) {
	keys, values, err := s.drainCounts()
	if err != nil {
		return Batch{}, err
	}
	var b Batch
	b.Records, b.MissingStacks = BuildRecords(keys, values, s.lookupStack)
	// Clear after resolving. A sample that lands between drainCounts and here can lose
	// its stack; it then shows up in the next Read's MissingStacks.
	if err := clearMap(s.stacks); err != nil {
		return Batch{}, err
	}
	if b.CPUs, err = s.readStats(); err != nil || s.requests == nil {
		return b, err
	}
	b.Requests, err = s.requests.read(b.Records)
	return b, err
}

// drainCounts reads and deletes every entry of the counts map. Keys are listed first,
// then each is looked up and deleted in one step, so concurrent adds are not lost.
func (s *linuxSampler) drainCounts() ([]RawKey, []RawValue, error) {
	var listed []bpf.SamplerSampleKey
	var next bpf.SamplerSampleKey
	var v bpf.SamplerSampleValue
	it := s.counts.Iterate()
	for it.Next(&next, &v) {
		listed = append(listed, next)
	}
	if err := it.Err(); err != nil {
		return nil, nil, fmt.Errorf("sampler: list counts: %w", err)
	}
	keys := make([]RawKey, 0, len(listed))
	values := make([]RawValue, 0, len(listed))
	for _, k := range listed {
		err := s.counts.LookupAndDelete(&k, &v)
		if errors.Is(err, ebpf.ErrNotSupported) { // hash LookupAndDelete needs 5.14+
			if err = s.counts.Lookup(&k, &v); err == nil {
				err = s.counts.Delete(&k)
			}
		}
		if errors.Is(err, ebpf.ErrKeyNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("sampler: drain counts: %w", err)
		}
		keys = append(keys, RawKey{
			PID: k.Pid, TGID: k.Tgid, CgroupID: k.CgroupId,
			UserStackID: k.UserStackId, KernStackID: k.KernStackId, Tag: k.Tag, Step: k.Step,
		})
		values = append(values, RawValue{Cycles: v.Cycles, Samples: v.Samples})
	}
	return keys, values, nil
}

func (s *linuxSampler) lookupStack(id int32) ([]uint64, bool) {
	var frames [stackDepth]uint64
	if err := s.stacks.Lookup(uint32(id), &frames); err != nil {
		return nil, false
	}
	return append([]uint64(nil), TrimStack(frames[:])...), true
}

// clearMap deletes every key of a map with uint32 keys.
func clearMap(m *ebpf.Map) error {
	var ids []uint32
	var id uint32
	var cur any // nil: start from the first key
	for {
		err := m.NextKey(cur, &id)
		if errors.Is(err, ebpf.ErrKeyNotExist) {
			break
		}
		if err != nil {
			return fmt.Errorf("sampler: list stacks: %w", err)
		}
		ids = append(ids, id)
		cur = id
	}
	for _, id := range ids {
		if err := m.Delete(id); err != nil && !errors.Is(err, ebpf.ErrKeyNotExist) {
			return fmt.Errorf("sampler: clear stacks: %w", err)
		}
	}
	return nil
}

// readStats reads the per-CPU running totals and returns the change since last time.
func (s *linuxSampler) readStats() ([]CPUStats, error) {
	var vals []bpf.SamplerCpuStats // one per possible CPU
	if err := s.stats.Lookup(uint32(0), &vals); err != nil {
		return nil, fmt.Errorf("sampler: read cpu stats: %w", err)
	}
	out := make([]CPUStats, len(s.cpus))
	for i, cpu := range s.cpus {
		var cur CPUStats
		if cpu < len(vals) {
			v := vals[cpu]
			cur = CPUStats{Samples: v.Samples, Weight: v.Weight, Idle: v.Idle,
				Dropped: v.Dropped, StackErrors: v.StackErrors}
		}
		cur.CPU = cpu
		out[i] = statsDelta(cur, s.prev[i])
		s.prev[i] = cur
	}
	return out, nil
}
