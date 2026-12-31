package sampler

import (
	"errors"
	"maps"
	"reflect"
	"runtime"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
)

func TestEventStringParse(t *testing.T) {
	for _, e := range []Event{EventAuto, EventCycles, EventCPUClock} {
		got, err := ParseEvent(e.String())
		if err != nil || got != e {
			t.Errorf("ParseEvent(%q) = %v, %v; want %v", e.String(), got, err, e)
		}
	}
	if _, err := ParseEvent("instructions"); err == nil {
		t.Error("ParseEvent(instructions) should fail")
	}
	if got := Event(9).String(); got != "Event(9)" {
		t.Errorf("Event(9).String() = %q", got)
	}
}

func TestParseCPUList(t *testing.T) {
	tests := []struct {
		in   string
		want []int
		bad  bool
	}{
		{in: "0", want: []int{0}},
		{in: "0-3\n", want: []int{0, 1, 2, 3}},
		{in: "0-1,4,6-7", want: []int{0, 1, 4, 6, 7}},
		{in: "", bad: true},
		{in: "a", bad: true},
		{in: "0-b", bad: true},
		{in: "3-1", bad: true},
		{in: "2,1", bad: true},
		{in: "0-2,2", bad: true},
		{in: "-1", bad: true},
	}
	for _, tc := range tests {
		got, err := ParseCPUList(tc.in)
		if tc.bad {
			if err == nil {
				t.Errorf("ParseCPUList(%q) = %v, want error", tc.in, got)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParseCPUList(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
}

func TestTrimStack(t *testing.T) {
	tests := []struct{ in, want []uint64 }{
		{[]uint64{3, 2, 1, 0, 0}, []uint64{3, 2, 1}},
		{[]uint64{0, 0}, []uint64{}},
		{[]uint64{5, 6}, []uint64{5, 6}},
		{nil, nil},
	}
	for _, tc := range tests {
		got := TrimStack(tc.in)
		if len(got) != len(tc.want) || (len(got) > 0 && !reflect.DeepEqual(got, tc.want)) {
			t.Errorf("TrimStack(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
	// The trimmed slice must not let an append overwrite the padding of the original.
	in := []uint64{1, 0, 0}
	out := append(TrimStack(in), 9)
	if in[1] != 0 || out[1] != 9 {
		t.Errorf("TrimStack result shares capacity with its input")
	}
}

func TestBuildRecords(t *testing.T) {
	table := map[int32][]uint64{
		1: {0x401000, 0x400500}, // leaf first
		2: {0xffffffff81000000},
		3: {0x401200},
	}
	asked := map[int32]int{}
	lookup := func(id int32) ([]uint64, bool) {
		asked[id]++
		f, ok := table[id]
		return f, ok
	}
	keys := []RawKey{
		{PID: 11, TGID: 10, CgroupID: 7, UserStackID: 1, KernStackID: 2, Tag: 70, Step: 0x103},
		{PID: 12, TGID: 10, CgroupID: 7, UserStackID: -14, KernStackID: 2}, // -EFAULT: no user stack
		{PID: 13, TGID: 20, CgroupID: 8, UserStackID: 1, KernStackID: 99},  // 99 cleared already
		{PID: 14, TGID: 20, CgroupID: 8, UserStackID: 3, KernStackID: -17},
	}
	values := []RawValue{{1000, 4}, {500, 2}, {250, 1}, {0, 1}} // the last has no cycles: skipped
	recs, missing := BuildRecords(keys, values, lookup)

	if missing != 1 {
		t.Errorf("missing = %d, want 1", missing)
	}
	// Looking a stack up deletes it: once each, and also the one of the skipped entry.
	if want := map[int32]int{1: 1, 2: 1, 3: 1, 99: 1}; !maps.Equal(asked, want) {
		t.Errorf("asked for the stacks %v, want %v", asked, want)
	}
	if len(recs) != 3 {
		t.Fatalf("got %d records, want 3", len(recs))
	}
	r := recs[0]
	if r.Sample.TGID != 10 || r.Sample.PID != 11 || r.Sample.CgroupID != 7 || r.Sample.Weight != 1000 || r.Sample.Count != 4 {
		t.Errorf("record 0 ids/weight/count wrong: %+v", r.Sample)
	}
	if s := r.Sample.Step; r.Sample.Tag != 70 || s.Number() != 3 || !s.Answered() || s.Beside() || recs[1].Sample.Step != 0 {
		t.Errorf("record 0 tag/step wrong: %+v", r.Sample)
	}
	if !reflect.DeepEqual(r.Sample.User, table[1]) || !reflect.DeepEqual(r.Sample.Kernel, table[2]) {
		t.Errorf("record 0 stacks = %v / %v", r.Sample.User, r.Sample.Kernel)
	}
	if r.UserStackID != 1 || r.KernStackID != 2 {
		t.Errorf("record 0 raw ids = %d/%d", r.UserStackID, r.KernStackID)
	}
	if recs[1].Sample.User != nil || len(recs[1].Sample.Kernel) != 1 {
		t.Errorf("record 1: negative user id should give nil user stack, got %+v", recs[1].Sample)
	}
	if recs[2].Sample.Kernel != nil || len(recs[2].Sample.User) != 2 {
		t.Errorf("record 2: missing kernel id should give nil kernel stack, got %+v", recs[2].Sample)
	}

	b := Batch{Records: recs}
	s := b.Samples()
	if len(s) != 3 || s[2].Weight != 250 || s[0].TGID != 10 {
		t.Errorf("Batch.Samples() = %+v", s)
	}
}

func TestStatsDelta(t *testing.T) {
	prev := CPUStats{CPU: 2, Samples: 10, Weight: 1000, Idle: 4, Dropped: 1, StackErrors: 2}
	cur := CPUStats{CPU: 2, Samples: 25, Weight: 3000, Idle: 5, Dropped: 1, StackErrors: 3}
	want := CPUStats{CPU: 2, Samples: 15, Weight: 2000, Idle: 1, Dropped: 0, StackErrors: 1}
	if got := statsDelta(cur, prev); got != want {
		t.Errorf("statsDelta = %+v, want %+v", got, want)
	}
	// A counter that went backwards counts from zero.
	back := CPUStats{CPU: 2, Samples: 3, Weight: 30}
	if got := statsDelta(back, prev); got.Samples != 3 || got.Weight != 30 {
		t.Errorf("statsDelta after reset = %+v", got)
	}
}

func TestOpenStub(t *testing.T) {
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		t.Skip("real loader on this platform")
	}
	if _, err := Open(Config{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Open() error = %v, want ErrUnsupported", err)
	}
}

func TestMock(t *testing.T) {
	b := Batch{Records: []Record{{Sample: attrib.Sample{TGID: 1, Weight: 5}}}, CPUs: []CPUStats{{CPU: 0, Samples: 1}}}
	m := NewMock(b, EventAuto, []int{0})
	if m.Event() != EventCycles || len(m.CPUs()) != 1 || m.Close() != nil {
		t.Fatalf("mock = %+v", m)
	}
	got, err := m.Read()
	if err != nil || len(got.Records) != 1 || got.Records[0].Sample.Weight != 5 {
		t.Fatalf("Read = %+v, %v", got, err)
	}
	got.Records[0].Sample.Weight = 99 // a caller's change must not leak into the next Read
	again, _ := m.Read()
	if again.Records[0].Sample.Weight != 5 {
		t.Error("Read returned shared records")
	}
	if NewMock(b, EventCPUClock, nil).Event() != EventCPUClock {
		t.Error("event not kept")
	}
}

// The tables grow with the samples that can come between two Reads, so that a big server loses no
// more stacks than a laptop.
func TestTableSizes(t *testing.T) {
	for _, tc := range []struct {
		cpus           int
		seconds        float64
		counts, stacks uint32
	}{
		{1, 1, 1 << 14, 1 << 14}, {16, 1, 1 << 14, 1 << 14}, {64, 1, 1 << 14, 1 << 16}, {256, 1, 1 << 16, 1 << 18},
		{16, 5, 1 << 14, 1 << 16}, {2, 0.1, 1 << 14, 1 << 14}, {4096, 5, 1 << 18, 1 << 18},
	} {
		if counts, stacks := tableSizes(float64(tc.cpus*DefaultFreqHz) * tc.seconds); counts != tc.counts || stacks != tc.stacks {
			t.Errorf("%d CPUs, %v s: %d counts and %d stacks, want %d and %d", tc.cpus, tc.seconds, counts, stacks, tc.counts, tc.stacks)
		}
	}
}
