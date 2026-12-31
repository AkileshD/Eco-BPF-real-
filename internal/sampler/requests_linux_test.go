//go:build linux && amd64

package sampler

import (
	"cmp"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/gohttp"
)

// testServer has a page that computes, one that sends a lot, and one that does nothing. Two more
// compute on another goroutine: one answers first, one waits for the result.
const testServer = `package main

import (
	"net/http"
	"os"
	"strings"
	"time"
)

//go:noinline
func burn(d time.Duration) (x uint64) {
	for end := time.Now().Add(d); time.Now().Before(end); {
		for i := uint64(0); i < 10000; i++ {
			x = x*31 + i
		}
	}
	return x
}

var data = []byte(strings.Repeat("all work and no play ", 100000))

func main() {
	http.HandleFunc("/student/", func(w http.ResponseWriter, r *http.Request) { burn(8 * time.Millisecond); w.Write([]byte("ok")) })
	http.HandleFunc("/download", func(w http.ResponseWriter, r *http.Request) { w.Write(data) })
	http.HandleFunc("/late", func(w http.ResponseWriter, r *http.Request) { go burn(8 * time.Millisecond); w.Write([]byte("ok")) })
	http.HandleFunc("/helped", func(w http.ResponseWriter, r *http.Request) {
		done := make(chan uint64)
		go func() { done <- burn(8 * time.Millisecond) }()
		<-done
		w.Write([]byte("ok"))
	})
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {})
	go http.ListenAndServe(os.Args[1], nil)
	panic(http.ListenAndServeTLS(os.Args[2], os.Args[3], os.Args[3], nil))
}
`

// webServer is a running testServer.
type webServer struct {
	pid           int
	plain, secure string // where it answers HTTP/1.1 and HTTP/2
	info          gohttp.Server
}

// startWebServer builds and starts it. $ECOBPF_TEST_GO is the go command to build it with, to
// test another Go version.
func startWebServer(t *testing.T) webServer {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("main.go", []byte(testServer))
	build := exec.Command(cmp.Or(os.Getenv("ECOBPF_TEST_GO"), "go"), "build", "-ldflags=-s -w", "-o", "server", "main.go")
	build.Dir = dir
	build.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"secure.test"}}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pems := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})...)
	w := webServer{plain: freeAddress(t), secure: freeAddress(t)}
	server := exec.Command(filepath.Join(dir, "server"), w.plain, w.secure, write("cert.pem", pems))
	server.Stderr = os.Stderr
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Process.Kill(); server.Wait() })
	w.pid = server.Process.Pid
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if c, err := net.Dial("tcp", w.secure); err == nil {
			c.Close()
			break
		} else if time.Now().After(end) {
			t.Fatal(err)
		}
	}
	exe, err := os.Open(filepath.Join(dir, "server"))
	if err != nil {
		t.Fatal(err)
	}
	defer exe.Close()
	if w.info, err = gohttp.Inspect(exe); err != nil {
		t.Fatal(err)
	}
	return w
}

// open starts a sampler and shows it the server: from then on, its requests are noted.
func (w webServer) open(t *testing.T, cfg Config) *linuxSampler {
	t.Helper()
	cfg.Event, cfg.FreqHz = EventCPUClock, 499
	s, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	for range 20 {
		w.get(t, "first.test", "/student/1")
	}
	if _, err := s.Read(); err != nil {
		t.Fatal(err)
	}
	return s.(*linuxSampler)
}

