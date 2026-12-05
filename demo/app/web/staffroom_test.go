package web

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/search"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/store"
	"github.com/AkileshD/Eco-BPF-real-/demo/loadgen/load"
	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

func adminClient(t *testing.T, opts Options) (*client, *Server) {
	t.Helper()
	ts, _, srv := newTestServerWith(t, NewRegistry(), opts)
	c := newClient(t, ts)
	c.login(store.AdminUser, store.AdminPassword)
	return c, srv
}

// waitFor polls cond for up to 15 s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

var staffPaths = []struct{ method, path string }{
	{"GET", "/staff-room"}, {"GET", "/staff-room/live?part=traffic"},
	{"POST", "/staff-room/variant"}, {"POST", "/staff-room/knobs"}, {"POST", "/staff-room/traffic"},
	{"POST", "/staff-room/reseed"}, {"POST", "/staff-room/compare"}, {"POST", "/staff-room/compare/cancel"},
}

// Only the admin gets in: logged-out visitors go to the login page, students and
// teachers get 403, on every Staff Room route.
func TestStaffRoomAccess(t *testing.T) {
	ts, _ := newTestServer(t)
	anon := newClient(t, ts)
	student := newClient(t, ts)
	student.login(store.StudentUser(1), store.StudentPassword)
	teacher := newClient(t, ts)
	teacher.login(store.TeacherUser, store.TeacherPassword)
	admin := newClient(t, ts)
	admin.login(store.AdminUser, store.AdminPassword)
	for _, p := range staffPaths {
		if code, loc, _ := anon.do(p.method, p.path, url.Values{}); code != http.StatusSeeOther || !strings.HasPrefix(loc, "/login?next=") {
			t.Errorf("anonymous %s %s: %d → %q", p.method, p.path, code, loc)
		}
		for name, c := range map[string]*client{"student": student, "teacher": teacher} {
			if code, _, body := c.do(p.method, p.path, url.Values{}); code != http.StatusForbidden || !strings.Contains(body, "administrator only") {
				t.Errorf("%s %s %s: %d, want 403", name, p.method, p.path, code)
			}
		}
	}
	code, _, body := admin.get("/staff-room")
	if code != 200 {
		t.Fatalf("admin: %d", code)
	}
	mustContain(t, "staff room", body, "Staff Room", `id="variants"`, `id="knobs"`, `id="traffic"`, `id="data"`, `id="compare"`,
		"search.rankNaive", "search.rankOptimized", "search.rankCached", "report.buildRowByRow", "report.buildBatched",
		"func rankCached(c *Corpus", "func buildBatched(db *sql.DB", // the embedded source, escaped as text
		"EcoBPF not configured", "Search ranking: Naive vs Optimized", "Report builder: Row-by-row vs Batched")

	// The crest script is on every page; the footer link only for the admin.
	_, _, home := admin.get("/")
	mustContain(t, "admin home", home, `location.href = "/staff-room"`, `<a href="/staff-room">Staff Room</a>`)
	_, _, shome := student.get("/")
	if strings.Contains(shome, `<a href="/staff-room">`) || !strings.Contains(shome, `".masthead .crest"`) {
		t.Error("student footer shows the Staff Room link, or the crest script is missing")
	}
}

func TestStaffRoomVariantSwap(t *testing.T) {
	c, srv := adminClient(t, Options{})
	code, loc, _ := c.post("/staff-room/variant", url.Values{"slot": {"search"}, "variant": {"cached"}})
	if code != http.StatusSeeOther || !strings.HasPrefix(loc, "/staff-room?flash=") || !strings.HasSuffix(loc, "#variants") || srv.reg.Search.Active().Name != "cached" {
		t.Fatalf("swap: %d %q, active %s", code, loc, srv.reg.Search.Active().Name)
	}
	_, _, page := c.get(loc)
	if !strings.Contains(page, `value="cached" checked`) || !strings.Contains(page, `class="flash">Search ranking: Cached is active from the next request (search.rankCached).`) {
		t.Error("page does not show cached as active, or the flash message is missing")
	}
	// Searching with the new variant gives the same page as Naive.
	_, _, cached := c.get("/search?q=binary+trees")
	srv.reg.Search.Set("naive")
	_, _, naive := c.get("/search?q=binary+trees")
	if cached != naive {
		t.Error("cached search page differs from naive")
	}
	for _, f := range []url.Values{{"slot": {"nope"}, "variant": {"x"}}, {"slot": {"report"}, "variant": {"nope"}}} {
		if code, _, _ := c.post("/staff-room/variant", f); code != http.StatusBadRequest {
			t.Errorf("%v: %d", f, code)
		}
	}
}

