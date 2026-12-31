package main

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/export"
	"github.com/AkileshD/Eco-BPF-real-/internal/fingerprint"
	"github.com/AkileshD/Eco-BPF-real-/internal/service"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// The plan's check in small: On Campus gets 30 times the visitors, which is not odd, and
// at the same time a program runs that nobody has seen before, which is.
func TestOdd(t *testing.T) {
	dir := t.TempDir()
	h, err := export.OpenHistory(dir, 100<<20)
	if err != nil {
		t.Fatal(err)
	}
	comms := map[uint32]string{1: "oncampus", 2: "updaterd", 3: "kworker/0:0"}
	files := map[uint32]string{1: "/srv/oncampus", 2: "/tmp/.x/updaterd"}
	services := map[uint64]string{1: "oncampus.service", 2: "cron.service", 3: "/"}
	sym := symbol.NewStatic([]symbol.StaticSym{
		{Addr: 0x1000, Size: 0x100, Name: "github.com/x/oncampus/search.rankNaive", Module: files[1]},
		{Addr: 0x2000, Size: 0x100, Name: "main.hot", Module: files[2]},
	})
	now := time.Now()
	for ago := 90; ago > 0; ago-- { // the minutes, the newest one ends now
		packageW := 10.0
		samples := []attrib.Sample{
			{TGID: 1, CgroupID: 1, User: []uint64{0x1010}, Weight: 990},
			{TGID: 3, CgroupID: 3, Kernel: []uint64{0xffffffff81000000}, Weight: 10},
		}
		if ago <= 30 {
			packageW = 45 // 9 W idle, 30 W for On Campus, 6 W for the new one
			samples = []attrib.Sample{
				{TGID: 1, CgroupID: 1, User: []uint64{0x1010}, Weight: 500},
				{TGID: 2, CgroupID: 2, User: []uint64{0x2010}, Weight: 100},
			}
		}
		start := now.Add(-time.Duration(ago) * time.Minute)
		end := start.Add(time.Minute)
		res := energy.Compute(energy.Input{Start: start, End: end, PackageUJ: uint64(packageW * 60e6), IdleWatts: 9, Samples: samples},
			sym, func(pid uint32) string { return comms[pid] }, energy.Options{})
		if err := h.Export(export.Meta{Seq: uint64(91 - ago), End: end, Dt: time.Minute, IdleWatts: 9, Source: "script",
			Services: func(id uint64) service.Service { return service.Service{Name: services[id]} },
			File:     func(pid uint32) string { return files[pid] }}, res); err != nil {
			t.Fatal(err)
		}
	}

	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	r := startServe(t, "-idle-watts", "0", "-history", dir, "-keep", "1200")      // sums up 2 minutes at most
	out, errOut, code := runCLI("odd", "-agent", r.base+"/", "-window", "30m30s") // the test may take 30 s
	if since := regexp.MustCompile(`the last 30m\d+s with`); since.MatchString(out) {
		out = since.ReplaceAllString(out, "the last 30m30s with")
	}
	want := "Compared the last 30m30s with the 1h recorded before: 2 programs, 10.0 W on average.\n" +
		"That is less than a day, so something that runs once a day can look new.\n" +
		"New programs that ran for at least 10m and used at least 0.5 W. Watts are ESTIMATED.\n\n" +
		"updaterd: 6.0 W for 30m, since " + now.Add(-30*time.Minute).Format("2006-01-02 15:04") + ", still running\n" +
		"  file       /tmp/.x/updaterd\n" +
		"  service    cron.service\n" +
		"  mostly in  main.hot\n\n" +
		"New software of your own"
	if code != 0 || !strings.HasPrefix(out, want) {
		t.Errorf("odd: exit %d\n%s%s\nwant %s", code, out, errOut, want)
	}

	out, _, code = runCLI("odd", "-agent", r.base, "-window", "30m30s", "-least", "70", "-json")
	var report fingerprint.Report
	if err := json.Unmarshal([]byte(out), &report); err != nil || code != 0 || report.Odd == nil || len(report.Odd) != 0 || report.LeastWatts != 7 {
		t.Errorf("with a higher limit: exit %d, %v\n%s", code, err, out)
	}
	// By default it checks the newer half: 45 minutes, and the new program ran in 30 of them.
	if out, _, code := runCLI("odd", "-agent", r.base); code != 0 || !strings.Contains(out, "Compared the last 45m") || !strings.Contains(out, "updaterd: 6.0 W for 30m") {
		t.Errorf("without a window: exit %d\n%s", code, out)
	}
	for want, args := range map[string][]string{
		"nothing was saved before the last 24h, so nobody": {"odd", "-agent", r.base, "-window", "24h"},
		"-for must be above 0":                             {"odd", "-for", "0s"},
		"-window and -least not below 0":                   {"odd", "-least", "NaN"},
	} {
		if _, errOut, code := runCLI(args...); code == 0 || !strings.Contains(errOut, want) {
			t.Errorf("%v: exit %d, want %q in\n%s", args, code, want, errOut)
		}
	}
	r.finish(t)

	r = startServe(t, "-idle-watts", "0")
	if _, errOut, code := runCLI("odd", "-agent", r.base); code != 1 || !strings.Contains(errOut, "start it with -history FOLDER") {
		t.Errorf("without a history: exit %d\n%s", code, errOut)
	}
	r.finish(t)
	r = startServe(t, "-idle-watts", "0", "-history", t.TempDir())
	if _, errOut, code := runCLI("odd", "-agent", r.base); code != 1 || !strings.Contains(errOut, "nothing is saved yet") {
		t.Errorf("in the first minute: exit %d\n%s", code, errOut)
	}
	r.finish(t)
}

func TestPrintOdd(t *testing.T) {
	at := time.Date(2027, 1, 20, 3, 10, 0, 0, time.Local)
	now := at.Add(7 * time.Hour)
	r := fingerprint.Report{Since: now.Add(-24 * time.Hour), Learned: 2 * 86400, Checked: 80000, UsualWatts: 12.3, LeastWatts: 0.6, Normal: 31}
	print := func() string {
		var out strings.Builder
		printOdd(&out, r, fingerprint.DefaultRules, now)
		return out.String()
	}
	if got, want := print(), "Compared the last 24h with the 48h recorded before: 31 programs, 12.3 W on average.\n"+
		"Nothing odd: no new program ran for 10m and used at least 0.6 W.\n"; got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	r.Checked = 300
	if got := print(); !strings.Contains(got, "\nToo early to say: 5m was recorded since then, and only what ran for 10m is listed (-for).\n") {
		t.Errorf("got %q", got)
	}
	// A program's name must not be able to hide its own line.
	r.Odd = []fingerprint.Odd{{Program: api.Program{Comm: "x\x1b[2K\r", File: "/tmp/a b", Seconds: 5400, First: at, Last: at.Add(2 * time.Hour)}, Watts: 5}}
	if got, want := print(), "\n\"x\\x1b[2K\\r\": 5.0 W for 1h30m, since 2027-01-20 03:10, until 2027-01-20 05:10\n  file       /tmp/a b\n\nNew software"; !strings.Contains(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}
