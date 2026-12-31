package export

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

var testInfo = Info{
	Node: "node1", Event: "cycles", Source: "script", IdleWatts: 2, IdleSource: "-idle-watts",
	FreqHz: 99, CPUs: 2, Interval: time.Second,
}

// newTestServer serves a ring (capacity keep) holding the first n scripted intervals.
func newTestServer(t *testing.T, keep, n int) (*httptest.Server, *Ring[Interval]) {
	t.Helper()
	ring := NewRing[Interval](keep)
	for _, iv := range scriptedRun(n) {
		ring.Push(iv)
	}
	srv := httptest.NewServer(NewServer(ring, nil, testInfo, func() Status { return Status{Skipped: 3, LastError: "reset"} }))
	t.Cleanup(srv.Close)
	return srv, ring
}

// get fetches path and decodes the JSON body into out (if not nil) and into a
// generic value, which it returns.
func get(t *testing.T, srv *httptest.Server, path string, wantCode int, out any) any {
	t.Helper()
	resp, err := http.Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantCode {
		t.Fatalf("GET %s: %d, want %d: %s", path, resp.StatusCode, wantCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("GET %s: Content-Type %q", path, ct)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			t.Fatalf("GET %s: %v: %s", path, err, body)
		}
	}
	var generic any
	if err := json.Unmarshal(body, &generic); err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return generic
}

func TestIntervalsEndpoint(t *testing.T) {
	srv, _ := newTestServer(t, 5, 8) // the ring wrapped: holds 4..8
	var r api.IntervalsResponse
	get(t, srv, api.PathIntervals, 200, &r)
	if r.LatestSeq != 8 || len(r.Intervals) != 5 || r.Intervals[0].Seq != 4 || r.Intervals[4].Seq != 8 {
		t.Fatalf("intervals: latest %d, %d held, first %+v", r.LatestSeq, len(r.Intervals), r.Intervals[0])
	}
	iv := r.Intervals[4]
	if !near(iv.PackageJ, 18) || !near(iv.ActiveJ, 16) || !iv.InvariantOK || iv.Event != "cycles" || len(iv.Processes) != 2 || iv.Health.CPUSamples != 99 {
		t.Errorf("newest: %+v", iv)
	}
	get(t, srv, api.PathIntervals+"?since=6", 200, &r)
	if len(r.Intervals) != 2 || r.Intervals[0].Seq != 7 || r.LatestSeq != 8 {
		t.Errorf("since=6: %+v", r)
	}
	get(t, srv, api.PathIntervals+"?since=8", 200, &r)
	if len(r.Intervals) != 0 || r.LatestSeq != 8 {
		t.Errorf("since=8: %+v", r)
	}
	get(t, srv, api.PathIntervals+"?since=x", 400, nil)
	get(t, srv, api.PathIntervals+"?since=-1", 400, nil)
}

func TestFunctionsEndpoint(t *testing.T) {
	srv, ring := newTestServer(t, 300, 30)
	var r api.FunctionsResponse
	get(t, srv, api.PathFunctions, 200, &r) // default window 10 s, n 100
	if r.Window.Intervals != 10 || r.Window.FirstSeq != 21 || r.Window.Seconds != 10 || r.Count != 8 || len(r.Functions) != 8 {
		t.Fatalf("default: %+v", r.Window)
	}
	want := Functions(ring.Snapshot(), Last(10*time.Second), Pick{}, api.DefaultN)
	if !reflect.DeepEqual(r.Functions[0], want.Functions[0]) || !near(r.Window.ActiveJ, want.Window.ActiveJ) || !r.Window.InvariantOK {
		t.Errorf("served %+v, direct %+v", r.Functions[0], want.Functions[0])
	}
	get(t, srv, api.PathFunctions+"?window=3s&pid=43&n=2", 200, &r)
	if r.Window.Intervals != 3 || r.Window.Filter.PID != 43 || r.Count != 4 || len(r.Functions) != 2 || r.Functions[0].PID != 43 {
		t.Errorf("filtered: %+v %+v", r.Window, r.Functions)
	}
	get(t, srv, api.PathFunctions+"?window=all&comm=busyloop&n=0", 200, &r)
	if r.Window.Intervals != 30 || r.Count != 4 || len(r.Functions) != 4 || r.Functions[0].Function != "main.hot" {
		t.Errorf("all/busyloop: %+v", r)
	}
	get(t, srv, api.PathFunctions+"?window=all&by=program&n=1&points=5", 200, &r)
	if f := r.Functions[0]; r.Count != 8 || f.Processes != 1 || f.PID == 0 || len(f.SelfCurve) == 0 {
		t.Errorf("by program: %+v", r)
	}
	for _, q := range []string{"window=0s", "window=-1s", "window=x", "pid=-2", "pid=99999999999", "n=-1", "n=x", "by=site"} {
		var e api.Error
		get(t, srv, api.PathFunctions+"?"+q, 400, &e)
		if e.Error == "" {
			t.Errorf("%s: empty error", q)
		}
	}
}