func TestStaffRoomKnobs(t *testing.T) {
	c, srv := adminClient(t, Options{})
	code, loc, _ := c.post("/staff-room/knobs", url.Values{"cost": {"8"}, "limit": {"3"}, "scope": {"course"}})
	if code != http.StatusSeeOther || !strings.Contains(loc, "bcrypt+cost+8") {
		t.Fatalf("knobs: %d %q", code, loc)
	}
	var hash string
	srv.db.QueryRow(`SELECT pw_hash FROM users WHERE username = ?`, store.StudentUser(1)).Scan(&hash)
	if cost, err := bcrypt.Cost([]byte(hash)); err != nil || cost != 8 || srv.cost.Load() != 8 {
		t.Errorf("stored cost %d (%v)", cost, err)
	}
	st := newClientURL(t, c.base)
	st.login(store.StudentUser(1), store.StudentPassword) // the demo login still works
	_, _, body := st.get("/search?q=binary+trees")
	if n := strings.Count(body, `<li>`); n != 3 {
		t.Errorf("%d results, want 3", n)
	}
	if !srv.courseOnly.Load() || srv.loadConfig(defaultTraffic()).ReportScope != "course" {
		t.Error("report scope knob")
	}
	if _, loc, _ := c.post("/staff-room/knobs", url.Values{"cost": {"8"}, "limit": {"3"}, "scope": {"course"}}); !strings.Contains(loc, "unchanged") {
		t.Errorf("no change: %q", loc)
	}
	for _, f := range []url.Values{{"cost": {"7"}, "limit": {"3"}, "scope": {"course"}}, {"cost": {"8"}, "limit": {"0"}, "scope": {"course"}}, {"cost": {"8"}, "limit": {"3"}, "scope": {"x"}}} {
		if code, _, _ := c.post("/staff-room/knobs", f); code != http.StatusBadRequest {
			t.Errorf("%v: %d", f, code)
		}
	}
}

func TestStaffRoomTraffic(t *testing.T) {
	c, srv := adminClient(t, Options{})
	_, _, live := c.get("/staff-room/live?part=traffic")
	mustContain(t, "stopped", live, "Traffic is stopped", `http-equiv="refresh"`)
	form := url.Values{"users": {"2"}, "login": {"0"}, "search": {"3"}, "attendance": {"1"}, "report": {"0"}, "rate": {"0"}, "action": {"start"}}
	if code, loc, _ := c.post("/staff-room/traffic", form); code != http.StatusSeeOther || !strings.Contains(loc, "Traffic+running") {
		t.Fatalf("start: %d %q", code, loc)
	}
	waitFor(t, "searches from the built-in load", func() bool { return srv.searched.Load() > 20 })
	_, _, live = c.get("/staff-room/live?part=traffic")
	mustContain(t, "running", live, "req/s</strong> now", "<td>search</td>", "<td>attendance</td>")
	if _, _, page := c.get("/staff-room"); !strings.Contains(page, `value="stop">Stop`) {
		t.Error("no Stop button while running")
	}
	if code, loc, _ := c.post("/staff-room/traffic", url.Values{"action": {"stop"}}); code != http.StatusSeeOther || !strings.Contains(loc, "stopped") {
		t.Errorf("stop: %d %q", code, loc)
	}
	srv.staff.mu.Lock()
	running := srv.staff.runner != nil
	srv.staff.mu.Unlock()
	if running {
		t.Error("still running after stop")
	}
	// Saving settings without starting.
	form.Set("action", "save")
	if _, loc, _ := c.post("/staff-room/traffic", form); !strings.Contains(loc, "settings+saved") {
		t.Errorf("save: %q", loc)
	}
	for _, bad := range []map[string]string{{"users": "0"}, {"users": "65"}, {"rate": "-1"}, {"search": "x"}, {"search": "0", "attendance": "0"}} {
		f := url.Values{}
		for k, v := range form {
			f[k] = v
		}
		for k, v := range bad {
			f.Set(k, v)
		}
		if code, _, _ := c.post("/staff-room/traffic", f); code != http.StatusBadRequest {
			t.Errorf("%v: %d", bad, code)
		}
	}
}

