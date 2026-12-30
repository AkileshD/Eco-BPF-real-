package main

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/export"
	"github.com/AkileshD/Eco-BPF-real-/internal/fingerprint"
	"github.com/AkileshD/Eco-BPF-real-/internal/spike"
)

// The made-up college server shows what the dashboard's pages are about: a version that uses
// far more, a night with a program that nobody knows, a report that takes a lot of power.
func TestCampusDay(t *testing.T) {
	began := time.Date(2027, 2, 13, 15, 0, 0, 0, time.Local)
	d, err := newCampusDay(began, campusWatts, false, false)
	if err != nil {
		t.Fatal(err)
	}
	optimized, naive := d.at(began.Add(2*time.Minute)), d.at(began.Add(7*time.Minute))
	if optimized.watts < 9 || optimized.watts > 11.5 || naive.watts < 14 || naive.watts > 17.5 {
		t.Errorf("%.1f W with Optimized, %.1f W with Naive", optimized.watts, naive.watts)
	}
	var sum float64
	for _, r := range naive.records {
		sum += float64(r.Sample.Weight) / 1e9
	}
	if math.Abs(sum+campusIdle-naive.watts) > 0.01 {
		t.Errorf("the stacks have %.2f W and idle %.2f W of %.2f W", sum, campusIdle, naive.watts)
	}
	// An interval has the samples of the time that its power was set for.
	d.now = naive
	if b, err := d.Read(); err != nil || &b.Records[0] != &naive.records[0] {
		t.Errorf("Read gives other samples than its power was set for (%v)", err)
	}
	for _, s := range d.stacks {
		for _, a := range s.user {
			if name, module, ok := d.sym.Resolve(1, a); !ok || module != campusPrograms[s.program].file {
				t.Errorf("%s is in %q, want %q", name, module, campusPrograms[s.program].file)
			}
		}
	}

	if testing.Short() {
		return
	}
	h, err := export.OpenHistory(t.TempDir(), 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	// The two nights and the report in the morning are enough here.
	night := func(day, hour int) time.Time { return time.Date(2027, 2, day, hour, 0, 0, 0, time.Local) }
	if err := errors.Join(d.remember(h, night(12, 1), night(12, 3)), d.remember(h, night(13, 1), night(13, 8))); err != nil {
		t.Fatal(err)
	}
	day := night(13, 0)
	before, now := h.Programs(began.Add(-campusPast), day, 0), h.Programs(day, began, 90)
	odd := fingerprint.Find(before, now, fingerprint.DefaultRules)
	if len(odd.Odd) != 1 || odd.Odd[0].Comm != "kworkerd" || odd.Odd[0].Seconds != 46*60 {
		t.Errorf("new programs: %+v", odd.Odd)
	}
	minutes, _ := h.Minutes(day, began)
	spikes := spike.Find(minutes, 1000)
	causes := map[string]int{}
	for _, m := range spikes.Minutes {
		if m.Cause != nil {
			causes[m.Cause.Comm]++
		}
	}
	if causes["restic"] != 11 || causes["kworkerd"] != 46 || causes["oncampus"] == 0 {
		t.Errorf("spikes by program: %v", causes)
	}
	var kernel bool
	for _, p := range now.Programs {
		kernel = kernel || p.Comm == "[kernel]"
	}
	if n := len(now.Curve.Times); !kernel || n < 40 || n > 91 || now.Unreadable != 0 {
		t.Errorf("the last day: %d programs, %d parts", len(now.Programs), len(now.Curve.Times))
	}
}

// Every page of the dashboard can be drawn from what a running agent answers. The made-up
// college server has something to show on all of them; web/pages_test.js looks at the result.
func TestDashboardPages(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("ECOBPF_REQUIRE_NODE") == "1" {
			t.Fatal("node not found and ECOBPF_REQUIRE_NODE=1")
		}
		t.Skip("node not installed")
	}
	// A past with last night's new program in it and a night before. serve makes up a longer
	// one only if there is none.
	began, dir := time.Now(), t.TempDir()
	d, err := newCampusDay(began, campusWatts, false, false)
	if err != nil {
		t.Fatal(err)
	}
	h, err := export.OpenHistory(dir, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	night := time.Date(began.Year(), began.Month(), began.Day(), 1, 30, 0, 0, time.Local)
	if began.Hour() < 6 {
		night = night.AddDate(0, 0, -1)
	}
	if err := errors.Join(d.remember(h, night.AddDate(0, 0, -1), night.AddDate(0, 0, -1).Add(time.Hour)), d.remember(h, night, night.Add(3*time.Hour)), h.Close()); err != nil {
		t.Fatal(err)
	}

	energyEnv(t, nil, nil)
	r := startServe(t, "-mock-watts", "15.6", "-idle-watts", "3.6", "-mock-workload", "campus", "-requests", "-history", dir)
	r.waitSeq(t, 8)
	// go test repeats a passed test only when a file that the test itself opened has changed. It
	// can't see what node reads.
	if _, err := os.ReadFile("../../web/pages_test.js"); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, "../../web/pages_test.js", r.base).CombinedOutput()
	if err != nil {
		t.Errorf("pages_test.js: %v\n%s", err, out)
	}
	t.Logf("%s", out)
	if code := r.finish(t); code != 0 {
		t.Errorf("exit %d:\n%s", code, r.stderr)
	}
}

func TestServeCampus(t *testing.T) {
	energyEnv(t, nil, nil)
	r := startServe(t, "-mock-watts", "31.2", "-idle-watts", "7.2", "-mock-workload", "campus")
	r.waitSeq(t, 3)
	fr, err := r.client.Functions(context.Background(), api.Query{Window: time.Hour, Service: "oncampus.service"})
	if watts := fr.Window.PackageJ / fr.Window.To.Sub(fr.Window.From).Seconds(); err != nil || len(fr.Functions) < 20 || watts < 17 || watts > 36 {
		t.Errorf("%d functions, %.1f W, %v", len(fr.Functions), watts, err)
	}
	if code := r.finish(t); code != 0 {
		t.Errorf("exit %d:\n%s", code, r.stderr)
	}
}