func TestProcessesEndpoint(t *testing.T) {
	srv, _ := newTestServer(t, 300, 4)
	var r api.ProcessesResponse
	get(t, srv, api.PathProcesses+"?window=all", 200, &r)
	if r.Count != 2 || r.Processes[0].Comm != "busyloop" || r.Window.Intervals != 4 {
		t.Errorf("processes: %+v", r)
	}
	get(t, srv, api.PathProcesses+"?comm=webapp", 200, &r)
	if r.Count != 1 || r.Processes[0].PID != 43 || !near(r.Processes[0].Pct, 100) {
		t.Errorf("webapp: %+v", r)
	}
	get(t, srv, api.PathProcesses+"?n=x", 400, nil)
}

func TestServicesEndpoint(t *testing.T) {
	srv, _ := newTestServer(t, 300, 4)
	var r api.ServicesResponse
	get(t, srv, api.PathServices+"?window=all", 200, &r)
	if r.Count != 2 || r.Services[0].Name != "busyloop.service" || r.Services[1].Name != "web" || r.Window.Node != "node1" {
		t.Errorf("services: %+v", r)
	}
	get(t, srv, api.PathServices+"?window=all&service=web&n=1", 200, &r)
	if r.Count != 1 || r.Services[0].Kind != "container" || !near(r.Services[0].Pct, 100) || r.Window.Filter.Service != "web" {
		t.Errorf("web: %+v", r)
	}
	get(t, srv, api.PathServices+"?service=nope", 200, &r)
	if r.Count != 0 || r.Window.ShownJ != 0 {
		t.Errorf("no such service: %+v", r)
	}
	get(t, srv, api.PathServices+"?n=x", 400, nil)
}

func TestFlameEndpoint(t *testing.T) {
	srv, _ := newTestServer(t, 300, 4)
	var r api.FlameResponse
	get(t, srv, api.PathFlame+"?window=all", 200, &r)
	if r.Count != 4 || strings.Join(r.Stacks[0].Frames, ";") != "main.main;main.round;main.hot" {
		t.Fatalf("flame: %+v", r.Stacks)
	}
	var sum float64
	for _, s := range r.Stacks {
		sum += s.EnergyJ
	}
	if !near(sum+r.Window.UnattributedJ, r.Window.ActiveJ) {
		t.Errorf("Σ stacks %v + unattributed != active %v", sum, r.Window.ActiveJ)
	}
	get(t, srv, api.PathFlame+"?pid=43", 200, &r)
	if r.Count != 2 {
		t.Errorf("pid 43: %+v", r.Stacks)
	}
	get(t, srv, api.PathFlame+"?n=5", 400, nil)
	get(t, srv, api.PathFlame+"?window=nope", 400, nil)
	get(t, srv, api.PathFlame+"?points=0", 400, nil)
}

