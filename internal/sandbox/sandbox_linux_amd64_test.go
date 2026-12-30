package sandbox

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// try is the program in testdata/try, built once. It stands alone (no cgo), like the
// programs the sandbox is for. This test program does not: with -race it needs the C
// library and far more memory than the limits allow.
var try string

func TestMain(m *testing.M) {
	Enter()
	dir, err := os.MkdirTemp("", "sandbox-")
	if err != nil {
		panic(err)
	}
	try = filepath.Join(dir, "try")
	build := exec.Command("go", "build", "-o", try, "./testdata/try")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func command(t *testing.T, ctx context.Context, r Rules, what, arg string) *exec.Cmd {
	t.Helper()
	r.Read = append(r.Read, try)
	if r.CPUSeconds == 0 {
		r.CPUSeconds = 60
	}
	r.MemoryMB, r.FileMB = 512, 1
	cmd, err := Command(ctx, r, try, what, arg)
	if err != nil {
		t.Fatal(err)
	}
	return cmd
}

func TestSandbox(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dir, other := t.TempDir(), t.TempDir()
	secret, mine := filepath.Join(other, "secret"), filepath.Join(dir, "mine")
	for _, f := range []string{secret, mine} {
		if err := os.WriteFile(f, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("API_TOKEN", "secret")

	const denied, fine = "permission denied", "<nil>"
	for _, tc := range []struct {
		what, arg, want string
		err             error
	}{
		{"connect", ln.Addr().String(), "", ErrNetwork},
		{"connect", "192.0.2.1:80", "", ErrNetwork},
		{"look up", "example.com", "", ErrNetwork},
		{"send", "", "", ErrNetwork},
		{"listen", "", denied, nil},
		{"unix", "", denied, nil},
		{"read", mine, fine, nil},
		{"read", secret, denied, nil},
		{"read", "/etc/passwd", denied, nil},
		{"write", filepath.Join(dir, "new"), fine, nil},
		{"write", filepath.Join(other, "new"), denied, nil},
		{"write", secret, denied, nil},
		{"remove", secret, denied, nil},
		{"truncate", secret, denied, nil},
		{"chmod", secret, denied, nil},
		{"run", "/bin/true", denied, nil},
		{"signal", "", denied, nil},
		{"environment", "", "A=b", nil},
	} {
		t.Run(tc.what+" "+filepath.Base(tc.arg), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			out, err := command(t, ctx, Rules{Write: []string{dir}, Env: []string{"A=b"}}, tc.what, tc.arg).CombinedOutput()
			if err = Why(err); err != tc.err || !strings.Contains(string(out), tc.want) {
				t.Errorf("error %v, want %v; it said %q, want %q", err, tc.err, out, tc.want)
			}
		})
	}
	if data, err := os.ReadFile(secret); err != nil || string(data) != "data" {
		t.Errorf("the file outside: %q, %v", data, err)
	}
}

func TestLimits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := command(t, ctx, Rules{}, "spin", "").Run(); err == nil || time.Since(start) > 10*time.Second {
		t.Errorf("a program that never ends: %v after %v", err, time.Since(start))
	}
	if err := Why(command(t, context.Background(), Rules{CPUSeconds: 1}, "spin", "").Run()); err == nil {
		t.Error("a program over its CPU time ended well")
	}
	// The limit is 512 MB, and the kernel lets one last piece go over it. Go says "out of memory"
	// at the end, or it crashes in its garbage collector.
	if out, err := command(t, context.Background(), Rules{}, "eat", "").CombinedOutput(); err == nil || !strings.Contains(string(out), "\n256 MB\n") || strings.Contains(string(out), "\n640 MB\n") {
		t.Errorf("a program that eats memory: %v\n%.300s", err, out)
	}
}

func TestSocketFromOutside(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	socket, err := ln.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	cmd := command(t, context.Background(), Rules{}, "socket", "")
	cmd.ExtraFiles = []*os.File{socket}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	b := make([]byte, 5)
	if _, err := c.Read(b); err != nil || string(b) != "hello" {
		t.Errorf("got %q, %v", b, err)
	}
}
