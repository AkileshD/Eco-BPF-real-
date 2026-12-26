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

	"github.com/AkileshD/Eco-BPF-real-/internal/gohttp"
)

// testServer has a page that computes, one that sends a lot, and one that does nothing.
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
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {})
	go http.ListenAndServe(os.Args[1], nil)
	panic(http.ListenAndServeTLS(os.Args[2], os.Args[3], os.Args[3], nil))
}
`

// TestPrivilegedRequests runs a real server and checks that the samples know their request.
// $ECOBPF_TEST_GO is the go command to build that server with, to test another Go version.
func TestPrivilegedRequests(t *testing.T) {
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
	plain, secure := freeAddress(t), freeAddress(t)
	server := exec.Command(filepath.Join(dir, "server"), plain, secure, write("cert.pem", pems))
	server.Stderr = os.Stderr
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { server.Process.Kill(); server.Wait() }()

	var warnings []string
	s, err := Open(Config{Event: EventCPUClock, FreqHz: 499, Requests: true, Warn: func(m string) { warnings = append(warnings, m) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	h1 := &http.Client{}
	h2 := &http.Client{Transport: &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	get := func(c *http.Client, address, host, path string) (protocol string) {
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
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if c, err := net.Dial("tcp", secure); err == nil {
			c.Close()
			break
		} else if time.Now().After(end) {
			t.Fatal(err)
		}
	}
	// The first samples show that there is a server. From then on, requests are noted.
	for range 20 {
		get(h1, "http://"+plain, "first.test", "/student/1")
	}
	if _, err := s.Read(); err != nil {
		t.Fatal(err)
	}

	// The kernel can say how long a program takes. That is without the trap that starts it.
	if stats, err := ebpf.EnableStats(unix.BPF_STATS_RUN_TIME); err == nil {
		defer stats.Close()
	}
	const n = 60
	protocol := ""
	for i := range n {
		get(h1, "http://"+plain, "college.test", fmt.Sprintf("/student/%d/marks?secret=1", 1000+i))
		get(h1, "http://"+plain, "college.test", "/nothing")
		protocol = get(h2, "https://"+secure, "secure.test", "/download")
	}
	b, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	if protocol != "HTTP/2.0" || len(warnings) > 1 { // cpu-clock is asked for, so nothing else should warn
		t.Errorf("protocol %s, warnings %q", protocol, warnings)
	}

	if st, err := s.(*linuxSampler).loaded.Programs["on_request"].Stats(); err == nil && st.RunCount > 0 {
		t.Logf("on_request takes %v for each of %d requests", st.Runtime/time.Duration(st.RunCount), st.RunCount)
	}

	names := map[uint32]string{}
	count := map[string]uint64{}
	for _, r := range b.Requests {
		name := r.Method + " " + r.Host + r.Path
		names[r.Tag], count[name] = name, count[name]+r.Count
	}
	weight, total := map[string]float64{}, 0.0
	for _, r := range b.Records {
		if int(r.Sample.TGID) == server.Process.Pid {
			weight[names[r.Sample.Tag]] += float64(r.Sample.Weight)
			total += float64(r.Sample.Weight)
		}
	}
	for name, w := range weight {
		t.Logf("%5.1f%%  %3d requests  %q", 100*w/total, count[name], name)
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
	if w := weight[marks] / 1e6; w < 380 || w > 620 {
		t.Errorf("%.0f ms of samples for the page that computes, want about 480", w)
	}
	// HTTP/2 sends in helper goroutines. Before Go 1.21, nothing says who started them.
	exe, err := os.Open(filepath.Join(dir, "server"))
	if err != nil {
		t.Fatal(err)
	}
	defer exe.Close()
	if info, err := gohttp.Inspect(exe); err != nil || info.Layout.Parent == 0 {
		t.Logf("%s: helper goroutines have no request (%v)", info.GoVersion, err)
		return
	}
	if weight[download] < 3*weight[nothing] {
		t.Errorf("the downloads got %.0f ms, the empty page %.0f ms", weight[download]/1e6, weight[nothing]/1e6)
	}
	if rest := weight[""] / total; rest > 0.15 {
		t.Errorf("%.0f%% of the server's samples have no request", 100*rest)
	}
}

func freeAddress(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}