func TestEndpointsEndpoint(t *testing.T) {
	srv, ring := newTestServer(t, 10, 3) // pid 43 (webapp) runs under main.handleLogin; pid 42 has no handler
	var wantJ float64                    // every pid-43 stack is inside main.handleLogin
	for _, iv := range ring.Snapshot() {
		for _, s := range iv.Stacks {
			if s.PID == 43 {
				wantJ += s.EnergyJ
			}
		}
	}
	var r api.EndpointsResponse
	get(t, srv, api.PathEndpoints+"?window=all", 200, &r)
	if r.Note != EndpointsNote || r.Count != 1 || len(r.Endpoints) != 1 || wantJ == 0 {
		t.Fatalf("endpoints: %+v (want %v J)", r, wantJ)
	}
	e := r.Endpoints[0]
	if e.Rank != 1 || e.Endpoint != "main.handleLogin" || e.Handler != "main.handleLogin" || e.PID != 43 || e.Comm != "webapp" ||
		!near(e.EnergyJ, wantJ) || !near(e.Pct, 100*wantJ/r.Window.ShownJ) || !near(e.EnergyJ+r.OtherJ, r.Window.ShownJ) {
		t.Errorf("endpoint: %+v other %v shown %v", e, r.OtherJ, r.Window.ShownJ)
	}
	get(t, srv, api.PathEndpoints+"?window=all&comm=busyloop", 200, &r)
	if r.Count != 0 || r.OtherJ == 0 || !near(r.OtherJ, r.Window.ShownJ) {
		t.Errorf("busyloop has no handler: %+v", r)
	}
	get(t, srv, api.PathEndpoints+"?window=all&n=1&pid=43", 200, &r)
	if r.Count != 1 || len(r.Endpoints) != 1 || r.OtherJ != 0 {
		t.Errorf("pid 43, n=1: %+v", r)
	}
	// [] not null, so clients can iterate without a nil check.
	g := get(t, srv, api.PathEndpoints+"?pid=7", 200, nil)
	if eps, ok := g.(map[string]any)["endpoints"].([]any); !ok || len(eps) != 0 {
		t.Errorf("endpoints is not []: %v", g)
	}
	get(t, srv, api.PathEndpoints+"?window=nope", 400, nil)
	get(t, srv, api.PathEndpoints+"?n=-1", 400, nil)
}

// A Caddy server gets one row per module, not one for all requests, and the rows plus
// other_j are still all of its energy (S16).
func TestEndpointsCaddy(t *testing.T) {
	const caddyhttp = "github.com/caddyserver/caddy/v2/modules/caddyhttp"
	names := []string{
		"runtime.gcBgMarkWorker", "net/http.serverHandler.ServeHTTP", caddyhttp + ".(*Server).ServeHTTP",
		caddyhttp + ".HandlerFunc.ServeHTTP", caddyhttp + "/encode.(*Encode).ServeHTTP",
		caddyhttp + "/fileserver.(*FileServer).ServeHTTP", caddyhttp + "/reverseproxy.(*Handler).ServeHTTP",
		caddyhttp + ".(*StaticResponse).ServeHTTP", caddyhttp + ".StaticResponse.ServeHTTP", // wrapper, method
	}
	const gc, conn, caddy, router, encode, files, proxy, wrapper, respond = 1, 2, 3, 4, 5, 6, 7, 8, 9
	var table []symbol.StaticSym
	for i, n := range names {
		table = append(table, symbol.StaticSym{Addr: uint64(i+1) << 12, Size: 1 << 12, Name: n, Module: "/usr/bin/caddy"})
	}
	var samples []attrib.Sample
	for _, s := range []struct {
		weight uint64
		frames []uint64 // root first
	}{
		{40, []uint64{conn, caddy, router, encode, router, files}},
		{1, []uint64{conn, caddy, router, wrapper}}, // the sample ended in the wrapper
		{9, []uint64{conn, caddy, router, wrapper, respond}},
		{25, []uint64{conn, caddy, router, encode, router, proxy}},
		{10, []uint64{conn, caddy, router, encode}},
		{5, []uint64{conn, caddy}},
		{10, []uint64{gc}},
	} {
		sample := attrib.Sample{TGID: 9, PID: 9, Weight: s.weight}
		for _, f := range slices.Backward(s.frames) { // samples are leaf first
			sample.User = append(sample.User, f<<12+8)
		}
		samples = append(samples, sample)
	}
	res := energy.Compute(energy.Input{Start: t0, End: t0.Add(time.Second), PackageUJ: 12_000_000, IdleWatts: 2, Samples: samples},
		symbol.NewStatic(table), func(uint32) string { return "caddy" }, energy.Options{})
	ring := NewRing[Interval](1)
	ring.Push(NewInterval(Meta{Seq: 1, End: t0.Add(time.Second), Dt: time.Second}, res))
	srv := httptest.NewServer(NewServer(ring, nil, testInfo, func() Status { return Status{} }))
	defer srv.Close()

	var r api.EndpointsResponse
	get(t, srv, api.PathEndpoints+"?window=all&comm=caddy", 200, &r)
	want := map[string]float64{"file_server": 4, "reverse_proxy": 2.5, "static_response": 1, "encode": 1, "caddy (routing, access log)": 0.5}
	sum := r.OtherJ
	for _, e := range r.Endpoints {
		if !near(e.EnergyJ, want[e.Endpoint]) {
			t.Errorf("%s = %v J, want %v", e.Endpoint, e.EnergyJ, want[e.Endpoint])
		}
		if strings.Contains(e.Handler, "(*StaticResponse)") {
			t.Errorf("the row is named after the wrapper: %s", e.Handler)
		}
		sum += e.EnergyJ
	}
	if len(r.Endpoints) != len(want) || !near(r.OtherJ, 1) || !near(sum, r.Window.ShownJ) || !near(sum, 10) {
		t.Errorf("%d rows, other %v J, rows + other %v J, shown %v J", len(r.Endpoints), r.OtherJ, sum, r.Window.ShownJ)
	}
}

