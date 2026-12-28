package lab

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// onCampus is a made-up On Campus: a check-in changes its attendance pages. say can change an
// answer. A page waits until everybody who should ask for it at the same time has done so.
func onCampus(t *testing.T, say func(path string, checkIns, asked int) string) *Program {
	var mu sync.Mutex
	checkIns, asked, gates := 0, map[string]int{}, map[string]chan struct{}{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.RequestURI()
		mu.Lock()
		if r.Method == http.MethodPost {
			switch {
			case path == "/attendance/checkin" && r.FormValue("course") == course && say("check-in", 0, 0) == "":
				checkIns++
			case path != "/login" || r.FormValue("password") == "wrong":
				w.WriteHeader(http.StatusUnauthorized)
			}
			mu.Unlock()
			return
		}
		if asked[path]%together == 0 {
			gates[path] = make(chan struct{})
		}
		asked[path]++
		if asked[path]%together == 0 {
			close(gates[path])
		}
		gate, n := gates[path], checkIns
		if !strings.HasPrefix(path, "/reports/") && path != "/attendance" {
			n = 0
		}
		answer := say(path, n, asked[path])
		mu.Unlock()
		<-gate
		fmt.Fprint(w, answer)
	}))
	t.Cleanup(srv.Close)
	return &Program{URL: srv.URL, said: &tail{}, done: make(chan struct{})}
}

// The plan's check: a page that shows old data after a check-in is found, and so is one that
// mixes up people who ask at the same time.
func TestAnswers(t *testing.T) {
	plain := func(path string, checkIns, _ int) string {
		if path == "check-in" {
			return ""
		}
		return fmt.Sprintf("%s with %d check-ins", path, checkIns)
	}
	original, err := onCampus(t, plain).Answers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	const report = "/reports/college"
	for name, tc := range map[string]struct {
		say           func(path string, checkIns, asked int) string // for the report, or "" for the usual
		differs, want string
	}{
		"the same": {say: func(string, int, int) string { return "" }},
		"old": {want: "after a check-in, " + report + " still shows the old data",
			say: func(path string, _, _ int) string { return plain(path, 0, 0) }},
		"half old": {want: "after a check-in, it answers " + report + " differently from the original",
			say: func(path string, n, _ int) string { return plain(path, 0, 0) + strings.Repeat(", or more", n) }},
		"other words": {differs: report,
			say: func(path string, n, _ int) string { return "NEW " + plain(path, n, 0) }},
		"other words, and old": {want: "still shows the old data",
			say: func(path string, _, _ int) string { return "NEW " + plain(path, 0, 0) }},
		"mixed up": {want: "it gives different answers for " + report + " when several people ask at the same time",
			say: func(path string, n, asked int) string { return plain(path, n, 0) + strings.Repeat("!", asked%together) }},
	} {
		patched, err := onCampus(t, func(path string, n, asked int) string {
			if path == report {
				if s := tc.say(path, n, asked); s != "" {
					return s
				}
			}
			return plain(path, n, asked)
		}).Answers(context.Background())
		var differs string
		if err == nil {
			differs, err = original.against(patched)
		}
		if differs != tc.differs || (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: differs on %q, %v; want %q, %q", name, differs, err, tc.differs, tc.want)
		}
	}

	_, err = onCampus(t, func(path string, n, asked int) string {
		if path == "check-in" {
			return "no"
		}
		return plain(path, n, asked)
	}).Answers(context.Background())
	if err == nil || err.Error() != "a student can't check in" {
		t.Errorf("no check-in: %v", err)
	}
}

func TestCrash(t *testing.T) {
	const request = "2026/12/26 http: panic serving 127.0.0.1:4: runtime error: index out of range [12]\ngoroutine 34 [running]:\nnet/http.f()\n\t/go/net/http/server.go:19 +0x1\nx/demo/app/search.rankNaive(0x1)\n\t/tmp/a/demo/app/search/rank_naive.go:31 +0x2\n"
	const program = "fatal error: concurrent map writes\n\ngoroutine 9 [running]:\nx/demo/app/search.rankNaive(0x1)\n\t/tmp/a/demo/app/search/rank_naive.go:15 +0x2\n"
	for said, want := range map[string]string{
		request:           "panic serving 127.0.0.1:4: runtime error: index out of range [12]\n/tmp/a/demo/app/search/rank_naive.go:31 +0x2",
		request + program: "fatal error: concurrent map writes\n/tmp/a/demo/app/search/rank_naive.go:15 +0x2",
		"listening\n":     "",
	} {
		if got := crash(said); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}

	// The end of what it says, but of a crash the start.
	var end tail
	long := strings.Repeat("goroutine 1 [running]:\n", 1000)
	fmt.Fprint(&end, long, "the end\n")
	if s := end.String(); len(s) > 4096 || !strings.HasSuffix(s, "the end") {
		t.Errorf("kept %d characters: ...%s", len(s), s[len(s)-20:])
	}
	for _, s := range []string{"fatal err", "or: concurrent map writes\n", long, "the end\n"} {
		fmt.Fprint(&end, s)
	}
	if s := end.String(); len(s) > 4096 || !strings.HasPrefix(s, "fatal error: concurrent map writes\ngoroutine 1") {
		t.Errorf("kept %d characters of the crash: %.60s", len(s), s)
	}
}