func TestStaffRoomReseed(t *testing.T) {
	// A small size keeps the test about the reseed flow: seeding 500 students (48,000
	// attendance rows) takes ~5 s under -race on an M-series Mac, too close to
	// waitFor's 15 s on a busy 3-CPU CI runner.
	dataSizes = []int{60, 5000, 50000}
	defer func() { dataSizes = []int{500, 5000, 50000} }()
	c, srv := adminClient(t, Options{})
	old := srv.corpus.Load()
	if code, _, _ := c.post("/staff-room/reseed", url.Values{"students": {"123"}}); code != http.StatusBadRequest {
		t.Errorf("odd size: %d", code)
	}
	if code, loc, _ := c.post("/staff-room/reseed", url.Values{"students": {"60"}}); code != http.StatusSeeOther || !strings.Contains(loc, "Reseeding") {
		t.Fatalf("reseed: %d %q", code, loc)
	}
	waitFor(t, "the reseed", func() bool {
		srv.staff.mu.Lock()
		defer srv.staff.mu.Unlock()
		return srv.staff.busy == ""
	})
	var n int
	srv.db.QueryRow(`SELECT COUNT(*) FROM students`).Scan(&n)
	if n != 60 || srv.students.Load() != 60 || srv.corpus.Load() == old {
		t.Errorf("after reseed: %d students, counter %d, corpus replaced %v", n, srv.students.Load(), srv.corpus.Load() != old)
	}
	_, _, live := c.get("/staff-room/live?part=data")
	mustContain(t, "data frame", live, "holds 60 students", "last reseed took")
	_, _, login := c.get("/login")
	mustContain(t, "login page accounts", login, "s0060")
	// The admin stays logged in; a student session for a student that still exists stays too.
	if code, _, _ := c.get("/staff-room"); code != 200 {
		t.Errorf("admin logged out by the reseed: %d", code)
	}
}

// While a reseed holds the data, other pages answer 503 and the Staff Room still works.
func TestReseedGate(t *testing.T) {
	c, srv := adminClient(t, Options{})
	srv.reseeding.Store(true)
	defer srv.reseeding.Store(false)
	if code, _, body := c.get("/"); code != http.StatusServiceUnavailable || !strings.Contains(body, "reloading its data") {
		t.Errorf("notice board during reseed: %d", code)
	}
	if code, _, _ := c.get("/staff-room/live?part=data"); code != 200 {
		t.Errorf("staff room during reseed: %d", code)
	}
	if code, _, _ := c.get("/static/style.css"); code != 200 {
		t.Errorf("static during reseed: %d", code)
	}
	srv.staff.mu.Lock()
	srv.staff.busy = busyReseed
	srv.staff.mu.Unlock()
	for path, f := range map[string]url.Values{
		"/staff-room/knobs":   {"cost": {"9"}, "limit": {"3"}, "scope": {"course"}},
		"/staff-room/reseed":  {"students": {"500"}},
		"/staff-room/compare": {"pair": {"search:naive:optimized"}, "settle": {"0"}, "run": {"5"}},
		"/staff-room/traffic": {"users": {"2"}, "login": {"0"}, "search": {"1"}, "attendance": {"0"}, "report": {"0"}, "rate": {"0"}, "action": {"start"}},
	} {
		if _, loc, _ := c.post(path, f); !strings.Contains(loc, "reseed+is") {
			t.Errorf("%s while busy: %q", path, loc)
		}
	}
}

// fakeEcoBPF answers like the agent for On Campus's pid: each search costs Naive
// 2 J and Optimized 0.5 J, so a variant's joules follow its searches, as they do
// for the real agent. Charging per window second instead made the winner depend on
// how many requests each 1 s phase got, which swings 5x under -race on CI runners.
type fakeEcoBPF struct {
	mu      sync.Mutex
	down    bool
	queries []api.Query
	series  []countSample        // the app's search counter, sampled by watch
	billed  []map[string]float64 // joules returned per function, one map per query
}

type countSample struct {
	t time.Time
	n uint64
}

var fakePrice = map[string]float64{"naive": 2, "optimized": 0.5}