func TestHealthEndpoint(t *testing.T) {
	srv, _ := newTestServer(t, 300, 0)
	var h api.HealthResponse
	get(t, srv, api.PathHealth, 200, &h)
	if h.Status != "waiting" || h.LastInterval != nil || h.Held != 0 || h.Keep != 300 || h.Version != "v1" {
		t.Errorf("before the first interval: %+v", h)
	}
	srv, _ = newTestServer(t, 300, 3)
	get(t, srv, api.PathHealth, 200, &h)
	want := api.HealthResponse{
		Status: "ok", Version: "v1", Node: "node1", Event: "cycles", Source: "script", IdleWatts: 2, IdleSource: "-idle-watts",
		FreqHz: 99, CPUs: 2, IntervalMS: 1000, Keep: 300, Held: 3, LastSeq: 3,
		Sampler: api.Health{CPUSamples: 99, Idle: 1}, Skipped: 3, LastError: "reset",
	}
	if h.LastInterval == nil || !h.LastInterval.Equal(t0.Add(3*time.Second)) {
		t.Errorf("last_interval = %v", h.LastInterval)
	}
	h.LastInterval = nil
	if h != want {
		t.Errorf("health\n got %+v\nwant %+v", h, want)
	}

	// No status func: zero skipped.
	ring := NewRing[Interval](1)
	s2 := httptest.NewServer(NewServer(ring, nil, testInfo, nil))
	defer s2.Close()
	get(t, s2, api.PathHealth, 200, &h)
	if h.Skipped != 0 {
		t.Errorf("nil status: %+v", h)
	}
}

func TestUnknownPathAndMethod(t *testing.T) {
	srv, _ := newTestServer(t, 10, 1)
	var e api.Error
	get(t, srv, "/api/v1/nope", 404, &e)
	if !strings.Contains(e.Error, "/api/v1/nope") {
		t.Errorf("404 body: %+v", e)
	}
	get(t, srv, "/api/intervals", 404, nil) // unversioned paths are not served
	resp, err := http.Post(srv.URL+api.PathFunctions, "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", resp.StatusCode)
	}
}

