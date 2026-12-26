package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/compare"
)

// Record twice from a running agent, then compare: the whole path a user takes.
func TestRecordAndCompare(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	pollEvery = 10 * time.Millisecond
	r := startServe(t, "-idle-watts", "0")
	dir := t.TempDir()
	before, after, svg := filepath.Join(dir, "before.json"), filepath.Join(dir, "after.json"), filepath.Join(dir, "diff.svg")
	started := time.Now()
	var watts []float64 // of each recording: a slow computer has fewer of the scripted steps in a second
	for _, path := range []string{before, after} {
		out, errOut, code := runCLI("record", "-agent", r.base+"/", "-for", "1s", path)
		if code != 0 || !strings.Contains(out, "Saved 1 s to "+path) {
			t.Fatalf("record: exit %d\n%s%s", code, out, errOut)
		}
		run, err := compare.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		// Nothing from before the command started may be in the file.
		if w := run.Flame.Window; w.From.Before(started) || math.Abs(run.Seconds()-1) > 0.15 || run.Agent.Source != "script" {
			t.Errorf("started %v, saved %v to %v (%s)", started, w.From, w.To, run.Agent.Source)
		}
		watts = append(watts, run.Flame.Window.ShownJ/run.Seconds())
		started = time.Now()
	}

	out, errOut, code := runCLI("compare", "-comm", "busyloop", "-rps", "1, 2", "-svg", svg, before, after)
	if code != 0 {
		t.Fatalf("compare: exit %d\n%s", code, errOut)
	}
	for _, want := range []string{"busyloop: ", " J per request before", "That is ", "% less.", "main.hot", "total", "Flamegraphs: " + svg} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	var d compare.Diff
	out, errOut, _ = runCLI("compare", "-json", "-comm", "busyloop", "-rps", "1,2", before, after)
	if err := json.Unmarshal([]byte(out), &d); err != nil || !d.PerRequest || len(d.Rows) == 0 || d.Rows[0].Program != "busyloop" {
		t.Fatalf("-json: %v\n%s%s", err, out, errOut)
	}
	sum := 0.0
	for _, r := range d.Rows {
		sum += r.After
	}
	if d.After <= 0 || math.Abs(sum-d.After) > 1e-9*d.After {
		t.Errorf("-json: the rows add up to %v J per request, the total is %v", sum, d.After)
	}
	// The same power with twice the requests is half the energy per request.
	if want := d.Before / 2 * watts[1] / watts[0]; math.Abs(d.After-want) > 1e-6*want {
		t.Errorf("-json: %v J per request after, want %v", d.After, want)
	}
	if b, err := os.ReadFile(svg); err != nil || !strings.Contains(string(b), "Before: before.json") {
		t.Errorf("svg: %v", err)
	}
	if out, _, _ := runCLI("compare", before, after); !strings.Contains(out, "all programs: ") || !strings.Contains(out, "-rps BEFORE,AFTER") {
		t.Errorf("without -rps:\n%s", out)
	}
	if code := r.finish(t); code != 0 {
		t.Errorf("serve exit %d", code)
	}
}

func TestRecordAndCompareErrors(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	r := startServe(t, "-idle-watts", "0", "-keep", "5")
	dir := t.TempDir()
	notRun := filepath.Join(dir, "config.json")
	if err := os.WriteFile(notRun, []byte(`{"serve":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"record"}, 2, "want FILE, after any flags"},
		{[]string{"record", "-for", "1ms", "x.json"}, 2, "at least 1s"},
		{[]string{"record", "-agent", "http://" + freeAddr(t), filepath.Join(dir, "x.json")}, 1, "is it running?"},
		{[]string{"record", "-agent", r.base, "-for", "1s", filepath.Join(dir, "x.json")}, 1, "start it with -keep 11"},
		{[]string{"compare", notRun}, 2, "want BEFORE AFTER, after any flags"},
		{[]string{"compare", notRun, notRun, "-n", "3"}, 2, "want BEFORE AFTER, after any flags"},
		{[]string{"compare", "-n", "0", notRun, notRun}, 2, "-n must be >= 1"},
		{[]string{"compare", "-rps", "52", notRun, notRun}, 2, "want two numbers above 0"},
		{[]string{"compare", "-rps", "0,3", notRun, notRun}, 2, "want two numbers above 0"},
		{[]string{"compare", filepath.Join(dir, "none.json"), notRun}, 1, "no such file"},
		{[]string{"compare", notRun, notRun}, 1, "not a file from 'ecobpf record'"},
	} {
		if _, errOut, code := runCLI(tc.args...); code != tc.code || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: exit %d, want %d with %q\n%s", tc.args, code, tc.code, tc.want, errOut)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "x.json")); err == nil {
		t.Error("a failed record left a file")
	}
}
