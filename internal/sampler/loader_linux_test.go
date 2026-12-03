//go:build linux && amd64

package sampler

import (
	"os"
	"testing"
	"time"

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