// keyPaths lists every object key in a decoded JSON value as a dotted path, with []
// for array elements, sorted and without duplicates.
func keyPaths(v any) []string {
	set := map[string]bool{}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				p := k
				if prefix != "" {
					p = prefix + "." + k
				}
				set[p] = true
				walk(p, e)
			}
		case []any:
			for _, e := range x {
				walk(prefix+"[]", e)
			}
		}
	}
	walk("", v)
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var windowKeys = []string{
	"window", "window.active_j", "window.filter", "window.filter.comm", "window.filter.pid", "window.filter.service", "window.first_seq",
	"window.from", "window.idle_j", "window.intervals", "window.invariant_err_uj", "window.invariant_ok",
	"window.last_seq", "window.node", "window.package_j", "window.seconds", "window.shown_j", "window.to", "window.unattributed_j",
	"window.samples", "window.variance_j2", "window.covered_s",
}

// phaseKeys are the keys of an api.XrayPhase.
func phaseKeys(prefix string) []string {
	keys := []string{"energy_j", "margin_j", "samples", "steps", "steps[].from_ms", "steps[].to_ms", "steps[].request_j", "steps[].beside_j",
		"steps[].samples", "work", "work[].name", "work[].kind", "work[].started_by", "work[].energy_j", "work[].margin_j", "work[].samples"}
	for i := range keys {
		keys[i] = prefix + keys[i]
	}
	return keys
}

// flowKeys are the keys of /flow when its steps are this deep.
func flowKeys(depth int) []string {
	keys := append([]string{"programs", "programs[].comm", "programs[].energy_j", "programs[].more", "programs[].pids", "programs[].service",
		"programs[].margin_j", "programs[].samples"}, windowKeys...)
	steps := "programs[].steps"
	for range depth {
		keys = append(keys, steps, steps+"[].name", steps+"[].kind", steps+"[].started_by", steps+"[].energy_j", steps+"[].more",
			steps+"[].burned", steps+"[].burned[].function", steps+"[].burned[].energy_j",
			steps+"[].margin_j", steps+"[].samples", steps+"[].burned[].margin_j", steps+"[].burned[].samples")
		steps += "[].steps"
	}
	return append(keys, steps)
}

