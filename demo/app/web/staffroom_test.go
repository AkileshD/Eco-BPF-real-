package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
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

// postJSON posts v as JSON, as the Staff Room page does, and returns the status and
// the answer's "message" or "error".
func (c *client) postJSON(path string, v any) (int, string) {
	c.t.Helper()
	return c.sendJSON(path, v, nil)
}

func (c *client) sendJSON(path string, v any, header http.Header) (int, string) {
	c.t.Helper()
	b, _ := json.Marshal(v)
	req, _ := http.NewRequest("POST", c.base+path, strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	for k, vs := range header {
		req.Header[k] = vs
	}
	resp, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct{ Message, Error string }
	body, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(body, &out); err != nil {
		c.t.Fatalf("%s: not JSON (%d): %s", path, resp.StatusCode, body)
	}
	if resp.Header.Get("Content-Type") != "application/json" {
		c.t.Errorf("%s: content type %q", path, resp.Header.Get("Content-Type"))
	}
	return resp.StatusCode, out.Message + out.Error
}

// state reads the Staff Room's state.
func (c *client) state() stateJSON {
	c.t.Helper()
	code, _, body := c.get("/staff-room/api/state")
	if code != http.StatusOK {
		c.t.Fatalf("state: %d %s", code, body)
	}
	var st stateJSON
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		c.t.Fatal(err)
	}
	return st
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

var apiPosts = []string{"variant", "knobs", "traffic", "scenario", "reseed", "race", "race/cancel"}

// Only the admin gets in. The page sends others to the login page (or 403); the API
// answers 401 or 403 in JSON, never a redirect.
func TestStaffRoomAccess(t *testing.T) {
	ts, _ := newTestServer(t)
	anon := newClient(t, ts)
	student := newClient(t, ts)
	student.login(store.StudentUser(1), store.StudentPassword)
	teacher := newClient(t, ts)
	teacher.login(store.TeacherUser, store.TeacherPassword)
	admin := newClient(t, ts)
	admin.login(store.AdminUser, store.AdminPassword)

	if code, loc, _ := anon.get("/staff-room"); code != http.StatusSeeOther || !strings.HasPrefix(loc, "/login?next=") {
		t.Errorf("anonymous page: %d → %q", code, loc)
	}
	for name, c := range map[string]*client{"student": student, "teacher": teacher} {
		if code, _, body := c.get("/staff-room"); code != http.StatusForbidden || !strings.Contains(body, "administrator only") {
			t.Errorf("%s page: %d, want 403", name, code)
		}
	}
	for c, want := range map[*client]int{anon: http.StatusUnauthorized, student: http.StatusForbidden, teacher: http.StatusForbidden} {
		for _, get := range []string{"/staff-room/api/state", "/staff-room/api/source?slot=search&variant=naive"} {
			if code, _, body := c.get(get); code != want || !strings.Contains(body, `"error"`) {
				t.Errorf("GET %s: %d %s, want %d", get, code, body, want)
			}
		}
		for _, p := range apiPosts {
			if code, msg := c.postJSON("/staff-room/api/"+p, map[string]string{}); code != want || msg == "" {
				t.Errorf("POST %s: %d %q, want %d", p, code, msg, want)
			}
		}
	}

	code, _, page := admin.get("/staff-room")
	if code != 200 {
		t.Fatalf("admin: %d", code)
	}
	mustContain(t, "page shell", page, `<div id="app"`, `src="/static/staffroom/app.js"`, `href="/static/staffroom/staffroom.css"`)
	for _, asset := range []string{"/static/staffroom/app.js", "/static/staffroom/staffroom.css", "/static/vendor/htm-preact-3.1.1.module.js"} {
		if code, _, body := admin.get(asset); code != 200 || len(body) < 500 {
			t.Errorf("%s: %d, %d bytes", asset, code, len(body))
		}
	}

	// The crest script is on every page; the footer link only for the admin.
	_, _, home := admin.get("/")
	mustContain(t, "admin home", home, `location.href = "/staff-room"`, `<a href="/staff-room">Staff Room</a>`)
	_, _, shome := student.get("/")
	if strings.Contains(shome, `<a href="/staff-room">`) || !strings.Contains(shome, `".masthead .crest"`) {
		t.Error("student footer shows the Staff Room link, or the crest script is missing")
	}
}

// A change needs a JSON body, from this site when the browser says where it is from,
// with no unknown fields.
func TestStaffRoomPostGuards(t *testing.T) {
	c, srv := adminClient(t, Options{})
	swap := map[string]string{"slot": "search", "variant": "cached"}
	if code, _, _ := c.post("/staff-room/api/variant", url.Values{"slot": {"search"}, "variant": {"cached"}}); code != http.StatusUnsupportedMediaType {
		t.Errorf("form post: %d", code)
	}
	for _, from := range []http.Header{{"Origin": {"https://evil.example"}}, {"Sec-Fetch-Site": {"same-site"}}} {
		if code, msg := c.sendJSON("/staff-room/api/variant", swap, from); code != http.StatusForbidden || !strings.Contains(msg, "another site") {
			t.Errorf("%v: %d %q", from, code, msg)
		}
	}
	if code, msg := c.postJSON("/staff-room/api/variant", map[string]string{"slot": "search", "variant": "cached", "x": "1"}); code != http.StatusBadRequest || !strings.Contains(msg, "unknown field") {
		t.Errorf("unknown field: %d %q", code, msg)
	}
	if srv.reg.Search.Active().Name != "naive" {
		t.Fatal("a refused request changed the version")
	}
	if code, msg := c.sendJSON("/staff-room/api/variant", swap, http.Header{"Origin": {c.base}}); code != 200 || srv.reg.Search.Active().Name != "cached" {
		t.Errorf("same-origin: %d %q", code, msg)
	}
}

// Every feature's versions can be picked, and each one still serves its page and
// counts its requests.
func TestStaffRoomVariantSwap(t *testing.T) {
	c, srv := adminClient(t, Options{})
	code, msg := c.postJSON("/staff-room/api/variant", map[string]string{"slot": "search", "variant": "cached"})
	if code != 200 || msg != "Search ranking: Cached from the next request." || srv.reg.Search.Active().Name != "cached" {
		t.Fatalf("swap: %d %q, active %s", code, msg, srv.reg.Search.Active().Name)
	}
	if st := c.state(); st.Slots[2].Active.Name != "cached" {
		t.Errorf("state shows %s active", st.Slots[2].Active.Name)
	}
	// Searching with the new version gives the same page as Naive.
	_, _, cached := c.get("/search?q=binary+trees")
	srv.reg.Search.Set("naive")
	_, _, naive := c.get("/search?q=binary+trees")
	if cached != naive {
		t.Error("cached search page differs from naive")
	}
	for _, in := range []map[string]string{{"slot": "nope", "variant": "x"}, {"slot": "report", "variant": "nope"}} {
		if code, _ := c.postJSON("/staff-room/api/variant", in); code != http.StatusBadRequest {
			t.Errorf("%v: %d", in, code)
		}
	}

	// The energy-redundant version of every feature, through its page.
	for slot, v := range map[string]string{"notices": "precompress", "login": "everycore", "search": "prefetch", "attendance": "recount", "report": "rebuildall"} {
		if code, msg := c.postJSON("/staff-room/api/variant", map[string]string{"slot": slot, "variant": v}); code != 200 {
			t.Fatalf("%s/%s: %d %q", slot, v, code, msg)
		}
	}
	before := map[string]uint64{}
	for _, e := range Endpoints {
		before[e] = srv.served(e)()
	}
	st := newClientURL(t, c.base)
	st.login(store.StudentUser(2), store.StudentPassword)
	_, _, board := st.get("/")
	_, _, found := st.get("/search?q=binary+trees")
	_, _, att := st.get("/attendance")
	mustContain(t, "pages", board+found+att, "Notice Board", "result", "My Attendance")
	m := checkInForm(att)
	if m == "" {
		t.Fatal("no course to check in to")
	}
	if code, _, _ := st.post("/attendance/checkin", url.Values{"course": {m}}); code != http.StatusSeeOther {
		t.Errorf("check-in: %d", code)
	}
	if code, _, _ := c.get("/reports/course/1"); code != 200 {
		t.Errorf("report: %d", code)
	}
	for _, e := range Endpoints {
		if srv.served(e)() != before[e]+1 {
			t.Errorf("%s: %d requests counted, want %d", e, srv.served(e)(), before[e]+1)
		}
	}
}

// checkInForm returns the first course id of a student's check-in forms.
func checkInForm(page string) string {
	const mark = `name="course" value="`
	i := strings.Index(page, mark)
	if i < 0 {
		return ""
	}
	rest := page[i+len(mark):]
	return rest[:strings.IndexByte(rest, '"')]
}

func TestStaffRoomSource(t *testing.T) {
	c, _ := adminClient(t, Options{})
	code, _, body := c.get("/staff-room/api/source?slot=search&variant=allcores")
	var src struct{ File, Func, Source string }
	json.Unmarshal([]byte(body), &src)
	if code != 200 || src.File != "rank_allcores.go" || !strings.Contains(src.Source, "func rankAllCores(c *Corpus") || !strings.HasSuffix(src.Func, "search.rankAllCores") {
		t.Errorf("source: %d %+v", code, src.File)
	}
	if code, _, _ := c.get("/staff-room/api/source?slot=search&variant=nope"); code != http.StatusNotFound {
		t.Errorf("missing version: %d", code)
	}
}

func TestStaffRoomKnobs(t *testing.T) {
	c, srv := adminClient(t, Options{})
	code, msg := c.postJSON("/staff-room/api/knobs", knobs{Cost: 8, Limit: 3, Scope: "course"})
	if code != 200 || !strings.Contains(msg, "password strength 8") {
		t.Fatalf("knobs: %d %q", code, msg)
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
	if _, msg := c.postJSON("/staff-room/api/knobs", knobs{Cost: 8, Limit: 3, Scope: "course"}); msg != "Knobs unchanged." {
		t.Errorf("no change: %q", msg)
	}
	// A field left out keeps its value.
	if code, _ := c.postJSON("/staff-room/api/knobs", map[string]int{"limit": 7}); code != 200 || srv.limit.Load() != 7 || srv.cost.Load() != 8 || !srv.courseOnly.Load() {
		t.Errorf("partial: %d, limit %d cost %d", code, srv.limit.Load(), srv.cost.Load())
	}
	if k := c.state().Knobs; k != (knobs{Cost: 8, Limit: 7, Scope: "course"}) {
		t.Errorf("state knobs %+v", k)
	}
	for _, k := range []knobs{{Cost: 7, Limit: 3, Scope: "course"}, {Cost: 8, Limit: 0, Scope: "course"}, {Cost: 8, Limit: 3, Scope: "x"}} {
		if code, _ := c.postJSON("/staff-room/api/knobs", k); code != http.StatusBadRequest {
			t.Errorf("%+v: %d", k, code)
		}
	}
}

func TestStaffRoomTraffic(t *testing.T) {
	c, srv := adminClient(t, Options{})
	if st := c.state(); st.Traffic.Running || len(st.Traffic.Actions) != 0 || st.Traffic.Mix["search"] != load.DefaultMix.Search || len(st.Actions) != 5 {
		t.Errorf("stopped traffic: %+v, actions %v", st.Traffic, st.Actions)
	}
	in := trafficIn{Action: "start", Users: 2, Mix: map[string]int{"search": 3, "attendance": 1}}
	if code, msg := c.postJSON("/staff-room/api/traffic", in); code != 200 || !strings.HasPrefix(msg, "Traffic running") {
		t.Fatalf("start: %d %q", code, msg)
	}
	waitFor(t, "searches from the built-in load", func() bool { return srv.served(EndpointSearch)() > 20 })
	st := c.state()
	if !st.Traffic.Running || st.Traffic.Users != 2 || st.Traffic.Mix["search"] != 3 || st.Traffic.Mix["login"] != 0 || st.Traffic.Requests == 0 || len(st.Traffic.Actions) != 5 {
		t.Errorf("running traffic: %+v", st.Traffic)
	}
	if h := st.Hot[EndpointSearch]; h.Requests < 20 || h.BusyMS <= 0 {
		t.Errorf("search counters %+v", h)
	}
	if code, msg := c.postJSON("/staff-room/api/traffic", trafficIn{Action: "stop"}); code != 200 || msg != "Traffic stopped." {
		t.Errorf("stop: %d %q", code, msg)
	}
	if c.state().Traffic.Running {
		t.Error("still running after stop")
	}
	// Saving settings without starting.
	in.Action = "apply"
	if _, msg := c.postJSON("/staff-room/api/traffic", in); !strings.HasPrefix(msg, "Traffic saved") || c.state().Traffic.Running {
		t.Errorf("apply: %q", msg)
	}
	for _, bad := range []trafficIn{
		{Action: "start", Users: 0, Mix: in.Mix}, {Action: "start", Users: 65, Mix: in.Mix}, {Action: "start", Users: 2, Rate: -1, Mix: in.Mix},
		{Action: "start", Users: 2, Mix: map[string]int{"dance": 1}}, {Action: "start", Users: 2, Mix: map[string]int{"search": 0}},
		{Action: "jump", Users: 2, Mix: in.Mix},
	} {
		if code, _ := c.postJSON("/staff-room/api/traffic", bad); code != http.StatusBadRequest {
			t.Errorf("%+v: %d", bad, code)
		}
	}
}

// A scenario sets the traffic and its knobs and starts the load; it never swaps
// versions. A manual traffic change forgets the scenario.
func TestStaffRoomScenario(t *testing.T) {
	c, srv := adminClient(t, Options{})
	srv.reg.Search.Set("cached")
	code, msg := c.postJSON("/staff-room/api/scenario", map[string]string{"name": "library"})
	if code != 200 || !strings.HasPrefix(msg, "Library hour is playing") {
		t.Fatalf("scenario: %d %q", code, msg)
	}
	st := c.state()
	if st.Scenario != "library" || !st.Traffic.Running || st.Traffic.Users != 16 || st.Traffic.Mix["search"] != 8 || st.Knobs.Limit != 50 || st.Knobs.Scope != "college" {
		t.Errorf("after library: scenario %q, traffic %+v, knobs %+v", st.Scenario, st.Traffic, st.Knobs)
	}
	if srv.reg.Search.Active().Name != "cached" {
		t.Error("a scenario changed a version")
	}
	if len(st.Scenarios) != len(scenarios) || st.Scenarios[0].Label == "" || st.Scenarios[0].About == "" {
		t.Errorf("scenarios in state: %+v", st.Scenarios)
	}
	c.postJSON("/staff-room/api/scenario", map[string]string{"name": "review"})
	if st := c.state(); st.Knobs.Scope != "course" || st.Traffic.Mix["report"] != 5 {
		t.Errorf("after review: %+v %+v", st.Knobs, st.Traffic.Mix)
	}
	c.postJSON("/staff-room/api/traffic", trafficIn{Action: "apply", Users: 3, Mix: map[string]int{"search": 1}})
	if st := c.state(); st.Scenario != "" || st.Traffic.Users != 3 {
		t.Errorf("manual change kept scenario %q", st.Scenario)
	}
	if code, _ := c.postJSON("/staff-room/api/scenario", map[string]string{"name": "party"}); code != http.StatusBadRequest {
		t.Errorf("unknown scenario: %d", code)
	}
	// Every scenario is valid traffic, with a known busiest feature and its mix's top action.
	for _, sc := range scenarios {
		if _, err := load.ParseMix(sc.Mix.String()); err != nil || sc.Users < 1 || sc.Users > maxUsers || sc.Limit < 1 || sc.Limit > maxLimit {
			t.Errorf("%s: %v", sc.Name, err)
		}
		top := ""
		for _, a := range load.Actions {
			if top == "" || sc.Mix.Weight(a) > sc.Mix.Weight(load.Action(top)) {
				top = string(a)
			}
		}
		if sc.Busiest != top {
			t.Errorf("%s: busiest %q, mix says %q", sc.Name, sc.Busiest, top)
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
	if code, _ := c.postJSON("/staff-room/api/reseed", map[string]int{"students": 123}); code != http.StatusBadRequest {
		t.Errorf("odd size: %d", code)
	}
	if code, msg := c.postJSON("/staff-room/api/reseed", map[string]int{"students": 60}); code != 200 || !strings.HasPrefix(msg, "Reloading with 60") {
		t.Fatalf("reseed: %d %q", code, msg)
	}
	waitFor(t, "the reseed", func() bool { return c.state().Busy == "" })
	var n int
	srv.db.QueryRow(`SELECT COUNT(*) FROM students`).Scan(&n)
	if n != 60 || srv.students.Load() != 60 || srv.corpus.Load() == old {
		t.Errorf("after reseed: %d students, counter %d, corpus replaced %v", n, srv.students.Load(), srv.corpus.Load() != old)
	}
	if st := c.state(); st.Students != 60 || !st.Reseed.Finished || st.Reseed.Pct != 100 || st.Reseed.Seconds <= 0 || st.Reseed.Err != "" {
		t.Errorf("state after reseed: %d students, %+v", st.Students, st.Reseed)
	}
	_, _, login := c.get("/login")
	mustContain(t, "login page accounts", login, "s0060")
	// The admin stays logged in.
	if code, _, _ := c.get("/staff-room"); code != 200 {
		t.Errorf("admin logged out by the reseed: %d", code)
	}
}

// While a reseed holds the data, other pages answer 503 and the Staff Room still
// works; changes wait (409).
func TestReseedGate(t *testing.T) {
	c, srv := adminClient(t, Options{})
	srv.reseeding.Store(true)
	defer srv.reseeding.Store(false)
	if code, _, body := c.get("/"); code != http.StatusServiceUnavailable || !strings.Contains(body, "reloading its data") {
		t.Errorf("notice board during reseed: %d", code)
	}
	c.state() // fails the test unless 200
	if code, _, _ := c.get("/static/staffroom/app.js"); code != 200 {
		t.Errorf("static during reseed: %d", code)
	}
	srv.staff.mu.Lock()
	srv.staff.busy = busyReseed
	srv.staff.mu.Unlock()
	for path, in := range map[string]any{
		"knobs":    knobs{Cost: 9, Limit: 3, Scope: "course"},
		"reseed":   map[string]int{"students": 500},
		"race":     raceIn{Slot: "search", A: "naive", B: "optimized", Rounds: 1, Run: 5},
		"traffic":  trafficIn{Action: "start", Users: 2, Mix: map[string]int{"search": 1}},
		"scenario": map[string]string{"name": "quiet"},
	} {
		if code, msg := c.postJSON("/staff-room/api/"+path, in); code != http.StatusConflict || !strings.Contains(msg, "reseed") {
			t.Errorf("%s while busy: %d %q", path, code, msg)
		}
	}
}

// fakeEcoBPF answers like the agent for On Campus's pid: each search costs Naive
// 2 J and Optimized 0.5 J, so a version's joules follow its searches, as they do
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
	if f.down {
		return api.FunctionsResponse{}, errors.New("down")
	}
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
		f := api.Function{Function: fn, PID: q.PID, TotalJ: bill[fn], SelfJ: bill[fn]}
		if q.Points > 0 {
			f.TotalCurve = []float64{0, bill[fn]}
		}
		r.Functions = append(r.Functions, f)
	}
	if q.Points > 0 {
		r.Window.Curve = &api.Curve{Times: []time.Time{now.Add(-time.Second), now}}
	}
	return r, nil
}

// The live gauges: CPU from the OS, and watts per feature from EcoBPF.
func TestStaffRoomLiveEnergy(t *testing.T) {
	eco := &fakeEcoBPF{}
	c, srv := adminClient(t, Options{Energy: eco, EnergyURL: "http://fake"})
	eco.watch(t, srv.served(EndpointSearch))
	st := newClientURL(t, c.base)
	st.login(store.StudentUser(1), store.StudentPassword)
	for i := 0; i < 5; i++ {
		st.get("/search?q=binary+trees")
	}
	time.Sleep(10 * time.Millisecond) // let the fake sample the counter
	s := c.state()
	if !s.Energy.OK || s.Energy.Text != "EcoBPF ok: mock energy, cpu-clock sampling" || s.Live == nil {
		t.Fatalf("energy %+v, live %+v", s.Energy, s.Live)
	}
	// 5 Naive searches at 2 J over the 5 s window = 2 W.
	if w := s.Live.Slots["search"]; w < 1.9 || w > 2.1 || s.Live.Slots["report"] != 0 || s.Live.AppW < w || len(s.Live.Top) == 0 || s.Live.Top[0].Function != "search.rankNaive" {
		t.Errorf("live energy %+v", s.Live)
	}
	// The lanes: what both versions of the search used, in one curve.
	var lanes lanesJSON
	code, _, body := c.get("/staff-room/api/lanes")
	if err := json.Unmarshal([]byte(body), &lanes); code != 200 || err != nil || len(lanes.Times) != 2 || len(lanes.Slots) != 1 || len(lanes.Slots["search"]) != 2 || lanes.Slots["search"][1] < 10 {
		t.Errorf("lanes: %d %s, %v", code, body, err)
	}
	if s.Cores < 1 || (s.CPUS <= 0 && processCPUWorks()) {
		t.Errorf("cores %d, cpu %v s", s.Cores, s.CPUS)
	}
	eco.mu.Lock()
	eco.down = true
	eco.mu.Unlock()
	if s := c.state(); s.Energy.OK || s.Energy.Text != "EcoBPF not running" || s.Live != nil {
		t.Errorf("down: %+v %+v", s.Energy, s.Live)
	}
	if code, _, body := c.get("/staff-room/api/lanes"); code != 200 || !strings.Contains(body, `"times":[]`) {
		t.Errorf("lanes without EcoBPF: %d %s", code, body)
	}
}

func processCPUWorks() bool { _, ok := processCPU(); return ok }

func TestStaffRoomRace(t *testing.T) {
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

	srv.reg.Search.Set("cached")
	code, msg := c.postJSON("/staff-room/api/race", raceIn{Slot: "search", A: "naive", B: "optimized", Rounds: 2, Settle: 0, Run: 1})
	if code != 200 || msg != "Race started. It takes about 12 seconds." {
		t.Fatalf("race: %d %q", code, msg)
	}
	// Swaps and new long tasks wait for it.
	if code, msg := c.postJSON("/staff-room/api/variant", map[string]string{"slot": "search", "variant": "naive"}); code != http.StatusConflict || !strings.Contains(msg, "race is running") {
		t.Errorf("swap during race: %d %q", code, msg)
	}
	if code, _ := c.postJSON("/staff-room/api/traffic", trafficIn{Action: "stop"}); code != http.StatusConflict {
		t.Errorf("stop during race: %d", code)
	}
	if st := c.state(); st.Busy != "race" || !st.Compare.Running || st.Compare.Pair != "search:naive:optimized" {
		t.Errorf("state during race: busy %q, %+v", st.Busy, st.Compare)
	}
	waitFor(t, "the race", func() bool {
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
		t.Error("traffic started for the race is still running")
	}
	if srv.reg.Search.Active().Name != "cached" {
		t.Errorf("race left %s active", srv.reg.Search.Active().Name)
	}
	// Each run asks EcoBPF once, in the order naive, optimized, optimized, naive (the state's
	// live gauge asks too, always for liveWindow).
	eco.mu.Lock()
	var raceBills []map[string]float64
	for k, q := range eco.queries {
		if q.Window != liveWindow {
			raceBills = append(raceBills, eco.billed[k])
		}
	}
	eco.mu.Unlock()
	if len(raceBills) != 4 {
		t.Fatalf("the race asked EcoBPF %d times, want 4", len(raceBills))
	}
	for i, asked := range [][]int{{0, 3}, {1, 2}} {
		if p := res.Phases[i]; len(p.Runs) != 2 || !p.HaveEnergy || p.JPerRequest != p.EnergyJ/p.WindowRequests || p.EnergyJ != p.Runs[0].EnergyJ+p.Runs[1].EnergyJ {
			t.Fatalf("%s, both runs: %+v", p.Variant.Name, p)
		}
		for k, p := range res.Phases[i].Runs {
			if p.Requests == 0 || !p.HaveEnergy || p.JPerRequest <= 0 || p.MsPerRequest <= 0 {
				t.Errorf("run %d of %s: %+v", k+1, p.Variant.Name, p)
			}
			// J/request is the fake's energy over the window ÷ the app's searches in it.
			if billed := raceBills[asked[k]][p.Variant.Func]; p.EnergyJ != billed || p.JPerRequest != p.EnergyJ/p.WindowRequests {
				t.Errorf("%s: %v J over %v searches = %v J/request, fake billed %v J", p.Variant.Name, p.EnergyJ, p.WindowRequests, p.JPerRequest, billed)
			}
			// The fake counts searches every 2 ms, the race every 100 ms, so the price comes
			// back close to, not exactly, the fake's.
			if price := fakePrice[p.Variant.Name]; p.JPerRequest < price/1.5 || p.JPerRequest > price*1.5 {
				t.Errorf("%s: %v J/request, fake price %v", p.Variant.Name, p.JPerRequest, price)
			}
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

	// The state (and the public status) show the result and the race's own swaps.
	st := c.state()
	if l := st.Compare.Last; l == nil || l.Winner != "Optimized" || len(l.Phases) != 2 || l.Phases[0].Variant.Name != "naive" || len(l.Phases[1].Runs) != 2 ||
		l.Phases[1].JPerRequest <= 0 || l.Phases[1].MSPerReq <= 0 || l.Phases[1].Runs[1].JPerRequest <= 0 || st.Compare.Running || st.Busy != "" {
		t.Errorf("state race: %+v", st.Compare)
	}
	byRace := 0
	for _, w := range st.Swaps {
		if w.By == "compare" {
			byRace++
		}
	}
	if byRace != 4 { // cached → naive → optimized (twice) → naive → cached
		t.Errorf("race swaps: %+v", st.Swaps)
	}

	// A mix without searches cannot race search versions.
	srv.staff.mu.Lock()
	srv.staff.traffic.Mix.Search = 0
	srv.staff.traffic.Mix.Report = 1
	srv.staff.mu.Unlock()
	if code, msg := c.postJSON("/staff-room/api/race", raceIn{Slot: "search", A: "naive", B: "cached", Rounds: 1, Run: 1}); code != http.StatusConflict || !strings.Contains(msg, "sends no search") {
		t.Errorf("no searches: %d %q", code, msg)
	}
	for _, in := range []raceIn{{Slot: "nope", A: "a", B: "b", Rounds: 1, Run: 5}, {Slot: "search", A: "naive", B: "naive", Rounds: 1, Run: 5},
		{Slot: "search", A: "naive", B: "nope", Rounds: 1, Run: 5}, {Slot: "search", A: "naive", B: "cached", Rounds: 1, Settle: 31, Run: 5},
		{Slot: "search", A: "naive", B: "cached", Rounds: 1, Settle: 1, Run: 0}, {Slot: "search", A: "naive", B: "cached", Rounds: 5, Run: 5},
		{Slot: "search", A: "naive", B: "cached", Rounds: 0, Run: 5}} {
		if code, _ := c.postJSON("/staff-room/api/race", in); code != http.StatusBadRequest {
			t.Errorf("%+v: %d", in, code)
		}
	}
}

// EcoBPF down: the state says so, a race still runs and reports app-side numbers.
func TestStaffRoomEcoBPFDown(t *testing.T) {
	minRun = 1
	defer func() { minRun = 5 }()
	eco := &fakeEcoBPF{down: true}
	c, srv := adminClient(t, Options{Energy: eco})
	if st := c.state(); st.Energy.OK || st.Energy.Text != "EcoBPF not running" {
		t.Errorf("energy %+v", st.Energy)
	}
	// Course reports only: with the default mix (1 report in 12, college scope) a 1 s
	// phase on a slow CI runner could end before any report finished.
	srv.courseOnly.Store(true)
	srv.staff.mu.Lock()
	srv.staff.traffic.Mix = load.Mix{Report: 1}
	srv.staff.mu.Unlock()
	if code, msg := c.postJSON("/staff-room/api/race", raceIn{Slot: "report", A: "rowbyrow", B: "batched", Rounds: 1, Run: 1}); code != 200 {
		t.Fatalf("race: %d %q", code, msg)
	}
	waitFor(t, "the race", func() bool { return c.state().Compare.Last != nil })
	l := c.state().Compare.Last
	if l.Winner != "" || !strings.Contains(l.Note, "No winner") || !strings.Contains(l.Phases[0].Note, "EcoBPF not running: connection refused") {
		t.Errorf("result %+v", l)
	}
	if l.Phases[0].Requests == 0 || l.Phases[1].Requests == 0 || l.Phases[0].MSPerReq <= 0 {
		t.Errorf("report phases served nothing: %+v", l.Phases)
	}
}

func TestStaffRoomCancelRace(t *testing.T) {
	c, srv := adminClient(t, Options{Energy: &fakeEcoBPF{}})
	if _, msg := c.postJSON("/staff-room/api/race/cancel", nil); msg != "No race is running." {
		t.Errorf("cancel with nothing running: %q", msg)
	}
	if _, msg := c.postJSON("/staff-room/api/race", raceIn{Slot: "search", A: "naive", B: "optimized", Rounds: 4, Settle: 5, Run: 20}); msg != "Race started. It takes about 4 minutes." {
		t.Errorf("start: %q", msg)
	}
	if _, msg := c.postJSON("/staff-room/api/race/cancel", nil); msg != "Race stopped." {
		t.Errorf("cancel: %q", msg)
	}
	waitFor(t, "the cancel", func() bool { return !c.state().Compare.Running })
	if st := c.state(); st.Compare.Error != "context canceled" || st.Busy != "" || srv.reg.Search.Active().Name != "naive" {
		t.Errorf("after cancel: %+v", st.Compare)
	}
}

// The reseed progress in the state, and a failed reseed.
func TestReseedProgressState(t *testing.T) {
	c, srv := adminClient(t, Options{})
	srv.staff.mu.Lock()
	srv.staff.busy = busyReseed
	srv.staff.reseed.Target, srv.staff.reseed.Done, srv.staff.reseed.Total = 5000, 5020, 5021
	srv.staff.reseed.Started = time.Now()
	srv.staff.mu.Unlock()
	if st := c.state(); st.Busy != "reseed" || st.Reseed.Pct != 99 || st.Reseed.Finished || st.Reseed.Target != 5000 {
		t.Errorf("reseed state %q %+v", st.Busy, st.Reseed)
	}
	srv.staff.mu.Lock()
	srv.staff.busy = ""
	srv.staff.reseed.Err = "disk full"
	srv.staff.reseed.Finished = time.Now()
	srv.staff.mu.Unlock()
	if st := c.state(); st.Reseed.Err != "disk full" || !st.Reseed.Finished {
		t.Errorf("failed reseed state %+v", st.Reseed)
	}
}

// The page's pure helpers (static/staffroom/logic.js), checked with node like the
// dashboard's logic.js. CI sets ECOBPF_REQUIRE_NODE=1, so a missing node fails there.
func TestStaffRoomLogicJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("ECOBPF_REQUIRE_NODE") == "1" {
			t.Fatal("node not found and ECOBPF_REQUIRE_NODE=1")
		}
		t.Skip("node not installed")
	}
	// go test repeats a passed test only when a file that the test itself opened has changed. It
	// can't see what node reads.
	if _, err := os.ReadFile("staffroom_logic_test.js"); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, "staffroom_logic_test.js").CombinedOutput()
	if err != nil {
		t.Fatalf("staffroom_logic_test.js: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