// watch samples the app's search counter every 2 ms until the test ends.
func (f *fakeEcoBPF) watch(t *testing.T, count func() uint64) {
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		for {
			f.mu.Lock()
			f.series = append(f.series, countSample{time.Now(), count()})
			f.mu.Unlock()
			select {
			case <-stop:
				return
			case <-tick.C:
			}
		}
	}()
	t.Cleanup(func() { close(stop); <-done })
}

// searchesAt is the counter's last sample at or before t (0 before the first). f.mu held.
func (f *fakeEcoBPF) searchesAt(t time.Time) float64 {
	var n uint64
	for _, s := range f.series {
		if s.t.After(t) {
			break
		}
		n = s.n
	}
	return float64(n)
}

func (f *fakeEcoBPF) Health(ctx context.Context) (api.HealthResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return api.HealthResponse{}, errors.New("connection refused")
	}
	now := time.Now()
	return api.HealthResponse{Status: "ok", Source: "mock", Event: "cpu-clock", IntervalMS: 1000, LastInterval: &now}, nil
}

func (f *fakeEcoBPF) Functions(ctx context.Context, q api.Query) (api.FunctionsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q)
	now := time.Now()
	var r api.FunctionsResponse
	r.Window = api.Window{Intervals: int(q.Window.Seconds() + 0.5), From: now.Add(-q.Window), To: now}
	searches := f.searchesAt(now) - f.searchesAt(r.Window.From)
	bill := map[string]float64{}
	f.billed = append(f.billed, bill)
	for _, v := range search.Variants()[:2] {
		fn := "github.com/AkileshD/Eco-BPF-real-/demo/app/search." + map[string]string{"naive": "rankNaive", "optimized": "rankOptimized"}[v.Name]
		bill[fn] = fakePrice[v.Name] * searches
		r.Functions = append(r.Functions, api.Function{Function: fn, PID: q.PID, TotalJ: bill[fn]})
	}
	return r, nil
}