// TestJSONKeysPinned pins every key of every endpoint. A failure here means the
// /api/v1 contract changed: add a new key on purpose (and update the dashboard),
// never rename or drop one inside v1.
func TestJSONKeysPinned(t *testing.T) {
	ring := NewRing[Interval](300)
	h := openHistory(t, t.TempDir(), 1<<20)
	for seq := 1; seq <= 3; seq++ {
		ring.Push(scripted(seq))
		h.Export(resultOf(scriptedInput(seq)))
	}
	h.Close()
	for _, iv := range append(requestedRun(), xrayed()...) {
		ring.Push(iv)
	}
	info := testInfo
	info.Requests, info.Xray = true, true
	srv := httptest.NewServer(NewServer(ring, h, info, nil))
	defer srv.Close()
	cases := map[string][]string{
		api.PathIntervals: {
			"intervals", "intervals[].active_j", "intervals[].cpus", "intervals[].event", "intervals[].functions",
			"intervals[].health", "intervals[].health.cpu_samples", "intervals[].health.dropped", "intervals[].health.idle",
			"intervals[].health.missing_stacks", "intervals[].health.stack_errors", "intervals[].idle_exceeds_package",
			"intervals[].idle_j", "intervals[].idle_watts", "intervals[].interval_ms", "intervals[].invariant_err_uj",
			"intervals[].invariant_ok", "intervals[].package_j", "intervals[].processes", "intervals[].processes[].comm",
			"intervals[].processes[].energy_j", "intervals[].processes[].pct", "intervals[].processes[].pid",
			"intervals[].processes[].cgroup", "intervals[].processes[].service", "intervals[].processes[].service_kind", "node",
			"intervals[].seq", "intervals[].source", "intervals[].time", "intervals[].unattributed_j", "latest_seq",
		},
		api.PathFunctions: append([]string{
			"count", "functions", "functions[].comm", "functions[].function", "functions[].module", "functions[].pid",
			"functions[].rank", "functions[].self_j", "functions[].self_pct", "functions[].self_weight", "functions[].total_j",
			"functions[].total_pct", "functions[].total_weight", "functions[].self_samples", "functions[].total_samples",
			"functions[].self_margin_j", "functions[].total_margin_j", "functions[].cgroup", "functions[].service", "functions[].service_kind",
		}, windowKeys...),
		api.PathProcesses: append([]string{
			"count", "processes", "processes[].comm", "processes[].energy_j", "processes[].pct", "processes[].pid",
			"processes[].cgroup", "processes[].service", "processes[].service_kind", "processes[].samples", "processes[].margin_j",
		}, windowKeys...),
		api.PathFlame: append([]string{
			"count", "stacks", "stacks[].comm", "stacks[].energy_j", "stacks[].frames", "stacks[].pid", "stacks[].service",
			"stacks[].samples", "stacks[].variance_j2",
		}, windowKeys...),
		api.PathEndpoints: append([]string{
			"count", "endpoints", "endpoints[].comm", "endpoints[].endpoint", "endpoints[].energy_j", "endpoints[].handler",
			"endpoints[].pct", "endpoints[].pid", "endpoints[].rank", "note", "other_j",
			"endpoints[].cgroup", "endpoints[].service", "endpoints[].service_kind", "endpoints[].samples", "endpoints[].margin_j",
		}, windowKeys...),
		api.PathServices: append([]string{
			"count", "services", "services[].cgroup", "services[].energy_j", "services[].pct", "services[].rank",
			"services[].service", "services[].service_kind", "services[].samples", "services[].margin_j",
		}, windowKeys...),
		api.PathRequests: append([]string{
			"servers", "servers[].cgroup", "servers[].comm", "servers[].count", "servers[].energy_j", "servers[].margin_j",
			"servers[].more_j", "servers[].pages", "servers[].pages[].energy_j", "servers[].pages[].host", "servers[].pages[].margin_j",
			"servers[].pages[].method", "servers[].pages[].path", "servers[].pages[].pct", "servers[].pages[].requests",
			"servers[].pages[].samples", "servers[].pid", "servers[].requests", "servers[].rest_j", "servers[].samples",
			"servers[].service", "servers[].service_kind",
		}, windowKeys...),
		api.PathXray: append(append([]string{
			"count", "pages", "pages[].cgroup", "pages[].comm", "pages[].host", "pages[].method", "pages[].path", "pages[].pid",
			"pages[].requests", "pages[].service", "pages[].service_kind", "pages[].before", "pages[].after",
			"pages[].meanwhile", "pages[].meanwhile.energy_j", "pages[].meanwhile.margin_j", "pages[].meanwhile.samples",
			"pages[].meanwhile.steps", "pages[].meanwhile.work",
		}, append(phaseKeys("pages[].before."), phaseKeys("pages[].after.")...)...), windowKeys...),
		api.PathFlow: flowKeys(3),
		api.PathFunctions + "?points=10": append([]string{
			"count", "functions", "functions[].comm", "functions[].function", "functions[].module", "functions[].pid",
			"functions[].rank", "functions[].self_j", "functions[].self_pct", "functions[].self_weight", "functions[].total_j",
			"functions[].total_pct", "functions[].total_weight", "functions[].self_samples", "functions[].total_samples",
			"functions[].self_margin_j", "functions[].total_margin_j", "functions[].cgroup", "functions[].service", "functions[].service_kind",
			"functions[].self_curve", "functions[].total_curve", "window.curve", "window.curve.idle_w", "window.curve.package_w",
			"window.curve.shown_w", "window.curve.times",
		}, windowKeys...),
		api.PathHealth: {
			"cpus", "event", "freq_hz", "held", "history", "history.last_error", "history.limit_bytes", "history.minutes",
			"history.oldest", "history.used_bytes", "idle_source", "idle_watts", "interval_ms", "keep", "last_error",
			"last_interval", "last_seq", "node", "requests", "sampler", "sampler.cpu_samples", "sampler.dropped", "sampler.idle",
			"sampler.missing_stacks", "sampler.stack_errors", "skipped", "source", "status", "version", "xray",
		},
		api.PathHistory + "?from=2026-12-04T10:00:00Z&to=2026-12-04T11:00:00Z": {
			"from", "minutes", "minutes[].active_j", "minutes[].from", "minutes[].functions", "minutes[].functions[].comm",
			"minutes[].functions[].caller", "minutes[].functions[].energy_j", "minutes[].functions[].function", "minutes[].functions[].kind",
			"minutes[].package_j", "minutes[].peak_watts", "minutes[].programs", "minutes[].programs[].comm", "minutes[].programs[].energy_j",
			"minutes[].seconds", "minutes[].to", "node", "to", "unreadable",
		},
		api.PathPrograms + "?from=2026-12-04T10:00:00Z&to=2026-12-04T11:00:00Z": {
			"from", "node", "package_j", "programs", "programs[].comm", "programs[].energy_j", "programs[].file", "programs[].first",
			"programs[].last", "programs[].seconds", "programs[].services", "seconds", "to", "unreadable",
		},
	}
	for path, want := range cases {
		sort.Strings(want)
		got := keyPaths(get(t, srv, path, 200, nil))
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s keys:\n got %v\nwant %v", path, got, want)
		}
	}
	var e any
	e = get(t, srv, api.PathFunctions+"?n=x", 400, nil)
	if got := keyPaths(e); strings.Join(got, ",") != "error" {
		t.Errorf("error keys: %v", got)
	}
}

