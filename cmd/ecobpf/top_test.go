package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/proclog"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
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
		{"raw with json", []string{"top", "-raw", "-json"}, 2, "", "-raw does not take"},
		{"bad pid", []string{"top", "-pid", "-3"}, 2, "", "not a valid pid"},
		{"bad event", []string{"top", "-raw", "-event", "llc"}, 2, "", "unknown event"},
		{"bad interval", []string{"top", "-raw", "-interval", "1ms"}, 2, "", "outside"},
		{"bad count", []string{"top", "-raw", "-count", "-1"}, 2, "", "-count"},
		{"bad freq", []string{"top", "-raw", "-freq", "0"}, 2, "", "-freq"},
		{"bad n", []string{"top", "-raw", "-n", "0"}, 2, "", "-n"},
		{"bad sort", []string{"top", "-sort", "comm"}, 2, "", "want self or total"},
		{"raw with sort", []string{"top", "-raw", "-sort", "total"}, 2, "", "-raw does not take"},
		{"raw by program", []string{"top", "-raw", "-by", "program"}, 2, "", "-raw does not take"},
		{"bad by", []string{"top", "-by", "comm"}, 2, "", "want process or program"},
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

// fakeTopSym names a few addresses of the fake batch below and counts Refresh calls.
type fakeTopSym struct {
	names     map[uint64]string
	kernelErr error
	refreshes int
}

func (f *fakeTopSym) Resolve(_ uint32, addr uint64) (string, string, bool) {
	if n, ok := f.names[addr]; ok {
		mod := "/opt/busyloop"
		if symbol.IsKernel(addr) {
			mod = "vmlinux"
		}
		return n, mod, true
	}
	return fmt.Sprintf("[unknown] 0x%x", addr), "", false
}
func (f *fakeTopSym) Refresh()                          { f.refreshes++ }
func (f *fakeTopSym) Kernel() (*symbol.Kallsyms, error) { return nil, f.kernelErr }

// busyBatch looks like one interval of the busyloop: pid 42 runs hot (70) and warm
// (30, some of it in the kernel), pid 7 is something else.
func busyBatch() sampler.Batch {
	const hot, warm, retRound, retMain = 0x401000, 0x402000, 0x403011, 0x404021
	cgroups := map[uint32]uint64{42: 1000}
	rec := func(tgid uint32, user, kern []uint64, w uint64) sampler.Record {
		return sampler.Record{Sample: attrib.Sample{TGID: tgid, PID: tgid, CgroupID: cgroups[tgid], User: user, Kernel: kern, Weight: w, Count: w / 50}}
	}
	return sampler.Batch{
		Records: []sampler.Record{
			rec(42, []uint64{hot, retRound, retMain}, nil, 700),
			rec(42, []uint64{warm, retRound, retMain}, nil, 250),
			rec(42, []uint64{warm, retRound, retMain}, []uint64{0xffffffff81000010, 0xffffffff81000101}, 50),
			rec(7, []uint64{0x500000}, nil, 1000),
		},
		CPUs:          []sampler.CPUStats{{CPU: 0, Samples: 99, Idle: 1}, {CPU: 1, Samples: 98, StackErrors: 2}},
		MissingStacks: 1,
	}
}

func busySym(kernelErr error) *fakeTopSym {
	return &fakeTopSym{kernelErr: kernelErr, names: map[uint64]string{
		0x401000: "main.hot", 0x402000: "main.warm", 0x403010: "main.round", 0x404020: "main.main",
		0x500000: "other.fn", 0xffffffff81000010: "clear_page", 0xffffffff81000100: "do_fault",
	}}
}

