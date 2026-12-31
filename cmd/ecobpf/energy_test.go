package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/calibrate"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/proclog"
	"github.com/AkileshD/Eco-BPF-real-/internal/rapl"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// scriptSource is an EnergySource whose n-th reading (n = 0 for NewMeter's) comes
// from read.
type scriptSource struct {
	n    int
	read func(n int) (uint64, error)
}

func (s *scriptSource) ReadUJ() (uint64, error) { v, err := s.read(s.n); s.n++; return v, err }
func (s *scriptSource) MaxRangeUJ() uint64      { return 1 << 40 }
func (s *scriptSource) Name() string            { return "script" }

// steps returns readings 0, 2 J, 4 J, ...: 2 J per interval.
func steps(n int) (uint64, error) { return uint64(n) * 2_000_000, nil }

// energyEnv replaces the sampler, meter, symbolizer, /proc and environment for one
// test and restores them afterwards.
func energyEnv(t *testing.T, s sampler.Sampler, read func(int) (uint64, error)) *fakeTopSym {
	t.Helper()
	realS, realSym, realMeter, realLog, realFS, realEnv := openSampler, openEnergySymbolizer, openEnergyMeter, startLog, procFS, getenv
	t.Cleanup(func() {
		openSampler, openEnergySymbolizer, openEnergyMeter, startLog, procFS, getenv = realS, realSym, realMeter, realLog, realFS, realEnv
	})
	startLog = func(*proclog.Log, fs.FS, []int) error { return nil }
	openSampler = func(sampler.Config) (sampler.Sampler, error) {
		if s == nil {
			return nil, sampler.ErrUnsupported
		}
		return s, nil
	}
	sym := busySym(nil)
	openEnergySymbolizer = func(*proclog.Log) energySymbolizer { return sym }
	openEnergyMeter = func(sf *sourceFlags) (*rapl.Meter, string, error) {
		if read == nil {
			return sf.meter()
		}
		m, err := rapl.NewMeter(&scriptSource{read: read}, nil, sf.maxWatts)
		return m, "script", err
	}
	procFS = fstest.MapFS{
		"proc/42/comm": {Data: []byte("busyloop\n")},
		"proc/7/comm":  {Data: []byte("other\n")},
	}
	dir := t.TempDir()
	getenv = func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return dir
		}
		return ""
	}
	return sym
}

func runEnergyCLI(args ...string) (string, string, int) {
	var out, errOut bytes.Buffer
	code := run(append([]string{"energy", "-interval", "100ms"}, args...), &out, &errOut)
	return out.String(), errOut.String(), code
}

func TestEnergyFlags(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	for _, tc := range []cliCase{
		{"bad interval", []string{"energy", "-interval", "1ms"}, 2, "", "outside"},
		{"bad mock", []string{"energy", "-mock-watts", "-1"}, 2, "", "-mock-watts"},
		{"mock watts without a number", []string{"energy", "-mock-watts", "NaN"}, 2, "", "-mock-watts must be between 0 and"},
		{"mock watts without an end", []string{"energy", "-mock-watts", "Inf"}, 2, "", "-mock-watts must be between 0 and"},
		{"no number for the highest watts", []string{"energy", "-mock-watts", "15", "-max-watts", "NaN"}, 2, "", "-max-watts must be > 0"},
		{"idle watts without a number", []string{"energy", "-mock-watts", "15", "-idle-watts", "NaN"}, 2, "", "-idle-watts must be a number"},
		{"bad count", []string{"energy", "-count", "-1"}, 2, "", "-count"},
		{"bad freq", []string{"energy", "-freq", "0"}, 2, "", "-freq"},
		{"bad n", []string{"energy", "-n", "0"}, 2, "", "-n"},
		{"bad pid", []string{"energy", "-pid", "-2"}, 2, "", "not a valid pid"},
		{"bad event", []string{"energy", "-event", "llc"}, 2, "", "unknown event"},
		{"bad sort", []string{"energy", "-sort", "name"}, 2, "", "want self or total"},
		{"sorted handlers", []string{"energy", "-endpoints", "-sort", "total"}, 2, "", "does not take -sort"},
		{"handlers by program", []string{"energy", "-endpoints", "-by", "program"}, 2, "", "does not take -sort or -by"},
		{"bad by", []string{"energy", "-by", "pid"}, 2, "", "want process or program"},
		{"handlers of the kernel", []string{"energy", "-endpoints", "-kernel-detail"}, 2, "", "does not take -kernel-detail"},
		{"unknown flag", []string{"energy", "-raw"}, 2, "", "flag provided but not defined"},
	} {
		t.Run(tc.name, func(t *testing.T) { checkCLI(t, tc) })
	}
}