func TestStaffRoomCompare(t *testing.T) {
	minRun = 1
	defer func() { minRun = 5 }()
	eco := &fakeEcoBPF{}
	c, srv := adminClient(t, Options{Energy: eco, EnergyURL: "http://fake"})
	eco.watch(t, srv.served(EndpointSearch))
	// Searches only: with the default mix, college reports and check-ins under -race on
	// one CPU could keep every fake user busy for a whole 1 s phase (0 searches seen).
	srv.staff.mu.Lock()
	srv.staff.traffic.Mix = load.Mix{Search: 1}
	srv.staff.mu.Unlock()
	_, _, page := c.get("/staff-room")
	mustContain(t, "status", page, "EcoBPF ok: mock energy, cpu-clock sampling")

	srv.reg.Search.Set("cached")
	code, loc, _ := c.post("/staff-room/compare", url.Values{"pair": {"search:naive:optimized"}, "settle": {"0"}, "run": {"1"}})
	if code != http.StatusSeeOther || !strings.Contains(loc, "Compare+started") {
		t.Fatalf("compare: %d %q", code, loc)
	}
	// Variant swaps and new long tasks wait for it.
	if _, loc, _ := c.post("/staff-room/variant", url.Values{"slot": {"search"}, "variant": {"naive"}}); !strings.Contains(loc, "Compare+is+running") {
		t.Errorf("swap during compare: %q", loc)
	}
	if _, loc, _ := c.post("/staff-room/traffic", url.Values{"action": {"stop"}}); !strings.Contains(loc, "cancel+it+first") {
		t.Errorf("stop during compare: %q", loc)
	}
	_, _, live := c.get("/staff-room/live?part=compare")
	if !strings.Contains(live, "Running:") && !strings.Contains(live, "Winner") {
		t.Errorf("live frame during compare:\n%s", live)
	}
	waitFor(t, "the compare", func() bool {
		srv.staff.mu.Lock()
		defer srv.staff.mu.Unlock()
		return srv.staff.cmp.Result != nil || srv.staff.cmp.Err != ""
	})
	srv.staff.mu.Lock()
	res, cerr, running := srv.staff.cmp.Result, srv.staff.cmp.Err, srv.staff.runner != nil
	srv.staff.mu.Unlock()
	if cerr != "" {
		t.Fatal(cerr)
	}
	if running {
		t.Error("traffic started for the compare is still running")
	}
	if srv.reg.Search.Active().Name != "cached" {
		t.Errorf("compare left %s active", srv.reg.Search.Active().Name)
	}
	for i, p := range res.Phases {
		if p.Requests == 0 || !p.HaveEnergy || p.JPerRequest <= 0 {
			t.Errorf("phase %d: %+v", i, p)
		}
		// J/request is the fake's energy over the window ÷ the app's searches in it.
		// Each phase asks EcoBPF once, so query i is phase i.
		eco.mu.Lock()
		billed := eco.billed[i][p.Variant.Func]
		eco.mu.Unlock()
		if p.EnergyJ != billed || p.JPerRequest != p.EnergyJ/p.WindowRequests {
			t.Errorf("%s: %v J over %v searches = %v J/request, fake billed %v J", p.Variant.Name, p.EnergyJ, p.WindowRequests, p.JPerRequest, billed)
		}
		// The fake counts searches every 2 ms, Compare every 100 ms, so the price comes
		// back close to, not exactly, the fake's.
		if price := fakePrice[p.Variant.Name]; p.JPerRequest < price/1.5 || p.JPerRequest > price*1.5 {
			t.Errorf("%s: %v J/request, fake price %v", p.Variant.Name, p.JPerRequest, price)
		}
	}
	if res.Winner != "Optimized" {
		t.Errorf("winner %q", res.Winner)
	}
	for _, q := range eco.queries {
		if q.PID != uint32(os.Getpid()) {
			t.Errorf("query for pid %d, want On Campus's %d", q.PID, os.Getpid())
		}
	}
	_, _, live = c.get("/staff-room/live?part=compare")
	mustContain(t, "result frame", live, "Winner: <strong>Optimized</strong>", "search.rankNaive", "J / request", "Search ranking")

	// The public status shows the result and Compare's own swaps.
	st, _ := getStatus(t, c.base)
	if l := st.Compare.Last; l == nil || l.Winner != "Optimized" || len(l.Phases) != 2 || l.Phases[0].Variant.Name != "naive" || l.Phases[1].JPerRequest <= 0 || st.Compare.Running {
		t.Errorf("status compare: %+v", st.Compare)
	}
	byCompare := 0
	for _, w := range st.Swaps {
		if w.By == "compare" {
			byCompare++
		}
	}
	if byCompare != 3 { // cached → naive → optimized → cached
		t.Errorf("compare swaps: %+v", st.Swaps)
	}

	// A mix without searches cannot compare search variants.
	srv.staff.mu.Lock()
	srv.staff.traffic.Mix.Search = 0
	srv.staff.mu.Unlock()
	if _, loc, _ := c.post("/staff-room/compare", url.Values{"pair": {"search:naive:cached"}, "settle": {"0"}, "run": {"1"}}); !strings.Contains(loc, "sends+no+search") {
		t.Errorf("no searches: %q", loc)
	}
	for _, f := range []url.Values{{"pair": {"nope:a:b"}, "settle": {"0"}, "run": {"5"}}, {"pair": {"search:naive"}, "settle": {"0"}, "run": {"5"}},
		{"pair": {"search:naive:cached"}, "settle": {"31"}, "run": {"5"}}, {"pair": {"search:naive:cached"}, "settle": {"1"}, "run": {"0"}}} {
		if code, _, _ := c.post("/staff-room/compare", f); code != http.StatusBadRequest {
			t.Errorf("%v: %d", f, code)
		}
	}
}

// EcoBPF down: the page says so, a Compare still runs and reports app-side numbers.
func TestStaffRoomEcoBPFDown(t *testing.T) {
	minRun = 1
	defer func() { minRun = 5 }()
	eco := &fakeEcoBPF{down: true}
	c, srv := adminClient(t, Options{Energy: eco})
	_, _, page := c.get("/staff-room")
	mustContain(t, "down", page, "EcoBPF not running", "everything else here still works")
	// Course reports only: with the default mix (1 report in 10, college scope) a 1 s
	// phase on a slow CI runner could end before any report finished.
	srv.courseOnly.Store(true)
	srv.staff.mu.Lock()
	srv.staff.traffic.Mix = load.Mix{Report: 1}
	srv.staff.mu.Unlock()
	c.post("/staff-room/compare", url.Values{"pair": {"report:rowbyrow:batched"}, "settle": {"0"}, "run": {"1"}})
	waitFor(t, "the compare", func() bool {
		srv.staff.mu.Lock()
		defer srv.staff.mu.Unlock()
		return srv.staff.cmp.Result != nil
	})
	_, _, live := c.get("/staff-room/live?part=compare")
	mustContain(t, "no winner", live, "No winner", "EcoBPF not running: connection refused")
	srv.staff.mu.Lock()
	res := srv.staff.cmp.Result
	srv.staff.mu.Unlock()
	if res.Phases[0].Requests == 0 || res.Phases[1].Requests == 0 {
		t.Errorf("report phases served nothing: %+v", res.Phases)
	}
}