// The full view end to end: fake sampler → fake symbolizer → table or JSON.
func TestTopFullView(t *testing.T) {
	realS, realSym, realLog, realFS := openSampler, openSymbolizer, startLog, procFS
	defer func() { openSampler, openSymbolizer, startLog, procFS = realS, realSym, realLog, realFS }()
	startLog = func(*proclog.Log, fs.FS, []int) error { return nil }
	fake := &fakeSampler{batch: busyBatch()}
	openSampler = func(sampler.Config) (sampler.Sampler, error) { return fake, nil }
	procFS = fstest.MapFS{
		"proc/42/comm": {Data: []byte("busyloop\n")},
		"proc/7/comm":  {Data: []byte("other\n")},
	}
	var sym *fakeTopSym
	openSymbolizer = func(*proclog.Log) topSymbolizer { return sym }

	run1 := func(args ...string) (string, string, int) {
		var out, errOut bytes.Buffer
		code := run(append([]string{"top", "-interval", "100ms"}, args...), &out, &errOut)
		return out.String(), errOut.String(), code
	}

	// Table, filtered to the busyloop by comm: percentages are of its own weight.
	sym = busySym(nil)
	out, errOut, code := run1("-comm", "busyloop", "-count", "2", "-n", "3")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{
		"# event cpu-clock @ 99 Hz on 2 CPUs, interval 100ms",
		"event cpu-clock  samples 197 (idle 1)  comm busyloop: 50.0% of weight  functions 5",
		"rank   self%  total%  function",
		"   1   70.0%   70.0%  main.hot   busyloop  42/busyloop",
		"   2   25.0%   30.0%  main.warm  busyloop  42/busyloop",
		"   3    5.0%    5.0%  [kernel]   [kernel]  42/busyloop",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("table does not contain %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "other") || strings.Contains(out, "main.round") {
		t.Errorf("-n 3 / -comm filter not applied:\n%s", out)
	}
	if sym.refreshes != 2 {
		t.Errorf("Refresh called %d times, want once per interval (2)", sym.refreshes)
	}
	if strings.Contains(errOut, "lost their stack") {
		t.Errorf("a warning about 3 samples of 197:\n%s", errOut)
	}
	if strings.Contains(errOut, "kernel symbols") {
		t.Errorf("unexpected kallsyms warning: %s", errOut)
	}

	// By total, the function that calls all others comes first.
	sym = busySym(nil)
	if out, errOut, code := run1("-comm", "busyloop", "-count", "1", "-n", "1", "-sort", "total"); code != 0 || !strings.Contains(out, "   1    0.0%  100.0%  main.main  busyloop") {
		t.Errorf("-sort total: exit %d\n%s%s", code, out, errOut)
	}

	// With -by program, the end of a row says how many processes it adds up.
	sym = busySym(nil)
	if out, errOut, code := run1("-comm", "busyloop", "-count", "1", "-n", "1", "-by", "program"); code != 0 ||
		!strings.Contains(out, "module    program   processes\n   1   70.0%   70.0%  main.hot  busyloop  busyloop  1\n") {
		t.Errorf("-by program: exit %d\n%s%s", code, out, errOut)
	}

	// -kernel-detail with restricted kallsyms: warns once; kernel frames by name here
	// because the fake still names them.
	sym = busySym(symbol.ErrKallsymsRestricted)
	out, errOut, _ = run1("-pid", "42", "-kernel-detail", "-count", "1", "-n", "20")
	if !strings.Contains(errOut, "kernel symbols unavailable") || !strings.Contains(errOut, "-kernel-detail will show them as [unknown]") {
		t.Errorf("no kallsyms warning: %s", errOut)
	}
	for _, want := range []string{"clear_page", "do_fault", "vmlinux", "pid 42: 50.0% of weight", "main.round"} {
		if !strings.Contains(out, want) {
			t.Errorf("-kernel-detail output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "[kernel]") {
		t.Errorf("-kernel-detail still shows [kernel]:\n%s", out)
	}

	// JSON: one object per line, no header.
	sym = busySym(nil)
	out, _, code = run1("-json", "-count", "2")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 2 {
		t.Fatalf("json: exit %d, %d lines:\n%s", code, len(lines), out)
	}
	var iv topInterval
	if err := json.Unmarshal([]byte(lines[0]), &iv); err != nil {
		t.Fatal(err)
	}
	if iv.Event != "cpu-clock" || iv.CPUSamples != 197 || iv.StackErrors != 2 || iv.MissingStacks != 1 ||
		iv.Weight != 2000 || iv.ShownWeight != 2000 || iv.IntervalMS != 100 || len(iv.Rows) != 6 {
		t.Errorf("json interval = %+v", iv)
	}
	if r := iv.Rows[0]; r.Function != "other.fn" || r.Comm != "other" || r.SelfPct != 50 {
		t.Errorf("json first row = %+v", r)
	}

	// No matching process: header and "no samples".
	out, _, _ = run1("-pid", "999", "-count", "1")
	if !strings.Contains(out, "pid 999: 0.0% of weight") || !strings.Contains(out, "no samples") {
		t.Errorf("empty view:\n%s", out)
	}

	// Read error.
	fake.readErr = errors.New("map gone")
	if _, errOut, code := run1("-count", "1"); code != 1 || !strings.Contains(errOut, "map gone") {
		t.Errorf("read error: exit %d, %s", code, errOut)
	}
}

func TestTopJSONWriteError(t *testing.T) {
	v := &topView{o: topOptions{json: true}, s: &fakeSampler{}, sym: busySym(nil), programs: &proclog.Log{}, stdout: failWriter{}, stderr: &bytes.Buffer{}, warner: newWarner(&bytes.Buffer{})}
	if err := v.interval(time.Unix(0, 0), busyBatch()); err == nil {
		t.Error("write error not returned")
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

// A few samples always lose their stack. Many are worth a warning, but not one every second.
func TestWarnHealth(t *testing.T) {
	var out strings.Builder
	v := newWarner(&out)
	v.warnHealth(health{CPUSamples: 1000, StackErrors: 30, MissingStacks: 20})
	v.warnHealth(health{CPUSamples: 20, StackErrors: 9}) // an idle machine
	if out.Len() != 0 {
		t.Errorf("a few: %s", out.String())
	}
	for range 2 {
		v.warnHealth(health{CPUSamples: 1000, StackErrors: 40, MissingStacks: 20, Dropped: 7})
	}
	want := "warn: 60 of 1000 samples lost their stack, so that energy counts as [unknown] or [kernel] (shown once)\nwarn: 7 samples dropped: the counts map was full (shown once)\n"
	if out.String() != want {
		t.Errorf("many:\n%swant\n%s", out.String(), want)
	}
}