// TestConcurrentReads reads every endpoint from many goroutines while a collector
// pushes into a small ring that keeps wrapping. Run with -race.
func TestConcurrentReads(t *testing.T) {
	ring := NewRing[Interval](8)
	h := NewServer(ring, nil, testInfo, nil)
	ivs := scriptedRun(200)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for _, iv := range ivs {
			ring.Push(iv)
		}
	}()
	paths := []string{
		api.PathIntervals + "?since=3", api.PathFlow, api.PathFunctions + "?window=5s&points=3", api.PathProcesses,
		api.PathFlame + "?window=all", api.PathEndpoints, api.PathServices, api.PathHealth,
	}
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest("GET", paths[(g+i)%len(paths)], nil))
				if rec.Code != 200 {
					t.Errorf("%s: %d", paths[(g+i)%len(paths)], rec.Code)
					return
				}
				var w struct {
					Window *api.Window `json:"window"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &w); err != nil {
					t.Error(err)
					return
				}
				if w.Window != nil && !w.Window.InvariantOK {
					t.Errorf("invariant flagged under concurrency: %+v", w.Window)
				}
			}
		}(g)
	}
	wg.Wait()
}

// Only a few answers are made at the same time, as each can need a lot of memory.
func TestAtOnce(t *testing.T) {
	s := NewServer(NewRing[Interval](4), nil, testInfo, nil)
	var busy, most atomic.Int32
	enter, leave := make(chan struct{}), make(chan struct{})
	s.mux = http.NewServeMux()
	s.mux.HandleFunc("/slow", func(http.ResponseWriter, *http.Request) {
		most.Store(max(most.Load(), busy.Add(1)))
		enter <- struct{}{}
		<-leave
		busy.Add(-1)
	})
	s.mux.HandleFunc(api.PathHealth, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { s.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/slow", nil)) })
	}
	for range atOnce {
		<-enter
	}
	rec := httptest.NewRecorder()
	if s.ServeHTTP(rec, httptest.NewRequest("GET", api.PathHealth, nil)); rec.Code != http.StatusTeapot {
		t.Errorf("health has to wait: %d", rec.Code)
	}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	s.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(gone, "GET", "/slow", nil)) // comes back, as nobody waits for it
	go func() {
		for range enter {
		}
	}()
	close(leave)
	wg.Wait()
	close(enter)
	if most.Load() != atOnce || len(s.turn) != 0 {
		t.Errorf("%d at the same time, want %d; %d places are still taken", most.Load(), atOnce, len(s.turn))
	}
}