func TestStaffRoomCancelCompare(t *testing.T) {
	c, srv := adminClient(t, Options{Energy: &fakeEcoBPF{}})
	c.post("/staff-room/compare", url.Values{"pair": {"search:naive:optimized"}, "settle": {"5"}, "run": {"20"}})
	if _, loc, _ := c.post("/staff-room/compare/cancel", url.Values{}); !strings.Contains(loc, "cancelled") {
		t.Errorf("cancel: %q", loc)
	}
	waitFor(t, "the cancel", func() bool {
		srv.staff.mu.Lock()
		defer srv.staff.mu.Unlock()
		return !srv.staff.cmp.Running
	})
	_, _, live := c.get("/staff-room/live?part=compare")
	mustContain(t, "cancelled", live, "Compare stopped: context canceled")
}

func TestJoules(t *testing.T) {
	for j, want := range map[float64]string{0: "0 J", 2.5: "2.500 J", 0.0123: "12.300 mJ", 4.2e-6: "4.200 µJ"} {
		if got := joules(j); got != want {
			t.Errorf("joules(%v) = %q, want %q", j, got, want)
		}
	}
}

// The data frame while a reseed runs: a progress bar, and "saving" on the last step.
func TestReseedProgressFrame(t *testing.T) {
	c, srv := adminClient(t, Options{})
	srv.staff.mu.Lock()
	srv.staff.busy = busyReseed
	srv.staff.reseed.Target, srv.staff.reseed.Done, srv.staff.reseed.Total = 5000, 5020, 5021
	srv.staff.reseed.Started = time.Now()
	srv.staff.mu.Unlock()
	_, _, live := c.get("/staff-room/live?part=data")
	mustContain(t, "reseed frame", live, `<progress max="100" value="99">`, "99%, saving to disk", "answer 503")
	srv.staff.mu.Lock()
	srv.staff.busy = ""
	srv.staff.reseed.Err = "disk full"
	srv.staff.mu.Unlock()
	_, _, live = c.get("/staff-room/live?part=data")
	mustContain(t, "failed reseed", live, "Reseed failed: disk full")
}

// M1: the page outside the live frames went stale after a reseed or Compare. Each frame
// carries the state the page was rendered with and reloads the page when it changed.
func TestStaffRoomStaleFrames(t *testing.T) {
	c, srv := adminClient(t, Options{})
	_, _, page := c.get("/staff-room")
	m := regexp.MustCompile(`live\?part=data&amp;v=([^"]+)"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("data frame has no state token")
	}
	v := html.UnescapeString(m[1])
	frame := func() string {
		_, _, body := c.get("/staff-room/live?part=data&v=" + url.QueryEscape(v))
		return body
	}
	if f := frame(); strings.Contains(f, "top.location.replace") {
		t.Fatal("fresh page reported stale")
	}
	// A busy flag the page didn't show (a reseed started elsewhere or finished).
	srv.staff.mu.Lock()
	srv.staff.busy = busyReseed
	srv.staff.mu.Unlock()
	mustContain(t, "busy changed", frame(), "top.location.replace", `target="_top"`)
	srv.staff.mu.Lock()
	srv.staff.busy = ""
	srv.staff.mu.Unlock()
	if strings.Contains(frame(), "top.location.replace") {
		t.Error("stale after the state went back")
	}
	// The student count (data-size radio).
	old := srv.students.Load()
	srv.students.Store(old + 1)
	mustContain(t, "students changed", frame(), "top.location.replace")
	srv.students.Store(old)
	// The active variant (a Compare swaps them).
	sw := srv.reg.Switches()[0]
	was := sw.Active().Name
	for _, vr := range sw.Variants() {
		if vr.Name != was {
			if err := sw.Set(vr.Name); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	mustContain(t, "variant changed", frame(), "top.location.replace")
	// No token (an old page or a direct visit): never stale.
	if _, _, body := c.get("/staff-room/live?part=data"); strings.Contains(body, "top.location.replace") {
		t.Error("frame without a token reported stale")
	}
}
