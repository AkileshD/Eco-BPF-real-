package load

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeApp mimics On Campus's routes closely enough for the load generator: cookie
// sessions, a 303 after login and check-in, and a redirect to /login without a session.
type fakeApp struct {
	mu       sync.Mutex
	sessions map[string]string // cookie → username
	hits     map[string]int    // route → requests
	logins   map[string]int    // username → logins
	queries  map[string]bool
	checked  map[string]bool // username/course checked in
	reports  map[string]int  // path → requests
	dropAll  atomic.Bool     // forget every session on the next request
}

func newFakeApp() *fakeApp {
	return &fakeApp{sessions: map[string]string{}, hits: map[string]int{}, logins: map[string]int{},
		queries: map[string]bool{}, checked: map[string]bool{}, reports: map[string]int{}}
}

func (f *fakeApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dropAll.Swap(false) {
		f.sessions = map[string]string{}
	}
	route := r.Method + " " + r.URL.Path
	if strings.HasPrefix(r.URL.Path, "/reports/") {
		route = "GET /reports"
		f.reports[r.URL.Path]++
	}
	f.hits[route]++
	if route == "POST /login" {
		u, pw := r.FormValue("username"), r.FormValue("password")
		if (u == "teacher" && pw == "teacher") || (strings.HasPrefix(u, "s") && pw == "student") {
			tok := fmt.Sprintf("t%d", len(f.sessions)+1)
			f.sessions[tok] = u
			f.logins[u]++
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: tok, Path: "/"})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	c, err := r.Cookie("sid")
	who := ""
	if err == nil {
		who = f.sessions[c.Value]
	}
	if who == "" {
		http.Redirect(w, r, "/login?next=x", http.StatusSeeOther)
		return
	}
	switch route {
	case "GET /":
		fmt.Fprint(w, "notice board")
	case "GET /search":
		f.queries[r.URL.Query().Get("q")] = true
		fmt.Fprint(w, "results")
	case "GET /attendance":
		for _, id := range []string{"3", "7"} {
			fmt.Fprintf(w, `<tr data-course="%s">`, id)
		}
	case "POST /attendance/checkin":
		f.checked[who+"/"+r.FormValue("course")] = true
		http.Redirect(w, r, "/attendance?flash=ok", http.StatusSeeOther)
	case "GET /reports":
		if who != "teacher" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		fmt.Fprint(w, "report")
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func stat(st Stats, a Action) ActionStats {
	for _, s := range st.Actions {
		if s.Action == a {
			return s
		}
	}
	return ActionStats{}
}

func TestLoadAgainstFakeApp(t *testing.T) {
	app := newFakeApp()
	ts := httptest.NewServer(app)
	defer ts.Close()
	r, err := Start(context.Background(), Config{BaseURL: ts.URL + "/", Users: 3, Students: 50, ReportScope: ScopeCourse, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for r.Stats().Requests < 300 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	r.Stop()
	st := r.Stats()
	if st.Requests < 300 {
		t.Fatalf("only %d requests", st.Requests)
	}
	if st.Errors != 0 {
		for _, a := range st.Actions {
			t.Logf("%s: %d errors, last %q", a.Action, a.Errors, a.LastError)
		}
		t.Fatalf("%d errors", st.Errors)
	}
	for _, a := range Actions {
		s := stat(st, a)
		if s.Requests == 0 || s.Mean <= 0 || s.Max < s.Mean || s.P95 > s.Max {
			t.Errorf("%s: %+v", a, s)
		}
	}
	// The default mix (2:1:5:3:1) shows in the counts; logins include the first one per user.
	if s, l := stat(st, Search).Requests, stat(st, Login).Requests; s < 2*l {
		t.Errorf("search %d vs login %d: mix not applied", s, l)
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if len(app.logins) < 2 || app.logins["teacher"] == 0 {
		t.Errorf("logins %v: want several students and the teacher", app.logins)
	}
	for u := range app.logins {
		if u != "teacher" && (u < "s0001" || u > "s0050") {
			t.Errorf("user %s outside -students 50", u)
		}
	}
	// Check-ins never run dry: 3 users × 2 courses would stop at 6 if only unmarked
	// courses were picked.
	if len(app.queries) < 5 || app.hits["POST /attendance/checkin"] <= 6 || app.hits["GET /"] == 0 {
		t.Errorf("queries %d, check-ins %d", len(app.queries), app.hits["POST /attendance/checkin"])
	}
	for p := range app.reports {
		if !strings.HasPrefix(p, "/reports/course/") {
			t.Errorf("course scope asked for %s", p)
		}
	}
	if st.Elapsed <= 0 || st.AvgPerSec <= 0 {
		t.Errorf("rates %+v", st)
	}
}

// A lost session (reseed or restart) counts one error and the user logs in again.
func TestLoadLogsInAgain(t *testing.T) {
	app := newFakeApp()
	ts := httptest.NewServer(app)
	defer ts.Close()
	r, err := Start(context.Background(), Config{BaseURL: ts.URL, Users: 1, Mix: Mix{Search: 1}})
	if err != nil {
		t.Fatal(err)
	}
	for stat(r.Stats(), Search).Requests < 5 {
		time.Sleep(time.Millisecond)
	}
	app.dropAll.Store(true)
	for stat(r.Stats(), Login).Requests < 2 {
		time.Sleep(time.Millisecond)
	}
	r.Stop()
	if s := stat(r.Stats(), Search); s.Errors == 0 || !strings.Contains(s.LastError, "session gone") {
		t.Errorf("search stats %+v", s)
	}
}

// -rate caps the total request rate.
func TestLoadRate(t *testing.T) {
	ts := httptest.NewServer(newFakeApp())
	defer ts.Close()
	r, err := Start(context.Background(), Config{BaseURL: ts.URL, Users: 4, Rate: 50})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(600 * time.Millisecond)
	r.Stop()
	if n := r.Stats().Requests; n < 10 || n > 45 {
		t.Errorf("%d requests in 0.6 s at 50/s", n)
	}
}

// A down app gives errors, not a hang, and Stop still returns.
func TestLoadAppDown(t *testing.T) {
	ts := httptest.NewServer(newFakeApp())
	url := ts.URL
	ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	r, err := Start(ctx, Config{BaseURL: url, Users: 2})
	if err != nil {
		t.Fatal(err)
	}
	<-r.Done()
	r.Stop()
	if st := r.Stats(); st.Errors == 0 || st.Errors != st.Requests {
		t.Errorf("down app: %d requests, %d errors", st.Requests, st.Errors)
	}
}

func TestConfigAndMix(t *testing.T) {
	if _, err := Start(context.Background(), Config{}); err == nil {
		t.Error("no base URL accepted")
	}
	if _, err := Start(context.Background(), Config{BaseURL: "http://x", ReportScope: "school"}); err == nil {
		t.Error("bad scope accepted")
	}
	if _, err := Start(context.Background(), Config{BaseURL: "://bad"}); err == nil {
		t.Error("bad URL accepted")
	}
	c, err := Config{BaseURL: "http://x", Rate: -1}.withDefaults()
	if err != nil || c.Users != DefaultUsers || c.Mix != DefaultMix || c.Students != DefaultStudents || c.ReportScope != ScopeCollege || c.Rate != 0 || c.Client == nil {
		t.Errorf("defaults %+v %v", c, err)
	}

	m, err := ParseMix(" login=2, search=0,report=7 ,")
	if err != nil || m != (Mix{Login: 2, Report: 7}) {
		t.Errorf("ParseMix = %+v %v", m, err)
	}
	if m.String() != "notices=0,login=2,search=0,attendance=0,report=7" {
		t.Errorf("String = %s", m)
	}
	if back, _ := ParseMix(DefaultMix.String()); back != DefaultMix {
		t.Error("round trip")
	}
	for _, bad := range []string{"login", "login=x", "login=-1", "dance=1", "", "search=0"} {
		if _, err := ParseMix(bad); err == nil {
			t.Errorf("ParseMix(%q) accepted", bad)
		}
	}
	if (Mix{}).Weight("dance") != 0 {
		t.Error("unknown weight")
	}
	u := newUser(c, 0)
	if err := u.do(context.Background(), "dance"); err == nil {
		t.Error("unknown action")
	}
}

func TestStatsMath(t *testing.T) {
	now := time.Unix(1000, 0)
	rec := newRecorder(func() time.Time { return now })
	for i := 0; i < 10; i++ { // 10 searches a second for 7 seconds
		for j := 0; j < 10; j++ {
			rec.add(Search, time.Duration(1+j)*time.Millisecond, nil)
		}
		now = now.Add(time.Second)
		if i == 6 {
			break
		}
	}
	rec.add(Login, 50*time.Millisecond, errors.New("boom"))
	st := rec.snapshot()
	s := stat(st, Search)
	if s.Requests != 70 || s.Mean != 5500*time.Microsecond || s.Max != 10*time.Millisecond {
		t.Errorf("search %+v", s)
	}
	if s.ReqPerSec != 10 {
		t.Errorf("rate %v, want 10/s over the last 5 whole seconds", s.ReqPerSec)
	}
	if s.P95 < 9*time.Millisecond || s.P95 > 10*time.Millisecond {
		t.Errorf("p95 %v", s.P95)
	}
	if l := stat(st, Login); l.Errors != 1 || l.LastError != "boom" || st.Errors != 1 || st.Requests != 71 {
		t.Errorf("login %+v", l)
	}
	if bucketOf(0) != 0 || bucketOf(time.Hour) != histBuckets-1 || percentile(make([]uint64, 3), 0, 0.95) != bucketTop(0) {
		t.Error("bucket edges")
	}
	if percentile([]uint64{0, 0}, 5, 0.95) != bucketTop(1) {
		t.Error("percentile past the end")
	}
}
