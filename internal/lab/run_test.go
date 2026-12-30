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

// onCampus is a made-up On Campus: a check-in and a roll call change its attendance pages. say is
// its answer, after so many changes, to a person who asks for this page for the nth time; "" is
// an error. A page waits until everybody who should ask for it at the same time has done so.
func onCampus(t *testing.T, say func(user, path string, changed, nth int) string) *Program {
	var mu sync.Mutex
	changed, asked, gates := 0, map[string]int{}, map[string]chan struct{}{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, user := r.URL.RequestURI(), ""
		if c, err := r.Cookie("user"); err == nil {
			user = c.Value
		}
		mu.Lock()
		if r.Method == http.MethodPost {
			defer mu.Unlock()
			said := say(user, path, changed+1, 1)
			switch {
			case path == "/login" && r.FormValue("password") != "wrong":
				http.SetCookie(w, &http.Cookie{Name: "user", Value: r.FormValue("username")})
			case said != "" && (path == "/attendance/checkin" && user == "s0001" && r.FormValue("course") == course ||
				path == "/attendance/"+course && user == "teacher" && r.ParseForm() == nil && len(r.PostForm["present"]) > 100):
				changed++
				fmt.Fprint(w, said)
			default:
				w.WriteHeader(http.StatusUnauthorized)
			}
			return
		}
		key := user + path
		if asked[key]%together == 0 {
			gates[key] = make(chan struct{})
		}
		asked[key]++
		if asked[key]%together == 0 {
			close(gates[key])
		}
		gate, answer := gates[key], say(user, path, changed, asked[key])
		mu.Unlock()
		<-gate
		fmt.Fprint(w, answer)
	}))
	t.Cleanup(srv.Close)
	return &Program{URL: srv.URL, said: &tail{}, done: make(chan struct{})}
}

// The plan's check: a page that shows old data after a change is found, and so is one that
// mixes up people.
func TestAnswers(t *testing.T) {
	plain := func(user, path string, changed, _ int) string {
		if path != "/attendance" && !strings.HasPrefix(path, "/attendance/") && !strings.HasPrefix(path, "/reports/") {
			changed = 0
		}
		return fmt.Sprintf("%s for %s, %d changes", path, user, changed)
	}
	original, err := onCampus(t, plain).Answers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	const report, own, roll, search = "/reports/college", "/attendance", "/attendance/" + course, "/search?q=quiz"
	for name, tc := range map[string]struct {
		path          string                                   // where it is different
		say           func(user string, changed, n int) string // and what it says there
		differs, want string
	}{
		"the same": {},
		"old": {path: report, want: "after a check-in, " + report + " still shows the old data",
			say: func(user string, _, _ int) string { return plain(user, report, 0, 0) }},
		"old after a roll call": {path: report, want: "after a roll call, " + report + " still shows the old data",
			say: func(user string, changed, _ int) string { return plain(user, report, min(changed, 1), 0) }},
		"half old": {path: report, want: "after a check-in, it answers " + report + " differently from the original",
			say: func(user string, changed, _ int) string {
				return plain(user, report, 0, 0) + strings.Repeat("!", changed)
			}},
		"other words": {path: report, differs: report,
			say: func(user string, changed, _ int) string { return "NEW " + plain(user, report, changed, 0) }},
		"other words, and old": {path: report, want: "after a check-in, " + report + " still shows the old data",
			say: func(user string, _, _ int) string { return "NEW " + plain(user, report, 0, 0) }},
		"changes without a change": {path: search, want: "after a check-in, it answers " + search + " differently from the original",
			say: func(user string, changed, _ int) string {
				return plain(user, search, 0, 0) + strings.Repeat("!", changed)
			}},
		"mixed up": {path: report, want: "it gives different answers for " + report + " when several people ask at the same time",
			say: func(user string, changed, n int) string {
				return plain(user, report, changed, 0) + strings.Repeat("!", n%together)
			}},
		"somebody else's from the last time": {path: own, want: "after a second look, it answers " + own + " differently from the original",
			say: func(user string, changed, n int) string {
				if n > together {
					return "[" + user + "] " + plain("s0001", own, changed, 0)
				}
				return plain(user, own, changed, 0)
			}},
		"somebody else's": {path: own, want: "it shows s0001 and s0005 the same " + own,
			say: func(_ string, changed, _ int) string { return plain("s0001", own, changed, 0) }},
		"somebody else's, later": {path: own, want: "it shows s0001 and s0005 the same " + own,
			say: func(user string, changed, _ int) string {
				if changed > 0 {
					user = "s0001"
				}
				return plain(user, own, min(changed, 1), 0)
			}},
		"no check-in": {path: "/attendance/checkin", want: "a check-in does not work: status 401",
			say: func(string, int, int) string { return "" }},
	} {
		patched, err := onCampus(t, func(user, path string, changed, n int) string {
			if path == tc.path {
				return tc.say(user, changed, n)
			}
			return plain(user, path, changed, n)
		}).Answers(context.Background())
		var differs string
		if err == nil {
			differs, err = original.against(patched)
		}
		if differs != tc.differs || (err == nil) != (tc.want == "") || err != nil && err.Error() != tc.want {
			t.Errorf("%s: differs on %q, %v; want %q, %q", name, differs, err, tc.differs, tc.want)
		}
	}

	// A roll call that says something else than before, although all pages are right.
	patched, err := onCampus(t, func(user, path string, changed, n int) string {
		if path == roll && n == 1 && user == "teacher" && changed == 2 {
			return "saved: 12 of 11 present"
		}
		return plain(user, path, changed, n)
	}).Answers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if differs, err := original.against(patched); differs != roll || err != nil {
		t.Errorf("another answer to the roll call: %q, %v", differs, err)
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
