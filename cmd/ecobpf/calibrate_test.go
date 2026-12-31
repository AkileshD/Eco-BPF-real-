package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/calibrate"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/export"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// A server that is never quiet for 30 seconds still has a quietest minute in two days.
func TestCalibrateRecorded(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	h, err := export.OpenHistory(dir, 100<<20)
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range []struct {
		ago, long time.Duration
		watts     float64
	}{
		{30 * time.Hour, time.Minute, 8},
		{20 * time.Hour, time.Minute, 12},
		{10 * time.Hour, time.Minute, 14.5},
		{2 * time.Hour, time.Minute, 40},
		{time.Hour, 10 * time.Second, 1}, // the start of a new agent says little
	} {
		end := now.Add(m.long - m.ago)
		in := energy.Input{Start: now.Add(-m.ago), End: end, PackageUJ: uint64(m.watts * m.long.Seconds() * 1e6), Samples: []attrib.Sample{{TGID: 1, User: []uint64{1}, Weight: 1}}}
		res := energy.Compute(in, symbol.NewStatic(nil), func(uint32) string { return "shop" }, energy.Options{})
		if err := h.Export(export.Meta{Seq: uint64(i + 1), End: end, Dt: m.long, Source: "script"}, res); err != nil {
			t.Fatal(err)
		}
	}
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	r := startServe(t, "-idle-watts", "0", "-history", dir)
	out := filepath.Join(t.TempDir(), "calibration.json")
	for _, tc := range []struct {
		window string
		watts  float64
		says   string
	}{
		{"24h", 12, "the quietest of 3 minutes began at " + now.Add(-20*time.Hour).Format(pastTime) + " and took 12.00 W, the busiest one 40.00 W"},
		{"48h", 8, "the quietest of 4 minutes"},
	} {
		_, errOut, code := runCLI("calibrate", "-recorded", tc.window, "-agent", r.base+"/", "-out", out)
		if code != 0 || !strings.Contains(errOut, tc.says) {
			t.Errorf("-recorded %s: exit %d, want %q in\n%s", tc.window, code, tc.says, errOut)
		}
		if c, err := calibrate.Load(out); err != nil || c.Watts != tc.watts || c.Source != "script" {
			t.Errorf("-recorded %s: %+v, %v; want %v W", tc.window, c, err, tc.watts)
		}
	}
	if _, errOut, code := runCLI("calibrate", "-recorded", "90m", "-agent", r.base, "-out", out); code != 1 || !strings.Contains(errOut, "saved no minute in the last 1h30m; try again after a day") {
		t.Errorf("nothing recorded: exit %d\n%s", code, errOut)
	}
	r.finish(t)

	r = startServe(t, "-idle-watts", "0")
	if _, errOut, code := runCLI("calibrate", "-recorded", "24h", "-agent", r.base, "-out", out); code != 1 || !strings.Contains(errOut, "start it with -history FOLDER") {
		t.Errorf("without a history: exit %d\n%s", code, errOut)
	}
	r.finish(t)
	if _, errOut, code := runCLI("calibrate", "-recorded", "-1h"); code != 2 || !strings.Contains(errOut, "-recorded must not be below 0") {
		t.Errorf("a negative time: exit %d\n%s", code, errOut)
	}
}