var (
	h1 = &http.Client{}
	h2 = &http.Client{Transport: &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
)

// get asks for a page and returns the protocol. For secure.test that is HTTP/2.
func (w webServer) get(t *testing.T, host, path string) string {
	t.Helper()
	c, address := h1, "http://"+w.plain
	if host == "secure.test" {
		c, address = h2, "https://"+w.secure
	}
	req, _ := http.NewRequest("GET", address+path, nil)
	req.Host = host
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return res.Proto
}

// A process that has started another program since the last look, or ended, gets no probe.
func TestProbeOtherFile(t *testing.T) {
	var l linuxPlatform
	pid := uint32(os.Getpid())
	id, err := l.file(pid)
	if err != nil {
		t.Fatal(err)
	}
	id.inode++
	if _, probe, err := l.probe(pid, id); err != errOther || probe != nil {
		t.Errorf("%v, %v", probe, err)
	}
	const nobody = 1 << 30 // no pid is that large, so this one has ended
	if _, probe, err := l.probe(nobody, id); err != errOther || probe != nil {
		t.Errorf("a process that has ended: %v, %v", probe, err)
	}
}

// TestPrivilegedRequests runs a real server and checks that the samples know their request.
func TestPrivilegedRequests(t *testing.T) {
	w := startWebServer(t)
	var warnings []string
	s := w.open(t, Config{Requests: true, Warn: func(m string) { warnings = append(warnings, m) }})

	// The kernel can say how long a program takes. That is without the trap that starts it.
	if stats, err := ebpf.EnableStats(unix.BPF_STATS_RUN_TIME); err == nil {
		defer stats.Close()
	}
	const n = 60
	protocol := ""
	for i := range n {
		w.get(t, "college.test", fmt.Sprintf("/student/%d/marks?secret=1", 1000+i))
		w.get(t, "college.test", "/nothing")
		protocol = w.get(t, "secure.test", "/download")
	}
	b, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	if protocol != "HTTP/2.0" || len(warnings) > 1 { // cpu-clock is asked for, so nothing else should warn
		t.Errorf("protocol %s, warnings %q", protocol, warnings)
	}

	logCost(t, s, "on_request")

	names := map[uint32]string{}
	count := map[string]uint64{}
	for _, r := range b.Requests {
		name := r.Method + " " + r.Host + r.Path
		names[r.Tag], count[name] = name, count[name]+r.Count
	}
	weight, total := map[string]float64{}, 0.0
	for _, r := range b.Records {
		if int(r.Sample.TGID) == w.pid {
			weight[names[r.Sample.Tag]] += float64(r.Sample.Weight)
			total += float64(r.Sample.Weight)
		}
		if r.Sample.Step != 0 {
			t.Fatalf("a step without Xray: %+v", r.Sample)
		}
	}
	for name, x := range weight {
		t.Logf("%5.1f%%  %3d requests  %q", 100*x/total, count[name], name)
	}
	const marks, nothing, download = "GET college.test/student/{id}/marks", "GET college.test/nothing", "GET secure.test/download"
	for _, name := range []string{marks, nothing, download} {
		if count[name] != n {
			t.Errorf("%d requests for %q, want %d", count[name], name, n)
		}
	}
	for name := range count {
		if strings.Contains(name, "secret") || strings.Contains(name, "10") {
			t.Errorf("%q says too much", name)
		}
	}
	// 60 times 8 ms are 480 ms of work. The downloads are far more than an empty page.
	if x := weight[marks] / 1e6; x < 380 || x > 620 {
		t.Errorf("%.0f ms of samples for the page that computes, want about 480", x)
	}
	// HTTP/2 sends in helper goroutines. Before Go 1.21, nothing says who started them.
	if w.info.Layout.Parent == 0 {
		t.Logf("%s: helper goroutines have no request", w.info.GoVersion)
		return
	}
	if weight[download] < 3*weight[nothing] {
		t.Errorf("the downloads got %.0f ms, the empty page %.0f ms", weight[download]/1e6, weight[nothing]/1e6)
	}
	if rest := weight[""] / total; rest > 0.15 {
		t.Errorf("%.0f%% of the server's samples have no request", 100*rest)
	}
}

// logCost says how long the kernel's program for a probe takes, without the trap that starts it.
func logCost(t *testing.T, s *linuxSampler, program string) {
	if st, err := s.loaded.Programs[program].Stats(); err == nil && st.RunCount > 0 {
		t.Logf("%s takes %v for each of %d requests", program, st.Runtime/time.Duration(st.RunCount), st.RunCount)
	}
}

// TestPrivilegedXray checks that a sample knows when in its request it was taken. Each page has
// 8 ms of work: on the goroutine that answers, on a helper that it waits for, or on one that
// works after the answer.
func TestPrivilegedXray(t *testing.T) {
	w := startWebServer(t)
	var warnings []string
	s := w.open(t, Config{Xray: true, Warn: func(m string) { warnings = append(warnings, m) }})
	if stats, err := ebpf.EnableStats(unix.BPF_STATS_RUN_TIME); err == nil {
		defer stats.Close()
	}
	const n, work = 60, 60 * 8 // ms of work for each page
	for range n {
		for _, host := range []string{"college.test", "secure.test"} {
			for _, path := range []string{"/student/1", "/helped", "/late"} {
				w.get(t, host, path)
			}
			time.Sleep(12 * time.Millisecond) // what is late has to be done before the next request
		}
	}
	b, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) > 1 { // cpu-clock is asked for, so nothing else should warn
		t.Errorf("warnings %q", warnings)
	}
	logCost(t, s, "on_request")
	logCost(t, s, "on_answer")

	names := map[uint32]string{}
	for _, r := range b.Requests {
		names[r.Tag] = r.Host + r.Path
		if r.Path != "/student/{id}" && r.Count != n {
			t.Errorf("%d requests for %s%s, want %d", r.Count, r.Host, r.Path, n)
		}
	}
	// In ms, by page and by when and where: "own" is the goroutine that answers.
	got := map[string]map[string]float64{}
	steps := map[string]float64{} // of the page that computes itself
	for _, r := range b.Records {
		if int(r.Sample.TGID) != w.pid || r.Sample.Tag == 0 { // 0: before the first request
			continue
		}
		when := "own before"
		switch step := r.Sample.Step; {
		case step == 0:
			t.Errorf("no step: %+v", r.Sample)
		case step.Beside() && step.Answered():
			when = "beside after"
		case step.Beside():
			when = "beside before"
		case step.Answered():
			when = "own after"
		}
		name, ms := names[r.Sample.Tag], float64(r.Sample.Weight)/1e6
		if got[name] == nil {
			got[name] = map[string]float64{}
		}
		got[name][when] += ms
		if strings.HasSuffix(name, "/student/{id}") && when == "own before" {
			_, to := attrib.StepTime(r.Sample.Step.Number())
			steps[to.String()] += ms
		}
	}
	for name, ms := range got {
		t.Logf("ms for %s: %v", name, rounded(ms))
	}
	t.Logf("ms by the time after the start: %v", rounded(steps))
	for _, host := range []string{"college.test", "secure.test"} {
		for path, when := range map[string]string{"/student/{id}": "own before", "/helped": "beside before", "/late": "beside after"} {
			ms := got[host+path]
			if ms[when] < 0.75*work || ms[when] > 1.3*work {
				t.Errorf("%s%s: %.0f ms %s the answer, want about %d", host, path, ms[when], when, work)
			}
			for _, other := range []string{"own before", "own after", "beside before", "beside after"} {
				if other != when && ms[other] > 0.15*work {
					t.Errorf("%s%s: %.0f ms %s the answer, want hardly any", host, path, ms[other], other)
				}
			}
		}
	}
	// 8 ms of even work: 3.2 of them lie between 3.2 and 6.4 ms after the start.
	if share := steps["6.4ms"] / (2 * work); share < 0.27 || share > 0.53 {
		t.Errorf("%.0f%% of the work from 3.2 to 6.4 ms after the start, want about 40%%", 100*share)
	}
	if late := steps["25.6ms"] + steps["51.2ms"]; late > 0.05*2*work {
		t.Errorf("%.0f ms of 8 ms pieces of work come later than 12.8 ms", late)
	}
}

func rounded(m map[string]float64) map[string]int {
	out := map[string]int{}
	for k, v := range m {
		out[k] = int(math.Round(v))
	}
	return out
}

func freeAddress(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}
