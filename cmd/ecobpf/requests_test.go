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

// The made-up college server has two sites behind Caddy.
func TestRequestsCommand(t *testing.T) {
	energyEnv(t, nil, nil)
	r := startServe(t, "-mock-watts", "15.6", "-idle-watts", "3.6", "-mock-workload", "campus", "-requests")
	r.waitSeq(t, 3)
	ask := func(args ...string) string {
		t.Helper()
		out, errOut, code := runCLI(append([]string{"requests", "-agent", r.base + "/"}, args...)...)
		if code != 0 {
			t.Fatalf("%v: exit %d\n%s", args, code, errOut)
		}
		return out
	}
	out := ask()
	for _, want := range []string{
		"oncampus (pid 1204, oncampus.service) used ", "caddy (pid 871, caddy.service) used ", "ESTIMATED per page:",
		"  GET campus.example/search\n", "  POST campus.example/login\n", "  GET docs.campus.example/timetable/{id}\n",
		"  for no page in particular, such as garbage collection\n", "not real joules",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "postgres") || strings.Contains(out, "node_exporter") {
		t.Errorf("not every program is a Go web server with requests:\n%s", out)
	}
	if out := ask("-comm", "caddy", "-n", "2"); strings.Contains(out, "oncampus") || !strings.Contains(out, "  5 more pages (-n 7)\n") {
		t.Errorf("-comm caddy -n 2:\n%s", out)
	}
	if out := ask("-comm", "caddy", "-sites"); !strings.Contains(out, "ESTIMATED per site:") || !strings.Contains(out, "  docs.campus.example\n") || strings.Contains(out, "/search") {
		t.Errorf("-sites:\n%s", out)
	}

	var resp api.RequestsResponse
	if err := json.Unmarshal([]byte(ask("-json", "-window", "1h")), &resp); err != nil || len(resp.Servers) != 2 {
		t.Fatalf("-json: %v, %+v", err, resp)
	}
	for _, s := range resp.Servers {
		sum := s.MoreJ + s.RestJ
		for _, p := range s.Pages {
			sum += p.EnergyJ
			if p.EnergyJ <= 0 || p.Requests == 0 || p.MarginJ <= 0 {
				t.Errorf("%s: %+v", s.Comm, p)
			}
		}
		if math.Abs(sum-s.EnergyJ) > 1e-9*s.EnergyJ {
			t.Errorf("%s: the parts are %v J, the server %v J", s.Comm, sum, s.EnergyJ)
		}
	}
	if code := r.finish(t); code != 0 {
		t.Errorf("exit %d:\n%s", code, r.stderr)
	}
}

func TestRequestsCommandWithout(t *testing.T) {
	energyEnv(t, nil, nil)
	r := startServe(t, "-mock-watts", "15", "-idle-watts", "5")
	r.waitSeq(t, 1)
	if _, errOut, code := runCLI("requests", "-agent", r.base); code != 1 || !strings.Contains(errOut, "start it with -requests") {
		t.Errorf("an agent without -requests: exit %d\n%s", code, errOut)
	}
	if _, _, code := runCLI("requests", "-n", "0"); code != 2 {
		t.Errorf("-n 0: exit %d", code)
	}
	r.finish(t)

	var out bytes.Buffer
	printRequests(&out, api.RequestsResponse{}, "mock", false)
	if !strings.Contains(out.String(), "nothing yet") {
		t.Errorf("before the first interval:\n%s", &out)
	}
	out.Reset()
	now := time.Now()
	w := api.Window{From: now.Add(-10 * time.Second), To: now}
	printRequests(&out, api.RequestsResponse{Window: w}, "script", false)
	if !strings.Contains(out.String(), "No request to a Go web server in the last 10 s.") {
		t.Errorf("no server:\n%s", &out)
	}
	out.Reset()
	printRequests(&out, api.RequestsResponse{Window: w, Servers: []api.ServerEnergy{{Comm: "caddy", EnergyJ: 2, MoreJ: 0.5, RestJ: 0.5, Count: 1,
		Pages: []api.PageEnergy{{Method: "GET", Host: "a", Path: "/events", EnergyJ: 1}}}}}, "script", false)
	if !strings.Contains(out.String(), "  -  GET a/events\n") || !strings.Contains(out.String(), "more pages than the agent can tell apart") {
		t.Errorf("a long request, and too many pages:\n%s", &out)
	}
}
