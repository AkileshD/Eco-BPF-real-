package main

import (
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/compare"
)

// A recorded server: 60 J in requests, 30 J on a helper after the answer, 10 J of Go's own.
func recordedServer(t *testing.T) string {
	t.Helper()
	const app = "github.com/AkileshD/Eco-BPF-real-/demo/app/"
	run := compare.Run{Version: compare.RunVersion, Agent: api.HealthResponse{Source: "mock"}}
	run.Flame.Window.To = time.Date(2026, 12, 23, 10, 0, 10, 0, time.UTC)
	run.Flame.Window.From = run.Flame.Window.To.Add(-10 * time.Second)
	run.Flame.Window.PackageJ = 125
	run.Flame.Stacks = []api.Stack{
		{Comm: "oncampus", EnergyJ: 60, Frames: []string{"runtime.goexit", "net/http.(*conn).serve", "net/http.HandlerFunc.ServeHTTP", app + "web.(*Server).noticeBoard"}},
		{Comm: "oncampus", EnergyJ: 30, Frames: []string{"runtime.goexit", app + "spare.start.func1", app + "notices.latestPrecompress.func1", app + "notices.compressAll"}},
		{Comm: "oncampus", EnergyJ: 9.95, Frames: []string{"runtime.goexit", "runtime.gcBgMarkWorker"}},
		{Comm: "oncampus", EnergyJ: 0.05, Frames: []string{"runtime.goexit", app + "web.(*Server).search"}}, // its handler is missing
		{Comm: "loadgen", EnergyJ: 5, Frames: []string{"runtime.goexit", "main.worker"}},
	}
	path := filepath.Join(t.TempDir(), "run.json")
	if err := run.Save(path); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestGhosts(t *testing.T) {
	file := recordedServer(t)
	out, errOut, code := runCLI("ghosts", "-file", file)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, errOut)
	}
	for _, want := range []string{
		"oncampus: 100.0 J in 10 s, ESTIMATED. 60% in requests, 40% outside:", " 9.9%   9.95 J  Go's garbage collector",
		"30.0%  30.00 J  notices.compressAll, started by notices.latestPrecompress (estimate; candidate, not proven)",
		"ecobpf compare", "not real joules",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	// Not a server, a few stray samples, and Go's own work: none of them is a candidate.
	for _, no := range []string{"loadgen", "search", "gcBgMarkWorker"} {
		if strings.Contains(out, no) {
			t.Errorf("%q in:\n%s", no, out)
		}
	}

	out, _, _ = runCLI("ghosts", "-file", file, "-json")
	var a ghostsAnswer
	if err := json.Unmarshal([]byte(out), &a); err != nil || len(a.Programs) != 1 || a.Source != "mock" || len(a.Programs[0].Candidates) != 2 {
		t.Errorf("json: %v\n%s", err, out)
	}
	if out, _, _ = runCLI("ghosts", "-file", file, "-comm", "loadgen"); !strings.Contains(out, "answered no requests") {
		t.Errorf("not a server:\n%s", out)
	}
	if _, errOut, code = runCLI("ghosts", "-file", file, "-comm", "nope"); code != 1 || !strings.Contains(errOut, `no program is called "nope"`) {
		t.Errorf("exit %d: %s", code, errOut)
	}
	for _, bad := range [][]string{{"-n", "0"}, {"-window", "0s"}} {
		if _, _, code := runCLI(append([]string{"ghosts"}, bad...)...); code != 2 {
			t.Errorf("%v: exit %d", bad, code)
		}
	}
}

// From a running agent; what is outside requests is /endpoints' other_j.
func TestGhostsFromAgent(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	r := startServe(t, "-idle-watts", "0")
	r.waitSeq(t, 3)
	out, errOut, code := runCLI("ghosts", "-agent", r.base, "-comm", "busyloop", "-json")
	var a ghostsAnswer
	if err := json.Unmarshal([]byte(out), &a); code != 0 || err != nil || len(a.Programs) != 1 {
		t.Fatalf("exit %d, %v\n%s%s", code, err, out, errOut)
	}
	p := a.Programs[0]
	var outside float64
	for _, o := range p.Outside {
		outside += o.EnergyJ
	}
	if p.EnergyJ <= 0 || p.RequestsJ != 0 || math.Abs(outside-p.EnergyJ) > 1e-9 {
		t.Errorf("%+v", p)
	}
	if out, _, _ := runCLI("ghosts", "-agent", r.base); !strings.Contains(out, "No program here answered requests") {
		t.Errorf("no server:\n%s", out)
	}
	if code := r.finish(t); code != 0 {
		t.Errorf("serve exit %d", code)
	}
}
