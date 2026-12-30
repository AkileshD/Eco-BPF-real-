package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRunFlagsAndDB(t *testing.T) {
	var errOut bytes.Buffer
	if code := run(context.Background(), []string{"-nope"}, &errOut); code != 2 {
		t.Errorf("bad flag: exit %d", code)
	}
	if code := run(context.Background(), []string{"-students", "0"}, &errOut); code != 2 {
		t.Errorf("-students 0: exit %d", code)
	}
	errOut.Reset()
	if code := run(context.Background(), []string{"-versions", "search=fast"}, &errOut); code != 2 || !strings.Contains(errOut.String(), `search has no version "fast"`) {
		t.Errorf("-versions search=fast: exit %d, %s", code, errOut.String())
	}
	// A -db file that is not ours is refused, and left as it was.
	foreign := filepath.Join(t.TempDir(), "thesis.txt")
	os.WriteFile(foreign, []byte("keep me"), 0o644)
	errOut.Reset()
	if code := run(context.Background(), []string{"-db", foreign}, &errOut); code != 1 || !strings.Contains(errOut.String(), "not an On Campus database") {
		t.Errorf("foreign db: exit %d, %s", code, errOut.String())
	}
	if b, _ := os.ReadFile(foreign); string(b) != "keep me" {
		t.Error("foreign file changed")
	}
	// A bad listen address fails after seeding.
	errOut.Reset()
	if code := run(context.Background(), []string{"-addr", "256.0.0.1:bad"}, &errOut); code != 1 || !strings.Contains(errOut.String(), "seeded 500 students") {
		t.Errorf("bad addr: exit %d, %s", code, errOut.String())
	}
}

// syncBuf is a bytes.Buffer safe for the server goroutine and the test to share.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// The listen-and-serve path (M1: main was 57% covered): run seeds, serves real
// requests on a free port, and returns 0 after a graceful shutdown when ctx ends.
func TestRunServesAndShutsDown(t *testing.T) {
	db := filepath.Join(t.TempDir(), "oncampus.db") // the -db branch; the default temp file is covered above
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out syncBuf
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"-addr", "127.0.0.1:0", "-students", "20", "-db", db, "-versions", "search=cached"}, &out)
	}()

	addrRE := regexp.MustCompile(`listening on (http://\S+) \(pid \d+\)`)
	var base string
	deadline := time.Now().Add(30 * time.Second)
	for base == "" {
		if m := addrRE.FindStringSubmatch(out.String()); m != nil {
			base = m[1]
		} else if time.Now().After(deadline) {
			t.Fatalf("no listening line:\n%s", out.String())
		} else {
			select {
			case code := <-done:
				t.Fatalf("run exited %d before serving:\n%s", code, out.String())
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	for path, want := range map[string]int{"/login": 200, "/static/style.css": 200, "/staff-room/status.json": 200, "/nope": 404} {
		res, err := http.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("GET %s = %d, want %d", path, res.StatusCode, want)
		}
	}
	if st, err := http.Get(base + "/staff-room/status.json"); err != nil {
		t.Error(err)
	} else {
		body, _ := io.ReadAll(st.Body)
		st.Body.Close()
		if !strings.Contains(string(body), "search.rankCached") {
			t.Errorf("-versions search=cached, but the status is\n%s", body)
		}
	}
	if !strings.Contains(out.String(), "seeded 20 students") {
		t.Errorf("seed line missing:\n%s", out.String())
	}
	if _, err := os.Stat(db); err != nil {
		t.Errorf("-db file: %v", err)
	}

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit %d after shutdown:\n%s", code, out.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not return after ctx was cancelled")
	}
	if _, err := http.Get(base + "/login"); err == nil {
		t.Error("still serving after shutdown")
	}
}

// Without -db, the database goes in a new temp dir; a broken TMPDIR fails cleanly.
func TestRunNoTempDir(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	var errOut bytes.Buffer
	if code := run(context.Background(), []string{"-students", "5"}, &errOut); code != 1 || !strings.Contains(errOut.String(), "missing") {
		t.Errorf("exit %d, %s", code, errOut.String())
	}
}