// End to end: fake sampler + scripted RAPL (2 J per interval) + fake symbolizer → table.
func TestEnergyTable(t *testing.T) {
	fake := &fakeSampler{batch: busyBatch()}
	sym := energyEnv(t, fake, steps)
	out, errOut, code := runEnergyCLI("-idle-watts", "0", "-count", "2", "-comm", "busyloop", "-n", "3")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	// busyBatch weights: pid 42 hot 700, warm 250 + 50 (kernel), pid 7 1000; Σ 2000. That is
	// one sample for every 50, so 0.05 J each. The ±: 1.96·√(14·(1 − 14/40) + 1)·0.05 J = 0.3114 J.
	for _, want := range []string{
		"# energy source script, idle 0.00 W (-idle-watts); event cpu-clock @ 99 Hz on 2 CPUs, interval 100ms",
		"# per-function joules are estimates",
		"package 2.000 J  idle 0.000 J  active 2.000 J  unattributed 0.000 J  comm busyloop: 1.000 J  functions 5",
		"rank    self J        ±   total J        ±   self%  function",
		"   1    0.7000   0.3114    0.7000   0.3114   70.0%  main.hot   busyloop  42/busyloop",
		"   2    0.2500   0.2272    0.3000   0.2420   25.0%  main.warm  busyloop  42/busyloop",
		"   3    0.0500   0.1377    0.0500   0.1377    5.0%  [kernel]   [kernel]  42/busyloop",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("table lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "other") {
		t.Errorf("-comm filter not applied:\n%s", out)
	}
	if sym.refreshes != 2 {
		t.Errorf("Refresh called %d times, want 2", sym.refreshes)
	}
	for _, w := range []string{"1 stacks were gone", "2 stack-table collisions"} {
		if n := strings.Count(errOut, w); n != 1 {
			t.Errorf("warning %q printed %d times:\n%s", w, n, errOut)
		}
	}
	if !fake.closed {
		t.Error("sampler not closed")
	}

	// With -sort total, a caller comes before what it calls.
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	out, _, _ = runEnergyCLI("-idle-watts", "0", "-count", "1", "-comm", "busyloop", "-n", "2", "-sort", "total")
	if !strings.Contains(out, "   1    0.0000   0.0980    1.0000   0.3250    0.0%  main.main") {
		t.Errorf("-sort total:\n%s", out)
	}
	// With -by program, the end of a row says how many processes it adds up.
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	out, _, _ = runEnergyCLI("-idle-watts", "0", "-count", "1", "-comm", "busyloop", "-n", "1", "-by", "program")
	if !strings.Contains(out, "function  module    program   processes\n   1    0.7000   0.3114    0.7000   0.3114   70.0%  main.hot  busyloop  busyloop  1\n") {
		t.Errorf("-by program:\n%s", out)
	}

	// Idle above package power: warned once, active clamped.
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	out, errOut, _ = runEnergyCLI("-idle-watts", "400", "-count", "2")
	if strings.Count(errOut, "is above package power") != 1 || !strings.Contains(out, "active 0.000 J") {
		t.Errorf("idle > package:\n%s\n%s", out, errOut)
	}

	// No matching process.
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	out, _, _ = runEnergyCLI("-idle-watts", "0", "-pid", "999", "-count", "1")
	if !strings.Contains(out, "pid 999: 0.000 J") || !strings.Contains(out, "no samples") {
		t.Errorf("empty view:\n%s", out)
	}
}

// The -json shape: exact top-level and row keys, and the invariant on the numbers.
func TestUnnamed(t *testing.T) {
	row := func(function, module string, pct float64) energy.Row {
		return energy.Row{Function: function, Module: module, SelfPct: pct}
	}
	redis, libc := "/usr/bin/redis-server", "/usr/lib/x86_64-linux-gnu/libc.so.6"
	rows := []energy.Row{row("main.hot", "/bin/app", 60), row("[unknown] libc.so.6+0x10", libc, 4), row("[unknown] redis-server+0x10", redis, 3),
		row("[unknown] redis-server+0x20", redis, 2.4), row("[unknown] 0x7f00", "", 20), row("[unknown] x+0x1", "/tmp/x", 9), row("[unknown] y+0x1", "/usr/bin/y (deleted)", 8), row("[unknown] z+0x1", "/usr/local/bin/z", 8), row("[kernel]", "[kernel]", 1.6)}
	if got, want := unnamed(rows), "9% of this is in code without function names."; !strings.HasPrefix(got, want) || !strings.HasSuffix(got, "debugfiles.sh "+redis+" "+libc) {
		t.Errorf("got %q", got)
	}
	if got := unnamed(rows[:2]); got != "" {
		t.Errorf("4%% is not worth a hint, got %q", got)
	}
}

func TestEnergyJSON(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	out, errOut, code := runEnergyCLI("-idle-watts", "0", "-json", "-count", "2", "-n", "50")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 2 {
		t.Fatalf("exit %d, %d lines (no header in JSON mode):\n%s\n%s", code, len(lines), out, errOut)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &m); err != nil {
		t.Fatal(err)
	}
	wantKeys := []string{
		"active_j", "cpu_samples", "cpus", "dropped", "event", "functions", "idle", "idle_exceeds_package",
		"idle_j", "idle_watts", "interval_ms", "invariant_err_uj", "invariant_ok", "missing_stacks",
		"package_j", "processes", "rows", "shown_j", "source", "stack_errors", "time", "unattributed_j",
	}
	if got := keys(m); strings.Join(got, ",") != strings.Join(wantKeys, ",") {
		t.Errorf("top-level keys:\n got %v\nwant %v", got, wantKeys)
	}
	rows := m["rows"].([]any)
	wantRow := []string{"comm", "function", "module", "pid", "rank", "self_j", "self_margin_j", "self_pct", "self_samples", "self_weight",
		"total_j", "total_margin_j", "total_pct", "total_samples", "total_weight"}
	if got := keys(rows[0].(map[string]any)); strings.Join(got, ",") != strings.Join(wantRow, ",") {
		t.Errorf("row keys: %v", got)
	}
	if got := keys(m["processes"].([]any)[0].(map[string]any)); strings.Join(got, ",") != "cgroup_id,comm,energy_j,pid" {
		t.Errorf("process keys: %v", got)
	}

	var iv energyInterval
	if err := json.Unmarshal([]byte(lines[1]), &iv); err != nil {
		t.Fatal(err)
	}
	if iv.Source != "script" || iv.Event != "cpu-clock" || iv.CPUSamples != 197 || iv.PackageJ != 2 || !iv.InvariantOK || iv.Functions != 6 {
		t.Errorf("interval = %+v", iv)
	}
	sum := iv.UnattributedJ
	for _, r := range iv.Rows {
		sum += r.SelfJ
	}
	if math.Abs(sum-iv.ActiveJ) > 1e-9 {
		t.Errorf("Σ self + unattributed = %v, active %v", sum, iv.ActiveJ)
	}
	if r := iv.Rows[0]; r.Function != "other.fn" || r.Comm != "other" || r.SelfJ != 1 || r.Module != "/opt/busyloop" {
		t.Errorf("first row = %+v", r)
	}
}

func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// An implausible RAPL interval (counter reset) is skipped with a warning; the run goes on.
func TestEnergyImplausible(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, func(n int) (uint64, error) {
		switch n {
		case 0, 1:
			return uint64(n) * 1_000_000, nil
		case 2:
			return 5, nil // went backwards: read as a wrap, implies ~10^7 W
		}
		return 5 + uint64(n-2)*1_000_000, nil
	})
	out, errOut, code := runEnergyCLI("-idle-watts", "0", "-count", "3")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if strings.Count(errOut, "warn: interval skipped") != 1 || strings.Count(out, "package 1.000 J") != 2 {
		t.Errorf("implausible interval:\n%s\n%s", out, errOut)
	}
}

