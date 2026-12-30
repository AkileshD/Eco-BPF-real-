package main

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

// The made-up college server packs its notice board again after every answer.
func TestXrayCommand(t *testing.T) {
	energyEnv(t, nil, nil)
	r := startServe(t, "-mock-watts", "15.6", "-idle-watts", "3.6", "-mock-workload", "campus", "-xray")
	r.waitSeq(t, 3)
	ask := func(args ...string) string {
		t.Helper()
		out, errOut, code := runCLI(append([]string{"xray", "-agent", r.base + "/"}, args...)...)
		if code != 0 {
			t.Fatalf("%v: exit %d\n%s", args, code, errOut)
		}
		return out
	}
	out := ask("-comm", "oncampus", "GET campus.example/")
	for _, want := range []string{
		"GET campus.example/ on oncampus (pid 1204, oncampus.service)\nThe average of ", " requests in ", "ESTIMATED from ", " samples:\n",
		"  BEFORE THE ANSWER  ", " mJ\n", "    0 to 0.1 ms  ", "  1.6 to 3.2 ms  ", "  █████", "  notices.latestPrecompress\n", "  web.(*Server).render\n",
		"  AFTER THE ANSWER  ", "  25.6 to 51.2 ms  ", "  ░░░░░", "  notices.compressAll, started by notices.latestPrecompress\n",
		"\n  BEFORE OR AFTER, WHILE OTHER REQUESTS RAN  ", "  Between ", "% of all this is its own work after the answer: mostly notices.compressAll.\n",
		"░ on other goroutines", "not real joules",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if out := ask("campus.example/search"); !strings.Contains(out, " on oncampus ") || !strings.Contains(out, " on caddy ") || !strings.Contains(out, "Go's garbage collector\n") ||
		strings.Count(out, "Hardly anything of its own runs after the answer.\n") != 2 || strings.Contains(out, "compressAll") {
		t.Errorf("both servers have this page, and its searches pack nothing:\n%s", out)
	}
	if out := ask("-n", "1", "docs.campus.example"); !strings.Contains(out, "and 1 more pages (-n 2)\n") {
		t.Errorf("a site without a path:\n%s", out)
	}
	if out := ask("POST /search"); !strings.Contains(out, "No request for POST /search in the last ") {
		t.Errorf("a page that nobody asked for:\n%s", out)
	}

	// The parts add up, and what ran on the goroutine that answers is what /requests has.
	var x api.XrayResponse
	if err := json.Unmarshal([]byte(ask("-json", "-window", "1h", "-n", "100", "/")), &x); err != nil || len(x.Pages) != 2 {
		t.Fatalf("-json: %v, %+v", err, x)
	}
	var pages api.RequestsResponse
	if out, errOut, code := runCLI("requests", "-agent", r.base, "-json", "-window", "1h", "-n", "100"); code != 0 {
		t.Fatal(errOut)
	} else if err := json.Unmarshal([]byte(out), &pages); err != nil {
		t.Fatal(err)
	}
	for _, p := range x.Pages {
		own, each := 0.0, 0.0
		for _, s := range append(p.Before.Steps, p.After.Steps...) {
			own += s.RequestJ / float64(p.Requests)
		}
		for _, s := range pages.Servers {
			for _, q := range s.Pages {
				if s.PID == p.PID && q.Host == p.Host && q.Path == p.Path {
					each = q.EnergyJ / float64(q.Requests)
				}
			}
		}
		if each == 0 || math.Abs(own-each) > 0.2*each { // an interval or two may lie between the two answers
			t.Errorf("%s%s of %s: %v J a request, /requests has %v J", p.Host, p.Path, p.Comm, own, each)
		}
	}
	if code := r.finish(t); code != 0 {
		t.Errorf("exit %d:\n%s", code, r.stderr)
	}
}

func TestXrayCommandWithout(t *testing.T) {
	energyEnv(t, nil, nil)
	r := startServe(t, "-mock-watts", "15.6", "-idle-watts", "3.6", "-mock-workload", "campus", "-requests")
	r.waitSeq(t, 1)
	if _, errOut, code := runCLI("xray", "-agent", r.base, "/search"); code != 1 || !strings.Contains(errOut, "start it with -xray") {
		t.Errorf("an agent without -xray: exit %d\n%s", code, errOut)
	}
	for _, args := range [][]string{{"xray"}, {"xray", "-n", "0", "/"}, {"xray", "/a", "/b"}} {
		if _, _, code := runCLI(args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	r.finish(t)

	var out bytes.Buffer
	printXray(&out, api.XrayResponse{}, "/", "mock")
	if !strings.Contains(out.String(), "nothing yet") {
		t.Errorf("before the first interval:\n%s", &out)
	}
	out.Reset()
	now := time.Now()
	w := api.Window{From: now.Add(-10 * time.Second), To: now}
	printXray(&out, api.XrayResponse{Window: w, Count: 1, Pages: []api.Xray{{Comm: "caddy", Method: "GET", Host: "a", Path: "/", Requests: 4}}}, "/", "script")
	if !strings.Contains(out.String(), "4 requests in 10 s, but no sample that says when.") || strings.Contains(out.String(), "mock") {
		t.Errorf("a page without samples:\n%s", &out)
	}
}

// What is small is one line, and nothing gets lost.
func TestXraySmallWork(t *testing.T) {
	phase := func(work ...api.XrayWork) api.XrayPhase {
		p := api.XrayPhase{Work: work, Samples: 1, Steps: []api.XrayStep{{ToMS: 0.1}}}
		for _, x := range work {
			p.EnergyJ += x.EnergyJ
		}
		p.Steps[0].BesideJ = p.EnergyJ
		return p
	}
	now := time.Now()
	var out bytes.Buffer
	printXray(&out, api.XrayResponse{Window: api.Window{From: now.Add(-time.Second), To: now}, Count: 1, Pages: []api.Xray{{Requests: 10,
		Before: phase(api.XrayWork{Kind: "request", Name: "github.com/x/shop.buy", EnergyJ: 0.9}, api.XrayWork{Kind: "other", Name: "HTTP handling", EnergyJ: 0.006}, api.XrayWork{Kind: "function", Name: "a.b", EnergyJ: 0.004}),
		After:  phase(api.XrayWork{Kind: "function", Name: "github.com/x/shop.sendMail", EnergyJ: 0.08}, api.XrayWork{Kind: "function", Name: "a.b", EnergyJ: 0.01})}}}, "/", "script")
	for _, want := range []string{"  1.00         2 more, under 1% each\n", "  shop.sendMail\n", "  9% of all this is its own work after the answer: mostly shop.sendMail.\n", "█ 90.00 ± 0.00  shop.buy\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, &out)
		}
	}
	if strings.Contains(out.String(), "HTTP handling") {
		t.Errorf("a small part has a line of its own:\n%s", &out)
	}
	if strings.Contains(out.String(), "BEFORE OR AFTER") {
		t.Errorf("an empty part:\n%s", &out)
	}

	out.Reset() // the idle baseline is above the power that was read: samples, but no joules
	printXray(&out, api.XrayResponse{Window: api.Window{From: now.Add(-time.Second), To: now}, Count: 1, Pages: []api.Xray{{Requests: 10,
		Before: phase(api.XrayWork{Kind: "request"}), After: phase(api.XrayWork{Kind: "function", Name: "a.b"})}}}, "/", "script")
	if !strings.Contains(out.String(), "2 samples, but no energy above idle in 1 s") || strings.Contains(out.String(), "NaN") {
		t.Errorf("without energy:\n%s", &out)
	}
}

// What ran while other requests did can be late work or not.
func TestLateWork(t *testing.T) {
	work := func(j float64, name string) api.XrayPhase {
		return api.XrayPhase{EnergyJ: j, Work: []api.XrayWork{{Kind: "function", Name: name, EnergyJ: j}}}
	}
	before := api.XrayPhase{EnergyJ: 50, Work: []api.XrayWork{{Kind: "function", Name: "a.early", EnergyJ: 50}}}
	for want, x := range map[string]api.Xray{
		"Hardly anything of its own runs after the answer.":                                 {Before: before, After: work(0.2, "a.b"), Meanwhile: work(0.2, "a.b")},
		"50% of all this is its own work after the answer: mostly x.late.":                  {Before: before, After: work(50, "a/x.late")},
		"50% of all this is its own work after the answer: mostly a.late.":                  {Before: before, After: work(50, "a.late"), Meanwhile: work(0.1, "a.b")},
		"Between 20% and 50% of all this is its own work after the answer: mostly a.other.": {Before: before, After: work(20, "a.late"), Meanwhile: work(30, "a.other")},
		"Between 0% and 50% of all this is its own work after the answer: mostly a.b.":      {Before: before, Meanwhile: work(50, "a.b")},
	} {
		if got := lateWork(x); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestSplitPage(t *testing.T) {
	for page, want := range map[string][3]string{
		"/search":                     {"", "", "/search"},
		"shop.example/a/{id}":         {"", "shop.example", "/a/{id}"},
		"GET shop.example/":           {"GET", "shop.example", "/"},
		"POST /login":                 {"POST", "", "/login"},
		"shop.example":                {"", "shop.example", ""},
		"GET 127.0.0.1:8080/search/x": {"GET", "127.0.0.1:8080", "/search/x"},
	} {
		if m, h, p := splitPage(page); [3]string{m, h, p} != want {
			t.Errorf("%q: %q %q %q, want %q", page, m, h, p, want)
		}
	}
}

func TestStepLabelAndBar(t *testing.T) {
	for want, ms := range map[string][2]float64{
		"0 to 0.1 ms": {0, 0.1}, "0.8 to 1.6 ms": {0.8, 1.6}, "819.2 ms to 1.6 s": {819.2, 1638.4}, "6.6 to 13.1 s": {6553.6, 13107.2},
	} {
		if got := stepLabel(ms[0], ms[1]); got != want {
			t.Errorf("%v: %q, want %q", ms, got, want)
		}
	}
	for want, part := range map[string][2]float64{"": {0, 0}, "█": {0.001, 0}, "░": {0, 0.001}, "████░░": {0.1, 0.05}, strings.Repeat("░", 40): {0, 1}} {
		if got := stepBar(part[0], part[1]); got != want {
			t.Errorf("%v: %q, want %q", part, got, want)
		}
	}
}
