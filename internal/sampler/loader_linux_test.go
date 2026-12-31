//go:build linux && amd64

package sampler

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"
)

func TestPerfAttr(t *testing.T) {
	a := perfAttr(EventCycles, 99)
	if a.Type != unix.PERF_TYPE_HARDWARE || a.Config != unix.PERF_COUNT_HW_CPU_CYCLES {
		t.Errorf("cycles attr type/config = %d/%d", a.Type, a.Config)
	}
	if a.Sample != 99 || a.Bits&unix.PerfBitFreq == 0 || a.Bits&unix.PerfBitDisabled == 0 {
		t.Errorf("cycles attr must be frequency mode, 99 Hz, starting disabled: %+v", a)
	}
	if a.Size == 0 {
		t.Error("attr size not set")
	}
	c := perfAttr(EventCPUClock, 49)
	if c.Type != unix.PERF_TYPE_SOFTWARE || c.Config != unix.PERF_COUNT_SW_CPU_CLOCK || c.Sample != 49 {
		t.Errorf("cpu-clock attr = %+v", c)
	}
}

// oldTable is a map of a kernel before 5.14, which can't read and delete in one step. Debian 11
// has one: serve -requests stopped there after its first second.
type oldTable map[uint32]uint64

func (m oldTable) LookupAndDelete(_, _ any) error {
	return fmt.Errorf("lookup and delete: %w", ebpf.ErrNotSupported)
}

func (m oldTable) Lookup(key, value any) error {
	v, ok := m[key.(uint32)]
	if !ok {
		return ebpf.ErrKeyNotExist
	}
	*value.(*uint64) = v
	return nil
}

func (m oldTable) Delete(key any) error {
	delete(m, key.(uint32))
	return nil
}

func TestTakeOnAnOldKernel(t *testing.T) {
	m, got := oldTable{7: 42, 8: 43}, uint64(0)
	if err := take(m, uint32(7), &got); err != nil || got != 42 || len(m) != 1 {
		t.Errorf("take = %d, %v, and %d entries are left; want 42 and 1", got, err, len(m))
	}
	if err := take(m, uint32(7), &got); !errors.Is(err, ebpf.ErrKeyNotExist) {
		t.Errorf("taking it again: %v, want ErrKeyNotExist", err)
	}
}

func TestOpenBadFreq(t *testing.T) {
	if _, err := Open(Config{FreqHz: maxFreqHz + 1}); err == nil {
		t.Error("Open with too high a frequency should fail")
	}
}

// TestPrivilegedSmoke loads and runs the real program. It needs root, so it is skipped
// in a normal `go test`; CI runs it with sudo. cpu-clock is used because CI VMs usually
// have no hardware PMU.
func TestPrivilegedSmoke(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	s, err := Open(Config{Event: EventCPUClock, FreqHz: 999})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Event() != EventCPUClock || len(s.CPUs()) == 0 {
		t.Fatalf("event %v on %d CPUs", s.Event(), len(s.CPUs()))
	}
	// Keep one CPU busy so there is something to sample.
	stop := time.Now().Add(300 * time.Millisecond)
	for x := 0; time.Now().Before(stop); x++ {
		_ = x * x
	}
	b, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	var samples, weight uint64
	for _, c := range b.CPUs {
		samples += c.Samples
		weight += c.Weight
	}
	t.Logf("samples %d, weight %d, records %d, missing stacks %d", samples, weight, len(b.Records), b.MissingStacks)
	if samples == 0 || weight == 0 || len(b.Records) == 0 {
		t.Fatal("no samples collected")
	}
	var recWeight uint64
	for _, r := range b.Records {
		recWeight += r.Sample.Weight
	}
	if recWeight == 0 {
		t.Error("records carry no weight")
	}
	// A second read drains only what arrived since the first.
	if _, err := s.Read(); err != nil {
		t.Fatal(err)
	}
}

// TestPrivilegedCPUComesBack switches one CPU off and on again. That is what happens to all but
// the first when the computer goes to sleep.
func TestPrivilegedCPUComesBack(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	s, err := Open(Config{Event: EventCPUClock, FreqHz: 999})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cpus := s.CPUs()
	last := cpus[len(cpus)-1]
	online := fmt.Sprintf("/sys/devices/system/cpu/cpu%d/online", last)
	if err := os.WriteFile(online, []byte("0"), 0); err != nil {
		t.Skip("no CPU can be switched off here: ", err)
	}
	if err := os.WriteFile(online, []byte("1"), 0); err != nil {
		t.Fatal(err)
	}
	for i, wantGap := range []bool{false, true, false} { // the first batch has samples from before
		b, err := s.Read()
		if err != nil {
			t.Fatal(err)
		}
		c := b.CPUs[len(b.CPUs)-1]
		t.Logf("batch %d: %+v %q", i+1, c, b.Gap)
		if c.CPU != last || b.Gap != "" != wantGap || i > 0 && c.Samples+c.Idle > 0 == wantGap {
			t.Errorf("batch %d: %+v, gap %q", i+1, c, b.Gap)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