// waking has a gap in its third batch, as after a sleep of the computer.
type waking struct {
	fakeSampler
	reads int
}

func (f *waking) Read() (sampler.Batch, error) {
	f.reads++
	b := f.batch
	if f.reads == 3 {
		b.Gap = "the counters had stopped"
	}
	return b, nil
}

// An interval without the samples of some CPUs is skipped, and the log of the programs starts
// again with the sampler.
func TestGap(t *testing.T) {
	for _, c := range []struct {
		args            []string
		table, warning  string
		tables, started int
	}{
		{[]string{"energy", "-idle-watts", "0"}, "package 2.000 J", "warn: interval skipped: the counters had stopped\n", 2, 2},
		{[]string{"top"}, "event cpu-clock  samples", "warn: the counters had stopped\n", 2, 2},
		{[]string{"top", "-raw"}, "cpu   samples", "warn: the counters had stopped\n", 3, 0},
	} {
		energyEnv(t, &waking{fakeSampler: fakeSampler{batch: busyBatch()}}, steps)
		realSym, starts := openSymbolizer, 0
		openSymbolizer = func(*proclog.Log) topSymbolizer { return busySym(nil) }
		startLog = func(*proclog.Log, fs.FS, []int) error { starts++; return nil }
		var out, errOut bytes.Buffer
		code := run(append(c.args, "-interval", "100ms", "-count", "3"), &out, &errOut)
		openSymbolizer = realSym
		if code != 0 || strings.Count(out.String(), c.table) != c.tables || strings.Count(errOut.String(), c.warning) != 1 || starts != c.started {
			t.Errorf("%v: exit %d, log started %d times\n%s%s", c.args, code, starts, &out, &errOut)
		}
	}
}

