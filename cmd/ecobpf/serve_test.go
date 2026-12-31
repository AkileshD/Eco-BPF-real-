package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

// serveRun is one `ecobpf serve` running in the background of a test.
type serveRun struct {
	client         *api.Client
	stop           context.CancelFunc
	done           chan int
	stdout, stderr *bytes.Buffer
	base           string // http://host:port
}

// startServe runs `ecobpf serve -interval 100ms -addr 127.0.0.1:0 args...` with the
// fakes energyEnv installed, and waits until the API listens.
func startServe(t *testing.T, args ...string) *serveRun {
	t.Helper()
	realCtx, realListening := serveContext, serveListening
	t.Cleanup(func() { serveContext, serveListening = realCtx, realListening })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	serveContext = func() (context.Context, context.CancelFunc) { return ctx, cancel }
	addr := make(chan string, 1)
	serveListening = func(a string) { addr <- a }

	r := &serveRun{stop: cancel, done: make(chan int, 1), stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}
	go func() {
		r.done <- run(append([]string{"serve", "-interval", "100ms", "-addr", "127.0.0.1:0"}, args...), r.stdout, r.stderr)
	}()
	select {
	case a := <-addr:
		r.base = "http://" + a
		r.client = api.NewClient(r.base)
	case code := <-r.done:
		t.Fatalf("serve exited %d before listening:\n%s", code, r.stderr)
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not start listening")
	}
	return r
}

