package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
)

// fakeSampler returns the same batch on every Read.
type fakeSampler struct {
	batch   sampler.Batch
	readErr error
	closed  bool
}

func (f *fakeSampler) Read() (sampler.Batch, error) { return f.batch, f.readErr }
func (f *fakeSampler) Event() sampler.Event         { return sampler.EventCPUClock }
func (f *fakeSampler) CPUs() []int                  { return []int{0, 1} }
func (f *fakeSampler) Close() error                 { f.closed = true; return nil }

func fakeBatch() sampler.Batch {
	rec := func(tgid uint32, u, k int32, user []uint64, w uint64) sampler.Record {
		return sampler.Record{
			Sample:      attrib.Sample{TGID: tgid, PID: tgid, User: user, Kernel: []uint64{0xffff}, Weight: w},
			UserStackID: u, KernStackID: k,
		}
	}
	return sampler.Batch{
		Records: []sampler.Record{
			rec(100, 1, 2, []uint64{0x401000, 0x400000}, 300),
			rec(100, 1, 2, []uint64{0x401000, 0x400000}, 300), // same pair: merged to 600
			rec(200, 5, -14, []uint64{0x402000}, 400),
			rec(300, -14, 7, nil, 100),
		},
		CPUs: []sampler.CPUStats{
			{CPU: 0, Samples: 10, Weight: 1000, Idle: 2},
			{CPU: 1, Samples: 5, Weight: 400, Dropped: 1, StackErrors: 1},
		},
		MissingStacks: 3,
	}
}

func TestPrintRaw(t *testing.T) {
	var out bytes.Buffer
	printRaw(&out, time.Date(2026, 12, 3, 10, 0, 1, 0, time.UTC), fakeBatch(), 2)
	got := out.String()
	for _, want := range []string{
		"10:00:01.000  samples 15  idle 2  dropped 1  stack-errors 1  missing-stacks 3  keys 4",
		"top 2 stack id pairs by weight:",
		"600  54.5%", // 600 of 1100, tgid 100 first
		"0x401000",   // user leaf
		"400  36.4%", // tgid 200 second
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output does not contain %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "     300 ") {
		t.Errorf("only the top 2 pairs should be printed:\n%s", got)
	}
	// Ties break by tgid, so output is stable.
	var a, b bytes.Buffer
	tie := sampler.Batch{Records: []sampler.Record{
		{Sample: attrib.Sample{TGID: 2, Weight: 5}, UserStackID: 1},
		{Sample: attrib.Sample{TGID: 1, Weight: 5}, UserStackID: 2},
		{Sample: attrib.Sample{TGID: 1, Weight: 5}, UserStackID: 1, KernStackID: 3},
		{Sample: attrib.Sample{TGID: 1, Weight: 5}, UserStackID: 1, KernStackID: 1},
	}}
	at := time.Unix(0, 0)
	printRaw(&a, at, tie, 10)
	printRaw(&b, at, tie, 10)
	if a.String() != b.String() {
		t.Error("printRaw output is not deterministic")
	}
	// Empty batch: no division by zero.
	var e bytes.Buffer
	printRaw(&e, at, sampler.Batch{}, 5)
	if !strings.Contains(e.String(), "top 0 stack id pairs") {
		t.Errorf("empty batch output: %s", e.String())
	}
}

func TestTopCLI(t *testing.T) {
	real := openSampler
	defer func() { openSampler = real }()

	fake := &fakeSampler{batch: fakeBatch()}
	var gotCfg sampler.Config
	openSampler = func(cfg sampler.Config) (sampler.Sampler, error) {
		gotCfg = cfg
		cfg.Warn("pretend fallback")
		return fake, nil
	}
	tests := []cliCase{
		{"raw", []string{"top", "-raw", "-interval", "100ms", "-count", "2", "-event", "cpu-clock", "-freq", "49"}, 0, "event cpu-clock @ 49 Hz on 2 CPUs", "warn: pretend fallback"},
		{"not raw", []string{"top"}, 1, "", "planned in S7"},
		{"bad event", []string{"top", "-raw", "-event", "llc"}, 2, "", "unknown event"},
		{"bad interval", []string{"top", "-raw", "-interval", "1ms"}, 2, "", "outside"},
		{"bad count", []string{"top", "-raw", "-count", "-1"}, 2, "", "-count"},
		{"bad freq", []string{"top", "-raw", "-freq", "0"}, 2, "", "-freq"},
		{"bad n", []string{"top", "-raw", "-n", "0"}, 2, "", "-n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { checkCLI(t, tc) })
	}
	if gotCfg.Event != sampler.EventCPUClock || gotCfg.FreqHz != 49 {
		t.Errorf("sampler config = %+v", gotCfg)
	}
	if !fake.closed {
		t.Error("sampler was not closed")
	}

	fake.readErr = errors.New("map gone")
	checkCLI(t, cliCase{"read error", []string{"top", "-raw", "-interval", "100ms", "-count", "1"}, 1, "", "map gone"})

	openSampler = func(sampler.Config) (sampler.Sampler, error) { return nil, sampler.ErrUnsupported }
	checkCLI(t, cliCase{"unsupported", []string{"top", "-raw", "-count", "1"}, 1, "", "eBPF sampling needs Linux"})
}

// checkCLI runs one cliCase and checks its exit code and output.
func checkCLI(t *testing.T, tc cliCase) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if got := run(tc.args, &stdout, &stderr); got != tc.wantCode {
		t.Errorf("%s: exit code = %d, want %d (stderr %q)", tc.name, got, tc.wantCode, stderr.String())
	}
	if !strings.Contains(stdout.String(), tc.wantOut) {
		t.Errorf("%s: stdout %q does not contain %q", tc.name, stdout.String(), tc.wantOut)
	}
	if !strings.Contains(stderr.String(), tc.wantErr) {
		t.Errorf("%s: stderr %q does not contain %q", tc.name, stderr.String(), tc.wantErr)
	}
}