func TestEnergyIdleBaseline(t *testing.T) {
	// From calibration.json under $XDG_CONFIG_HOME.
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	p, _ := calibrate.DefaultPath(getenv)
	save := func(source string) {
		if err := calibrate.Save(p, calibrate.Calibration{Version: calibrate.SchemaVersion, Watts: 3, Source: source}); err != nil {
			t.Fatal(err)
		}
	}
	save("script")
	out, errOut, _ := runEnergyCLI("-count", "1")
	if !strings.Contains(out, filepath.Join("ecobpf", "calibration.json")+")") || strings.Contains(errOut, "idle baseline") {
		t.Errorf("calibration not used:\n%s\n%s", out, errOut)
	}
	// One that was tried out with made-up watts says little about real ones.
	save("mock")
	if _, errOut, _ = runEnergyCLI("-count", "1"); !strings.Contains(errOut, "was taken from mock, and the energy comes from script") {
		t.Errorf("no word about the other source:\n%s", errOut)
	}
	save("script")
	if _, errOut, _ = runEnergyCLI("-count", "1", "-mock-watts", "15"); strings.Contains(errOut, "was taken from") {
		t.Errorf("made-up watts go with any baseline:\n%s", errOut)
	}
	// The flag wins over the file.
	out, _, _ = runEnergyCLI("-count", "1", "-idle-watts", "1.5")
	if !strings.Contains(out, "idle 1.50 W (-idle-watts)") {
		t.Errorf("flag not used:\n%s", out)
	}
	// Neither: warn, use 0 W.
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	out, errOut, code := runEnergyCLI("-count", "1")
	if code != 0 || !strings.Contains(errOut, "no idle baseline") || !strings.Contains(out, "idle 0.00 W (none)") {
		t.Errorf("no baseline:\n%s\n%s", out, errOut)
	}
}

// On a system without eBPF, -mock-watts falls back to the built-in fake workload.
// The request handlers of a made-up server, and the same numbers as JSON.
func TestEnergyEndpoints(t *testing.T) {
	args := []string{"-mock-watts", "15.6", "-idle-watts", "3.6", "-mock-workload", "campus", "-count", "1", "-endpoints"}
	energyEnv(t, nil, nil)
	out, errOut, code := runEnergyCLI(append(args, "-n", "2")...)
	for _, want := range []string{"handlers 9\n", "  handler  ", "%  web.(*Server).search  ", "  1204/oncampus\n", "%  7 more (-n 9)", "%  in no request handler"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("exit %d, no %q:\n%s%s", code, want, out, errOut)
		}
	}
	out, _, _ = runEnergyCLI(append(args, "-comm", "caddy")...)
	if !strings.Contains(out, "  comm caddy: ") || !strings.Contains(out, "handlers 3\n") || !strings.Contains(out, "  file_server ") || strings.Contains(out, "more (") || strings.Contains(out, "oncampus") {
		t.Errorf("-comm caddy:\n%s", out)
	}
	if out, _, _ := runEnergyCLI(append(args, "-pid", "9")...); !strings.Contains(out, "handlers 0\nno samples\n") {
		t.Errorf("-pid 9:\n%s", out)
	}
	out, _, _ = runEnergyCLI(append(args, "-json")...)
	var r api.EndpointsResponse
	if err := json.Unmarshal([]byte(out), &r); err != nil || r.Count != 9 || len(r.Endpoints) != 9 || r.Window.Intervals != 1 {
		t.Fatalf("-json: %v\n%s", err, out)
	}
	sum := r.OtherJ
	for _, e := range r.Endpoints {
		sum += e.EnergyJ
	}
	if math.Abs(sum-r.Window.ActiveJ) > 1e-9*sum || r.Endpoints[0].Name == "" {
		t.Errorf("the handlers add up to %v J, active energy is %v J: %+v", sum, r.Window.ActiveJ, r.Endpoints[0])
	}
}