// waitSeq polls /intervals until the agent has produced at least seq intervals.
func (r *serveRun) waitSeq(t *testing.T, seq uint64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		iv, err := r.client.Intervals(context.Background(), 0)
		if err != nil {
			t.Fatal(err)
		}
		if iv.LatestSeq >= seq {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no interval %d within 10 s", seq)
}

// finish stops serve and returns its exit code.
func (r *serveRun) finish(t *testing.T) int {
	t.Helper()
	r.stop()
	select {
	case code := <-r.done:
		return code
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop")
		return -1
	}
}

// End to end: fake sampler + scripted RAPL (2 J per interval) + fake symbolizer →
// every endpoint over HTTP, through the real collector loop and ring buffer.
func TestServeEndToEnd(t *testing.T) {
	fake := &fakeSampler{batch: busyBatch()}
	energyEnv(t, fake, steps)
	machine := procFS.(fstest.MapFS) // pid 42's cgroup has the number 1000
	machine["sys/fs/cgroup/cgroup.controllers"] = &fstest.MapFile{}
	machine["sys/fs/cgroup/system.slice/busyloop.service"] = &fstest.MapFile{Mode: fs.ModeDir, Sys: &syscall.Stat_t{Ino: 1000}}
	r := startServe(t, "-idle-watts", "0", "-keep", "3", "-node", "victus", "-metrics-addr", "127.0.0.1:0")
	r.waitSeq(t, 5)
	ctx := context.Background()

	iv, err := r.client.Intervals(ctx, 0)
	if err != nil || len(iv.Intervals) != 3 || iv.Intervals[2].Seq != iv.LatestSeq || iv.Intervals[0].Seq != iv.LatestSeq-2 {
		t.Fatalf("ring of 3 after %d intervals: %+v, %v", iv.LatestSeq, iv.Intervals, err)
	}
	last := iv.Intervals[2]
	if last.PackageJ != 2 || last.ActiveJ != 2 || !last.InvariantOK || last.Event != "cpu-clock" || last.Source != "script" ||
		last.CPUs != 2 || last.Health.CPUSamples != 197 || last.Functions != 6 || len(last.Processes) != 2 {
		t.Errorf("newest interval: %+v", last)
	}

	fr, err := r.client.Functions(ctx, api.Query{Window: time.Hour, Comm: "busyloop"})
	if err != nil {
		t.Fatal(err)
	}
	if fr.Window.Intervals != 3 || !fr.Window.InvariantOK || math.Abs(fr.Window.ActiveJ-6) > 1e-9 || math.Abs(fr.Window.ShownJ-3) > 1e-9 {
		t.Errorf("window: %+v", fr.Window)
	}
	if len(fr.Functions) == 0 || fr.Functions[0].Function != "main.hot" || math.Abs(fr.Functions[0].SelfPct-70) > 1e-9 || fr.Functions[0].Comm != "busyloop" {
		t.Errorf("functions: %+v", fr.Functions)
	}

	pr, err := r.client.Processes(ctx, api.Query{Window: time.Hour})
	if err != nil || pr.Count != 2 {
		t.Errorf("processes: %+v, %v", pr, err)
	}

	sr, err := r.client.Services(ctx, api.Query{Window: time.Hour})
	if err != nil || sr.Count != 2 || sr.Services[0].Name != "[unknown]" && sr.Services[1].Name != "[unknown]" ||
		sr.Services[0].Name != "busyloop.service" && sr.Services[1].Name != "busyloop.service" || sr.Window.Node != "victus" {
		t.Errorf("services: %+v, %v", sr, err)
	}

	fl, err := r.client.Flame(ctx, api.Query{Window: time.Hour, PID: 42})
	if err != nil || fl.Count == 0 || fl.Stacks[0].Comm != "busyloop" || fl.Stacks[0].Frames[len(fl.Stacks[0].Frames)-1] != "main.hot" {
		t.Errorf("flame: %+v, %v", fl, err)
	}

	ep, err := r.client.Endpoints(ctx, api.Query{Window: time.Hour})
	var epJ float64
	for _, e := range ep.Endpoints {
		epJ += e.EnergyJ
	}
	if err != nil || !strings.Contains(ep.Note, "handler") || ep.Window.Intervals != 3 || math.Abs(epJ+ep.OtherJ-ep.Window.ShownJ) > 1e-9 {
		t.Errorf("endpoints: %+v, %v", ep, err)
	}

	h, err := r.client.Health(ctx)
	if err != nil || h.Status != "ok" || h.Event != "cpu-clock" || h.Source != "script" || h.IdleSource != "-idle-watts" ||
		h.FreqHz != 99 || h.CPUs != 2 || h.IntervalMS != 100 || h.Keep != 3 || h.Held != 3 || h.LastInterval == nil || h.Skipped != 0 {
		t.Errorf("health: %+v, %v", h, err)
	}

	// The dashboard is served at /, next to the API; unknown API paths stay JSON 404s.
	for path, want := range map[string]string{
		"/": "<title>EcoBPF</title>", "/app.js": "/api/v1", api.Version + "/nope": `"error"`,
		"/metrics": `ecobpf_service_joules_total{node="victus",source="script",service="busyloop.service",service_kind="systemd"} `,
	} {
		resp, err := http.Get(r.base + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if wantCode := map[bool]int{true: 404, false: 200}[strings.HasSuffix(path, "nope")]; resp.StatusCode != wantCode || !strings.Contains(string(b), want) {
			t.Errorf("GET %s: %d, want %d with %q", path, resp.StatusCode, wantCode, want)
		}
	}

	// The second address has the metrics and nothing else.
	only := regexp.MustCompile(`only the metrics: (http://\S+)/metrics`).FindStringSubmatch(r.stdout.String())
	if only == nil {
		t.Fatalf("no second address:\n%s", r.stdout)
	}
	for path, want := range map[string]int{"/metrics": 200, api.PathHealth: 404, "/": 404} {
		resp, err := http.Get(only[1] + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("GET %s at the second address: %d, want %d", path, resp.StatusCode, want)
		}
	}

	if code := r.finish(t); code != 0 {
		t.Errorf("exit %d: %s", code, r.stderr)
	}
	for _, want := range []string{
		"# serving http://127.0.0.1:", "# dashboard http://127.0.0.1:", "/api/v1/ (intervals, functions, processes, services, requests, xray, flow, flame, endpoints, health, history, programs, spikes, odd)",
		"# energy source script, idle 0.00 W (-idle-watts); event cpu-clock @ 99 Hz on 2 CPUs, interval 100ms, keep 3",
		"# per-function joules are estimates",
	} {
		if !strings.Contains(r.stdout.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
	if !fake.closed {
		t.Error("sampler not closed")
	}
	if strings.Count(r.stderr.String(), "stacks were gone") != 1 {
		t.Errorf("health warning not printed once:\n%s", r.stderr)
	}
}

// On the Mac: -mock-watts uses the fake workload, so the whole API works without eBPF.
func TestServeMockWorkload(t *testing.T) {
	energyEnv(t, nil, nil)
	r := startServe(t, "-mock-watts", "15", "-idle-watts", "5")
	r.waitSeq(t, 2)
	fr, err := r.client.Functions(context.Background(), api.Query{Window: time.Hour, Comm: "busyloop"})
	if err != nil || len(fr.Functions) < 2 || fr.Functions[0].Function != "main.hot" ||
		math.Abs(fr.Functions[0].SelfPct-70) > 1e-6 || fr.Functions[1].Function != "main.warm" || !fr.Window.InvariantOK {
		t.Errorf("mock functions: %+v, %v", fr, err)
	}
	if code := r.finish(t); code != 0 || !strings.Contains(r.stderr.String(), "built-in fake workload") || !strings.Contains(r.stdout.String(), "energy source mock") {
		t.Errorf("exit %d:\n%s\n%s", code, r.stdout, r.stderr)
	}
}

// ecobpf services shows them by name, and says that mock joules are not real.
func TestServices(t *testing.T) {
	energyEnv(t, nil, nil)
	r := startServe(t, "-mock-watts", "15", "-idle-watts", "5", "-node", "victus")
	r.waitSeq(t, 2)
	for _, tc := range []struct {
		args []string
		code int
		want []string
	}{
		{nil, 0, []string{"victus used ", " W), ESTIMATED per service:", "66.7%", "busyloop.service (systemd)", "33.3%", "webapp (container)", "not real joules"}},
		{[]string{"-n", "1"}, 0, []string{"and 1 more (-n 2)"}},
		{[]string{"-json"}, 0, []string{`"service":"webapp","service_kind":"container","cgroup":"/system.slice/docker-webapp.scope"`, `"node":"victus"`}},
		{[]string{"-n", "0"}, 2, []string{"-n at least 1"}},
	} {
		var out bytes.Buffer
		if code := run(append([]string{"services", "-agent", r.base + "/"}, tc.args...), &out, &out); code != tc.code {
			t.Errorf("%v: exit %d", tc.args, code)
		}
		for _, want := range tc.want {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%v: no %q in\n%s", tc.args, want, &out)
			}
		}
	}
	r.finish(t)
	var out bytes.Buffer
	if code := run([]string{"services", "-agent", r.base}, &out, &out); code != 1 || !strings.Contains(out.String(), "no agent answers there") {
		t.Errorf("no agent: exit %d\n%s", code, &out)
	}
	out.Reset()
	printServices(&out, api.ServicesResponse{}, "mock")
	if !strings.Contains(out.String(), "nothing yet") {
		t.Errorf("before the first interval:\n%s", &out)
	}
}

// An implausible RAPL interval is skipped, counted in /health, and serve goes on.
func TestServeImplausible(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, func(n int) (uint64, error) {
		if n == 2 {
			return 5, nil // went backwards: read as a wrap, implies ~10^7 W
		}
		if n > 2 {
			return 5 + uint64(n-2)*1_000_000, nil
		}
		return uint64(n) * 1_000_000, nil
	})
	r := startServe(t, "-idle-watts", "0")
	r.waitSeq(t, 3)
	h, err := r.client.Health(context.Background())
	if err != nil || h.Skipped != 1 || !strings.Contains(h.LastError, "implausible") {
		t.Errorf("health: %+v, %v", h, err)
	}
	iv, _ := r.client.Intervals(context.Background(), 0)
	for i, x := range iv.Intervals {
		if x.Seq != uint64(i+1) || x.PackageJ != 1 {
			t.Errorf("interval %d: seq %d package %v (seq must have no gap)", i, x.Seq, x.PackageJ)
		}
	}
	if code := r.finish(t); code != 0 || strings.Count(r.stderr.String(), "warn: interval skipped") != 1 {
		t.Errorf("exit %d:\n%s", code, r.stderr)
	}
}

func TestServeFlags(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	for _, tc := range []cliCase{
		{"bad keep", []string{"serve", "-keep", "0"}, 2, "", "-keep"},
		{"bad interval", []string{"serve", "-interval", "10s"}, 2, "", "outside"},
		{"bad event", []string{"serve", "-event", "llc"}, 2, "", "unknown event"},
		{"bad freq", []string{"serve", "-freq", "0"}, 2, "", "-freq"},
		{"bad mock", []string{"serve", "-mock-watts", "-1"}, 2, "", "-mock-watts"},
		{"unknown flag", []string{"serve", "-json"}, 2, "", "flag provided but not defined"},
		{"bad metrics-top", []string{"serve", "-metrics-top", "0"}, 2, "", "-metrics-top"},
		{"bad metrics-addr", []string{"serve", "-idle-watts", "0", "-addr", "127.0.0.1:0", "-metrics-addr", "127.0.0.1:notaport"}, 1, "", "-metrics-addr"},
		{"bad addr", []string{"serve", "-idle-watts", "0", "-addr", "127.0.0.1:notaport"}, 1, "", "ecobpf serve:"},
	} {
		t.Run(tc.name, func(t *testing.T) { checkCLI(t, tc) })
	}
}

func TestServeErrors(t *testing.T) {
	// No eBPF and no -mock-watts: the pipeline cannot open.
	energyEnv(t, nil, nil)
	var out, errOut bytes.Buffer
	if code := run([]string{"serve", "-addr", "127.0.0.1:0"}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "eBPF sampling needs Linux") {
		t.Errorf("no sampler: exit %d, %s", code, errOut.String())
	}

	// The sampler fails inside the collector loop: serve stops with exit 1.
	energyEnv(t, &failAfter{fakeSampler: fakeSampler{batch: busyBatch()}, ok: 1}, steps)
	r := startServe(t, "-idle-watts", "0")
	select {
	case code := <-r.done:
		if code != 1 || !strings.Contains(r.stderr.String(), "map gone") {
			t.Errorf("collector error: exit %d, %s", code, r.stderr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop on a collector error")
	}

	// The port is taken.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	errOut.Reset()
	if code := run([]string{"serve", "-idle-watts", "0", "-addr", ln.Addr().String()}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "address already in use") {
		t.Errorf("port taken: exit %d, %s", code, errOut.String())
	}
}

func TestIsLoopback(t *testing.T) {
	for addr, want := range map[net.Addr]bool{
		&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}: true,
		&net.TCPAddr{IP: net.IPv6loopback}:       true,
		&net.TCPAddr{IP: net.IPv4zero}:           false,
		&net.TCPAddr{IP: net.IPv4(10, 0, 0, 2)}:  false,
		&net.UnixAddr{Name: "/tmp/x"}:            false,
	} {
		if got := isLoopback(addr); got != want {
			t.Errorf("isLoopback(%v) = %v", addr, got)
		}
	}
}

// A web page that has pointed its own name at 127.0.0.1 gets nothing from the agent.
func TestServeLocalNames(t *testing.T) {
	energyEnv(t, nil, nil)
	r := startServe(t, "-mock-watts", "15", "-idle-watts", "5")
	port := r.base[strings.LastIndex(r.base, ":"):]
	for host, want := range map[string]int{
		"127.0.0.1" + port: 200, "localhost" + port: 200, "LocalHost": 200, "[::1]" + port: 200, "[::1]": 200, "192.168.1.7" + port: 200, "eco.localhost" + port: 200,
		"evil.example" + port: 403, "evil.example": 403, "127.0.0.1.evil.example" + port: 403, "localhost.evil.example": 403, "notlocalhost": 403,
	} {
		for _, path := range []string{"/", "/metrics", "/api/v1/health"} {
			req, _ := http.NewRequest("GET", r.base+path, nil)
			req.Host = host
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if res.Body.Close(); res.StatusCode != want {
				t.Errorf("Host %s, %s: %d, want %d", host, path, res.StatusCode, want)
			}
		}
	}
	if code := r.finish(t); code != 0 {
		t.Errorf("exit %d\n%s", code, r.stderr)
	}
}

// A client that never reads its answer must not keep it in the agent's memory.
func TestWebServer(t *testing.T) {
	done := make(chan error, 1)
	s := webServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, err := io.Copy(w, io.LimitReader(rand.Reader, 100<<20)) // more than the kernel takes over
		done <- err
	}))
	if s.WriteTimeout <= 0 || s.IdleTimeout <= 0 || s.ReadHeaderTimeout <= 0 {
		t.Fatalf("a client can take as long as it wants: %+v", s)
	}
	s.WriteTimeout = 200 * time.Millisecond // not a minute
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go s.Serve(ln)
	defer s.Close()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprint(c, "GET / HTTP/1.1\r\nHost: localhost\r\n\r\n")
	select {
	case err := <-done:
		if err == nil {
			t.Error("everything was written, though nobody read it")
		}
	case <-time.After(10 * time.Second):
		t.Error("the answer still waits for its reader")
	}
}
