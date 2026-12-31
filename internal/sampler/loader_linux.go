//go:build linux && amd64

package sampler

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"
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
	program               *ebpf.Program // the one that counts the samples
	counts, stacks, stats *ebpf.Map
	requests              *requestReader // nil without Config.Requests
	event                 Event
	freq                  int
	online                string // the list of CPUs that the perf events were opened for
	cpus                  []int
	fds                   []int            // one perf event per CPU, same order as cpus
	prev                  map[int]CPUStats // running totals at the previous Read, by CPU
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
	online, cpus, err := onlineCPUs()
	if err != nil {
		return nil, fmt.Errorf("sampler: %w", err)
	}
	// Kernels before 5.11 charge BPF maps to RLIMIT_MEMLOCK.
	if err := rlimit.RemoveMemlock(); err != nil {
		return nil, fmt.Errorf("sampler: remove memlock limit: %w", err)
	}

	s := &linuxSampler{online: online, freq: freq, prev: map[int]CPUStats{}}
	cfg.Requests = cfg.Requests || cfg.Xray
	all, every := programs(cfg), cmp.Or(cfg.Interval, time.Second)
	if s.loaded, err = load(all, float64(len(cpus)*freq)*every.Seconds()); err != nil {
		if cfg.Requests && ProbeLoad(false) == nil {
			return nil, fmt.Errorf("sampler: this kernel refuses -requests and -xray (older than 5.10, or locked with lockdown=confidentiality), the agent runs without them: %w", err)
		}
		return nil, fmt.Errorf("sampler: load eBPF program: %w", err)
	}
	s.program = s.loaded.Programs[all[0]]
	s.counts, s.stacks, s.stats = s.loaded.Maps["counts"], s.loaded.Maps["stacks"], s.loaded.Maps["stats"]
	if cfg.Requests {
		s.requests = newRequestReader(s.loaded, cfg.Warn)
	}
	var fds []int
	if s.event, fds, err = openEvents(cfg, cpus, freq); err == nil {
		err = s.start(cpus, fds)
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// onlineCPUs returns the CPUs that are switched on, as the kernel writes them ("0-11") and as
// numbers.
func onlineCPUs() (string, []int, error) {
	raw, err := os.ReadFile(onlineCPUsPath)
	if err != nil {
		return "", nil, err
	}
	cpus, err := ParseCPUList(string(raw))
	return string(raw), cpus, err
}

// programs are the eBPF programs that a configuration needs. The first one counts the samples.
func programs(cfg Config) []string {
	switch {
	case cfg.Xray:
		return []string{"on_sample_requests", "on_request", "on_answer"}
	case cfg.Requests:
		return []string{"on_sample_requests", "on_request"}
	}
	return []string{"on_sample"}
}

// ProbeLoad loads the programs that Open would load, with those for requests or without, and
// throws them away again. `ecobpf doctor` uses it: the version of a kernel says little about
// what it can do.
func ProbeLoad(requests bool) error {
	if err := rlimit.RemoveMemlock(); err != nil {
		return err
	}
	loaded, err := load(programs(Config{Xray: requests}), 0)
	if err == nil {
		loaded.Close()
	}
	return err
}

// load loads these programs, one for the samples and one for each probe. What isn't loaded
// costs nothing and can't fail. samples is how many can come between two Reads.
func load(programs []string, samples float64) (*ebpf.Collection, error) {
	spec, err := bpf.LoadSampler()
	if err != nil {
		return nil, err
	}
	spec.Maps["counts"].MaxEntries, spec.Maps["stacks"].MaxEntries = tableSizes(samples)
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

		Read_format: unix.PERF_FORMAT_TOTAL_TIME_ENABLED, // for stopped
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

// start lets the program count the samples of these perf events, in place of the ones before.
func (s *linuxSampler) start(cpus, fds []int) error {
	closeAll(s.fds)
	s.cpus, s.fds = cpus, fds
	for i, fd := range fds {
		if err := attach(fd, s.program.FD()); err != nil {
			return fmt.Errorf("sampler: attach to cpu %d: %w", cpus[i], err)
		}
	}
	return nil
}

// repair opens all perf events again if one has stopped, or if other CPUs are switched on now.
// When the computer goes to sleep, or a CPU is switched off, the kernel takes the events of
// those CPUs away and does not bring them back. It returns what is wrong with the interval of
// these stats, "" if nothing is.
func (s *linuxSampler) repair(stats []CPUStats) string {
	online, cpus, err := onlineCPUs()
	if err != nil {
		return ""
	}
	fine := online == s.online
	for i, c := range stats {
		fine = fine && (c.Samples+c.Idle > 0 || !stopped(s.fds[i]))
	}
	if fine {
		return ""
	}
	const what = "the counters of some CPUs had stopped, because the computer slept or a CPU was switched on or off"
	fds, err := openAll(s.event, cpus, s.freq)
	if err == nil {
		err = s.start(cpus, fds)
	}
	if err != nil {
		return fmt.Sprintf("%s. Opening them again failed, the next try is in the next interval: %v", what, err)
	}
	s.online = online
	return what
}

// stopped reports whether a perf event counts no more: the time that it has run stands still.
func stopped(fd int) bool {
	var before, after [16]byte // its count, and in the second half that time
	_, err := unix.Read(fd, before[:])
	_, err2 := unix.Read(fd, after[:])
	return err == nil && err2 == nil && [8]byte(before[8:]) == [8]byte(after[8:])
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

// Read drains the counts map, takes the stacks of its entries out of the stack table and
// returns per-CPU counter differences since the previous Read.
func (s *linuxSampler) Read() (Batch, error) {
	keys, values, err := s.drainCounts()
	if err != nil {
		return Batch{}, err
	}
	var b Batch
	b.Records, b.MissingStacks = BuildRecords(keys, values, s.takeStack)
	if b.CPUs, err = s.readStats(); err != nil {
		return b, err
	}
	if slices.ContainsFunc(b.CPUs, func(c CPUStats) bool { return c.Dropped > 0 }) {
		// These samples have no entry, so nobody would ever take their stacks.
		if err := clearMap(s.stacks); err != nil {
			return b, err
		}
	}
	b.Gap = s.repair(b.CPUs)
	if s.requests == nil {
		return b, nil
	}
	b.Requests, err = s.requests.read(b.Records)
	return b, err
}

// drainCounts reads and deletes every entry of the counts map. Keys are listed first,
// then each is looked up and deleted in one step, so concurrent adds are not lost.
func (s *linuxSampler) drainCounts() ([]RawKey, []RawValue, error) {
	listed, err := listKeys[bpf.SamplerSampleKey](s.counts)
	if err != nil {
		return nil, nil, fmt.Errorf("sampler: list counts: %w", err)
	}
	var v bpf.SamplerSampleValue
	keys := make([]RawKey, 0, len(listed))
	values := make([]RawValue, 0, len(listed))
	for _, k := range listed {
		err := take(s.counts, &k, &v)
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

// table is what take needs of a map in the kernel.
type table interface {
	LookupAndDelete(key, value any) error
	Lookup(key, value any) error
	Delete(key any) error
}

// take reads an entry of a hash map and deletes it. In one step nothing gets lost that the
// kernel adds in between, but kernels before 5.14 need two.
func take(m table, key, value any) error {
	err := m.LookupAndDelete(key, value)
	if errors.Is(err, ebpf.ErrNotSupported) {
		if err = m.Lookup(key, value); err == nil {
			err = m.Delete(key)
		}
	}
	return err
}

// takeStack reads a stack and gives its place in the table free. A sample that came with the
// same stack since drainCounts loses it, unless one more comes before the next Read; it then
// shows up in that Read's MissingStacks. All other new stacks stay.
func (s *linuxSampler) takeStack(id int32) ([]uint64, bool) {
	var frames [stackDepth]uint64
	if s.stacks.Lookup(uint32(id), &frames) != nil || s.stacks.Delete(uint32(id)) != nil {
		return nil, false
	}
	return slices.Clone(TrimStack(frames[:])), true
}

// listKeys lists the keys of a map from which nobody else deletes.
func listKeys[K any](m *ebpf.Map) ([]K, error) {
	var keys []K
	var last any // nil: start from the first key
	for {
		var next K
		err := m.NextKey(last, &next)
		if errors.Is(err, ebpf.ErrKeyNotExist) {
			return keys, nil
		}
		if err != nil {
			return nil, err
		}
		keys = append(keys, next)
		last = &keys[len(keys)-1]
	}
}

// clearMap deletes every key of a map with uint32 keys.
func clearMap(m *ebpf.Map) error {
	ids, err := listKeys[uint32](m)
	if err != nil {
		return fmt.Errorf("sampler: list stacks: %w", err)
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
		out[i] = statsDelta(cur, s.prev[cpu])
		s.prev[cpu] = cur
	}
	return out, nil
}