func TestEnergyKernelDetail(t *testing.T) {
	sym := energyEnv(t, &fakeSampler{batch: busyBatch()}, func(i int) (uint64, error) { return uint64(i) * 1_000_000, nil })
	args := []string{"-idle-watts", "0", "-count", "1"}
	kernelRow := regexp.MustCompile(`(?m)^.*clear_page +vmlinux +42/busyloop$`)
	if out, errOut, code := runEnergyCLI(args...); code != 0 || kernelRow.MatchString(out) || !strings.Contains(out, "[kernel]") {
		t.Errorf("without the flag: exit %d\n%s%s", code, out, errOut)
	}
	args = append(args, "-kernel-detail")
	if out, errOut, code := runEnergyCLI(args...); code != 0 || !kernelRow.MatchString(out) {
		t.Errorf("exit %d\n%s%s", code, out, errOut)
	}
	sym.kernelErr = symbol.ErrKallsymsRestricted
	if out, errOut, code := runEnergyCLI(args...); code != 0 || kernelRow.MatchString(out) || !strings.Contains(errOut, "no -kernel-detail: kallsyms addresses are hidden") {
		t.Errorf("hidden addresses: exit %d\n%s%s", code, out, errOut)
	}
}

func TestEnergyMockWorkload(t *testing.T) {
	energyEnv(t, nil, nil)
	out, errOut, code := runEnergyCLI("-mock-watts", "15", "-idle-watts", "5", "-count", "1", "-comm", "busyloop")
	if code != 0 || !strings.Contains(errOut, "built-in fake workload") {
		t.Fatalf("exit %d:\n%s", code, errOut)
	}
	for _, want := range []string{"energy source mock", "event cycles", "70.0%  main.hot", "30.0%  main.warm", "4242/busyloop"} {
		if !strings.Contains(out, want) {
			t.Errorf("mock output lacks %q:\n%s", want, out)
		}
	}
	// Without -mock-watts the missing sampler is an error.
	if _, errOut, code := runEnergyCLI("-count", "1"); code != 1 || !strings.Contains(errOut, "eBPF sampling needs Linux") {
		t.Errorf("no sampler: exit %d, %s", code, errOut)
	}
}

func TestEnergyErrors(t *testing.T) {
	// Meter cannot open.
	energyEnv(t, &fakeSampler{batch: busyBatch()}, func(int) (uint64, error) { return 0, errors.New("no powercap") })
	if _, errOut, code := runEnergyCLI("-count", "1"); code != 1 || !strings.Contains(errOut, "no powercap") {
		t.Errorf("meter open: exit %d, %s", code, errOut)
	}
	// A later RAPL read fails (not implausible): exit 1.
	energyEnv(t, &fakeSampler{batch: busyBatch()}, func(n int) (uint64, error) {
		if n > 0 {
			return 0, errors.New("read energy_uj: permission denied")
		}
		return 0, nil
	})
	if _, errOut, code := runEnergyCLI("-count", "1", "-idle-watts", "0"); code != 1 || !strings.Contains(errOut, "permission denied") {
		t.Errorf("meter read: exit %d, %s", code, errOut)
	}
	// Sampler read fails.
	energyEnv(t, &fakeSampler{batch: busyBatch(), readErr: errors.New("map gone")}, steps)
	if _, errOut, code := runEnergyCLI("-count", "1", "-idle-watts", "0"); code != 1 || !strings.Contains(errOut, "map gone") {
		t.Errorf("sampler read: exit %d, %s", code, errOut)
	}
	// Sampler read fails after the first (draining) read.
	fs := &failAfter{fakeSampler: fakeSampler{batch: busyBatch()}, ok: 1}
	energyEnv(t, fs, steps)
	if _, errOut, code := runEnergyCLI("-count", "1", "-idle-watts", "0"); code != 1 || !strings.Contains(errOut, "map gone") {
		t.Errorf("sampler read in loop: exit %d, %s", code, errOut)
	}
	// JSON write error.
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	var errOut bytes.Buffer
	if code := run([]string{"energy", "-interval", "100ms", "-count", "1", "-json", "-idle-watts", "0"}, failWriter{}, &errOut); code != 1 || !strings.Contains(errOut.String(), "disk full") {
		t.Errorf("json write: exit %d, %s", code, errOut.String())
	}
}

// failAfter succeeds ok times, then fails every Read.
type failAfter struct {
	fakeSampler
	ok int
}

func (f *failAfter) Read() (sampler.Batch, error) {
	if f.ok == 0 {
		return sampler.Batch{}, errors.New("map gone")
	}
	f.ok--
	return f.batch, nil
}
