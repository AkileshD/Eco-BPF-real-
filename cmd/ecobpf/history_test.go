package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/compare"
	"github.com/AkileshD/Eco-BPF-real-/internal/spike"
)

// The plan's check in small: after a restart, the function behind an earlier spike can
// still be named, and its time can still be recorded.
func TestHistoryAfterRestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "history")
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	r := startServe(t, "-idle-watts", "0", "-history", dir)
	r.waitSeq(t, 12)
	from := time.Now().Add(-time.Second)
	if out, _, code := runCLI("history", "-agent", r.base); code != 0 || !strings.Contains(out, "Nothing was saved in the last 24h") {
		t.Errorf("history in the first minute: exit %d\n%s", code, out)
	}
	if code := r.finish(t); code != 0 || !strings.Contains(r.stdout.String(), "# history in "+dir+", at most 500 MB") {
		t.Fatalf("serve: exit %d\n%s%s", code, r.stdout, r.stderr)
	}

	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	r = startServe(t, "-idle-watts", "0", "-history", dir, "-history-mb", "3")
	r.waitSeq(t, 1)
	out, errOut, code := runCLI("history", "-agent", r.base+"/", "-window", "1h")
	// Not exactly 20 W: a busy machine stretches the short intervals of this test.
	if code != 0 || !regexp.MustCompile(`The last 1h0m0s: 0 minutes recorded, usually [12]\d\.\d W\.\nNo minute stands out`).MatchString(out) {
		t.Errorf("history: exit %d\n%s%s", code, out, errOut)
	}
	if out, _, code := runCLI("history", "-agent", r.base, "-json"); code != 0 || !regexp.MustCompile(`^{"seconds":[1-9]`).MatchString(out) || !strings.Contains(out, `"minutes":[]`) {
		t.Errorf("history -json: exit %d\n%s", code, out)
	}
	file := filepath.Join(t.TempDir(), "spike.json")
	out, errOut, code = runCLI("record", "-agent", r.base, "-from", from.Format(time.RFC3339Nano), "-for", "1s", file)
	if code != 0 || !strings.Contains(out, "Saved 1 s to "+file) || strings.Contains(out, "Keep the load running") {
		t.Fatalf("record -from: exit %d\n%s%s", code, out, errOut)
	}
	if run, err := compare.Load(file); err != nil || run.Flame.Window.To.After(from.Add(1200*time.Millisecond)) || run.Flame.Count == 0 {
		t.Errorf("the recorded past: %v, %+v", err, run.Flame.Window)
	}
	for want, args := range map[string][]string{
		"has nothing of the 20s from":   {"record", "-agent", r.base, "-from", "2020-01-01 10:00", file},
		"at most 30s at a time":         {"record", "-agent", r.base, "-from", "2020-01-01 10:00", "-for", "31s", file},
		`want a time such as 07:34 or`:  {"record", "-from", "yesterday", file},
		"-n and -window must be above ": {"history", "-n", "0"},
	} {
		if _, errOut, code := runCLI(args...); code == 0 || !strings.Contains(errOut, want) {
			t.Errorf("%v: exit %d, want %q in\n%s", args, code, want, errOut)
		}
	}
	if code := r.finish(t); code != 0 {
		t.Errorf("serve exit %d\n%s", code, r.stderr)
	}
}

func TestPrintHistory(t *testing.T) {
	at := time.Date(2027, 2, 13, 7, 34, 0, 0, time.Local)
	r := spike.Report{Seconds: 7200, Usual: spike.Minute{From: at.Add(-time.Hour), To: at.Add(-59 * time.Minute), Watts: 5}, Minutes: []spike.Minute{
		{From: at, To: at.Add(45*time.Second + 3*time.Millisecond), Watts: 12, PeakWatts: 14.5, Cause: &spike.Cause{Comm: "oncampus", ProgramWatts: 9, ProgramUsualWatts: 0.5, Function: "search.rankNaive", Watts: 7.5}},
		{From: at.Add(time.Hour), To: at.Add(61 * time.Minute), Watts: 9, PeakWatts: 9, Cause: &spike.Cause{Comm: "oncampus", Function: "search.Tokenize", Caller: "search.rankNaive", Watts: 5, UsualWatts: 1}},
		{From: at.Add(2 * time.Hour), To: at.Add(121 * time.Minute), Watts: 8, PeakWatts: 8, Cause: &spike.Cause{Comm: "compile", ProgramWatts: 3}},
		{From: at.Add(3 * time.Hour), To: at.Add(181 * time.Minute), Watts: 7, PeakWatts: 7},
	}}
	var out strings.Builder
	printHistory(&out, r, 24*time.Hour)
	for _, want := range []string{
		"The last 24h0m0s: 120 minutes recorded, usually 5.0 W.\nThe highest minutes, at least 10% above that.",
		"2027-02-13 07:34:00  12.0 W  14.5 W   oncampus: 9.0 W, usually 0.5 W  search.rankNaive: 7.5 W, usually 0.0 W\n",
		"2027-02-13 08:34:00  9.0 W   9.0 W    oncampus                        search.Tokenize, called by search.rankNaive: 5.0 W, usually 1.0 W\n",
		"2027-02-13 09:34:00  8.0 W   8.0 W    compile: 3.0 W, usually 0.0 W   -\n",
		"2027-02-13 10:34:00  7.0 W   7.0 W    -                               -\n",
		"  ecobpf record -from \"2027-02-13 06:34:00\" -for 1m0s usual.json\n  ecobpf record -from \"2027-02-13 07:34:00\" -for 45s spike.json\n  ecobpf compare",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("want %q in\n%s", want, out.String())
		}
	}
}

func TestHistoryOff(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	r := startServe(t, "-idle-watts", "0")
	if _, errOut, code := runCLI("history", "-agent", r.base); code != 1 || !strings.Contains(errOut, "start it with -history FOLDER") {
		t.Errorf("history without one: exit %d\n%s", code, errOut)
	}
	r.finish(t)
	file := filepath.Join(t.TempDir(), "file")
	os.WriteFile(file, nil, 0o600)
	if _, errOut, code := runCLI("serve", "-history", file); code != 1 || !strings.Contains(errOut, "history: ") {
		t.Errorf("a file as the folder: exit %d\n%s", code, errOut)
	}
	if _, errOut, code := runCLI("serve", "-history-mb", "0"); code != 2 || !strings.Contains(errOut, "-history-mb must be >= 1") {
		t.Errorf("no room at all: exit %d\n%s", code, errOut)
	}
}

func TestParsePast(t *testing.T) {
	zone := time.FixedZone("IST", 5*3600+1800)
	now := time.Date(2027, 2, 13, 9, 30, 0, 0, zone)
	for s, want := range map[string]time.Time{
		"07:34":                time.Date(2027, 2, 13, 7, 34, 0, 0, zone),
		"09:30:00":             now,
		"09:31":                time.Date(2027, 2, 12, 9, 31, 0, 0, zone), // yesterday: it is not that late yet
		"2027-02-10 23:59":     time.Date(2027, 2, 10, 23, 59, 0, 0, zone),
		"2027-02-10 23:59:07":  time.Date(2027, 2, 10, 23, 59, 7, 0, zone),
		"2027-02-13T04:00:00Z": now,
	} {
		if got, err := parsePast(s, now); err != nil || !got.Equal(want) {
			t.Errorf("parsePast(%q) = %v, %v; want %v", s, got, err, want)
		}
	}
	if _, err := parsePast("1h", now); err == nil {
		t.Error("parsePast accepted 1h")
	}
}
