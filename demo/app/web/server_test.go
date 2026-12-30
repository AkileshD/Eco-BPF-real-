package web

import (
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/attendance"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/auth"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/search"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/store"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
)

const testStudents = 40

var today = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// newTestServer seeds a small database (bcrypt at the minimum cost, so logins are fast)
// and starts the handler with the default registry.
func newTestServer(t *testing.T) (*httptest.Server, *sql.DB) {
	t.Helper()
	ts, db, _ := newTestServerWith(t, NewRegistry(), Options{})
	return ts, db
}

// newTestServerWith gives the registry and options, and returns the Server too.
func newTestServerWith(t *testing.T, reg *Registry, opts Options) (*httptest.Server, *sql.DB, *Server) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.Seed(db, store.SeedConfig{Students: testStudents, Seed: 1,
		Hash: func(pw string) (string, error) { return auth.Hash(pw, 4) }}); err != nil {
		t.Fatal(err)
	}
	opts.Students, opts.Cost, opts.Seed = testStudents, 4, 1
	srv, err := New(db, reg, opts)
	if err != nil {
		t.Fatal(err)
	}
	srv.now = func() time.Time { return today }
	ts := httptest.NewServer(srv.Handler())
	srv.opts.BaseURL = ts.URL
	t.Cleanup(ts.Close)
	t.Cleanup(srv.Close) // runs first: stop the built-in load before the server
	return ts, db, srv
}

// client is a browser-like client: it keeps cookies and does not follow redirects,
// so tests can check them.
type client struct {
	t    *testing.T
	base string
	c    *http.Client
}

func newClient(t *testing.T, ts *httptest.Server) *client { return newClientURL(t, ts.URL) }

func newClientURL(t *testing.T, base string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, base: base, c: &http.Client{Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *client) do(method, path string, form url.Values) (int, string, string) {
	c.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, c.base+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.c.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Location"), string(b)
}

func (c *client) get(path string) (int, string, string) { return c.do("GET", path, nil) }
func (c *client) post(path string, form url.Values) (int, string, string) {
	return c.do("POST", path, form)
}

func (c *client) login(user, pw string) {
	c.t.Helper()
	if code, loc, _ := c.post("/login", url.Values{"username": {user}, "password": {pw}}); code != http.StatusSeeOther || loc != "/" {
		c.t.Fatalf("login %s: %d → %q", user, code, loc)
	}
}

func mustContain(t *testing.T, what, body string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(body, w) {
			t.Errorf("%s lacks %q", what, w)
		}
	}
}

// Feature 5: notice board (public, idle baseline).
func TestNoticeBoard(t *testing.T) {
	ts, db := newTestServer(t)
	c := newClient(t, ts)
	code, _, body := c.get("/")
	if code != 200 {
		t.Fatalf("/ = %d", code)
	}
	mustContain(t, "notice board", body, "Notice Board", "Halden College of Engineering", `/static/crest.svg`, "Log in")
	if n := strings.Count(body, `<a href="/notices/`); n != 20 {
		t.Errorf("%d entries, want 20", n)
	}
	var newest string
	db.QueryRow(`SELECT title FROM notices ORDER BY posted DESC, id DESC LIMIT 1`).Scan(&newest)
	mustContain(t, "notice board", body, newest)

	_, _, notes := c.get("/?kind=note")
	if strings.Contains(notes, "Office of the Principal") {
		t.Error("kind=note shows college notices")
	}
	_, _, one := c.get("/notices/1")
	var title string
	db.QueryRow(`SELECT title FROM notices WHERE id = 1`).Scan(&title)
	mustContain(t, "notice 1", one, title, "Posted")
	for _, p := range []string{"/notices/99999", "/notices/abc", "/nope"} {
		if code, _, _ := c.get(p); code != 404 {
			t.Errorf("%s = %d, want 404", p, code)
		}
	}
	if code, _, css := c.get("/static/style.css"); code != 200 || !strings.Contains(css, "Georgia") {
		t.Errorf("style.css = %d", code)
	}
}

// Feature 1: login (bcrypt).
func TestLogin(t *testing.T) {
	ts, _ := newTestServer(t)
	c := newClient(t, ts)
	code, _, body := c.get("/login")
	mustContain(t, "login form", body, `name="username"`, `type="password"`, "Demo accounts", store.TeacherUser)
	if code != 200 {
		t.Errorf("GET /login = %d", code)
	}

	// Wrong password and unknown user look the same.
	for _, f := range []url.Values{
		{"username": {store.StudentUser(1)}, "password": {"wrong"}},
		{"username": {"nobody"}, "password": {"x"}},
	} {
		code, _, body := c.post("/login", f)
		if code != http.StatusUnauthorized || !strings.Contains(body, "Wrong username or password") {
			t.Errorf("bad login %v: %d", f, code)
		}
	}

	// A protected page sends you to login and back.
	code, loc, _ := c.get("/search?q=exam")
	if code != http.StatusSeeOther || loc != "/login?next=%2Fsearch%3Fq%3Dexam" {
		t.Fatalf("protected page: %d → %q", code, loc)
	}
	code, loc, _ = c.post("/login", url.Values{"username": {store.StudentUser(1)}, "password": {store.StudentPassword}, "next": {"/search?q=exam"}})
	if code != http.StatusSeeOther || loc != "/search?q=exam" {
		t.Fatalf("login with next: %d → %q", code, loc)
	}
	_, _, home := c.get("/")
	mustContain(t, "header after login", home, "(student)", "Log out")
	if strings.Contains(home, `href="/reports"`) {
		t.Error("students see the Reports link")
	}

	// Logout ends the session.
	if code, loc, _ := c.post("/logout", url.Values{}); code != http.StatusSeeOther || loc != "/" {
		t.Errorf("logout: %d → %q", code, loc)
	}
	if code, _, _ := c.get("/attendance"); code != http.StatusSeeOther {
		t.Errorf("after logout /attendance = %d", code)
	}

	// next only redirects inside the site.
	for in, want := range map[string]string{"/reports": "/reports", "//evil.example": "/", "https://evil.example": "/", `/\evil`: "/", "": "/"} {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

// Feature 2: ranked search.
func TestSearch(t *testing.T) {
	ts, db := newTestServer(t)
	c := newClient(t, ts)
	c.login(store.StudentUser(2), store.StudentPassword)

	code, _, body := c.get("/search")
	if code != 200 || strings.Contains(body, "best matches") {
		t.Errorf("empty search: %d", code)
	}
	_, _, body = c.get("/search?q=" + url.QueryEscape("examination timetable"))
	// The page lists the same documents, in the same order, as the default variant
	// (Naive) over the database.
	corpus, _ := search.LoadCorpus(db)
	want := search.Variants()[0].Fn(corpus, "examination timetable", search.DefaultLimit)
	if len(want) == 0 {
		t.Fatal("fixture: no results")
	}
	mustContain(t, "search page", body, fmt.Sprintf("%d best matches", len(want)))
	last := -1
	for _, r := range want {
		i := strings.Index(body, fmt.Sprintf(`href="/notices/%d"`, r.ID))
		if i < 0 || i < last {
			t.Fatalf("result %d missing or out of order", r.ID)
		}
		last = i
	}
	_, _, none := c.get("/search?q=zzzqqq")
	mustContain(t, "no results", none, "No results for")
}

// The S8a seam: the handlers call whatever variant the registry holds, read on every
// request, so a swap applies to the next request.
func TestRegistrySeam(t *testing.T) {
	calls := 0
	probe := func(c *search.Corpus, q string, limit int) []search.Result {
		calls++
		return []search.Result{{Doc: search.Doc{ID: 7, Title: fmt.Sprintf("VARIANT-%s-%d-%d", q, limit, len(c.Docs))}, Score: 1}}
	}
	reg := NewRegistry()
	reg.Search = variant.NewSlot("search", "Search ranking", EndpointSearch,
		append(search.Variants(), variant.Variant[search.RankFunc]{Name: "probe", Label: "Probe", Kind: variant.KindBaseline, Fn: probe})...)
	ts, _, srv := newTestServerWith(t, reg, Options{})
	c := newClient(t, ts)
	c.login(store.TeacherUser, store.TeacherPassword)
	if _, _, body := c.get("/search?q=probe"); calls != 0 || strings.Contains(body, "VARIANT") {
		t.Fatal("probe ran before it was selected")
	}
	reg.Search.Set("probe")
	_, _, body := c.get("/search?q=probe")
	if calls != 1 || !strings.Contains(body, fmt.Sprintf("VARIANT-probe-20-%d", store.NoticeCount+store.NoteCount)) {
		t.Errorf("registry variant not used (calls %d)", calls)
	}
	if n := srv.served(EndpointSearch)(); n != 2 {
		t.Errorf("search counter %d, want 2", n)
	}
	// Report: the batched page is the row-by-row page.
	_, _, rowByRow := c.get("/reports/college")
	reg.Report.Set("batched")
	_, _, batched := c.get("/reports/college")
	if rowByRow != batched || !strings.Contains(batched, "College attendance report") {
		t.Error("batched report page differs from row-by-row")
	}
	if srv.served(EndpointReport)() != 2 || srv.served("nope")() != 0 || srv.hot.busy(EndpointReport)() <= 0 || srv.hot.busy("nope")() != 0 {
		t.Errorf("report counter %d", srv.served(EndpointReport)())
	}
}

func TestPick(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Pick("search=optimized,report=batched"); err != nil {
		t.Fatal(err)
	}
	if s, r, l := reg.Search.Active().Name, reg.Report.Active().Name, reg.Login.Active().Name; s != "optimized" || r != "batched" || l != "standard" {
		t.Errorf("search %s, report %s, login %s", s, r, l)
	}
	for versions, want := range map[string]string{
		"":            "",
		"search=fast": `search has no version "fast": want naive, optimized`,
		"search":      `search has no version ""`,
		"swim=fast":   `"swim" has no versions: want notices, login, search, attendance, report`,
	} {
		if err := reg.Pick(versions); (err == nil) != (want == "") || err != nil && !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%q: %v, want %q", versions, err, want)
		}
	}
}

// Feature 3: roll-call attendance (staff marks, student checks in).
func TestAttendance(t *testing.T) {
	ts, db := newTestServer(t)
	date := today.Format(time.DateOnly)

	// Student: summary and check-in to one of their own courses.
	st := newClient(t, ts)
	st.login(store.StudentUser(3), store.StudentPassword)
	var sid, own, other int
	db.QueryRow(`SELECT s.id FROM students s JOIN users u ON u.id = s.user_id WHERE u.username = ?`, store.StudentUser(3)).Scan(&sid)
	db.QueryRow(`SELECT course_id FROM enrollments WHERE student_id = ? ORDER BY course_id LIMIT 1`, sid).Scan(&own)
	db.QueryRow(`SELECT id FROM courses WHERE id NOT IN (SELECT course_id FROM enrollments WHERE student_id = ?) LIMIT 1`, sid).Scan(&other)
	code, _, body := st.get("/attendance")
	mustContain(t, "student attendance", body, "My Attendance", "Mark present", "/ 24", `<tr data-course="`) // data-course: the load generator's check-in targets
	if code != 200 {
		t.Errorf("student /attendance = %d", code)
	}
	code, loc, _ := st.post("/attendance/checkin", url.Values{"course": {fmt.Sprint(own)}})
	if code != http.StatusSeeOther || !strings.HasPrefix(loc, "/attendance?flash=") {
		t.Fatalf("check-in: %d → %q", code, loc)
	}
	var present int
	db.QueryRow(`SELECT present FROM attendance WHERE course_id = ? AND student_id = ? AND date = ?`, own, sid, date).Scan(&present)
	if present != 1 {
		t.Error("check-in not stored")
	}
	if code, _, _ := st.post("/attendance/checkin", url.Values{"course": {fmt.Sprint(other)}}); code != 400 {
		t.Errorf("check-in to another course = %d", code)
	}
	if code, _, _ := st.get(fmt.Sprintf("/attendance/%d", own)); code != 403 {
		t.Errorf("student roll call = %d, want 403", code)
	}

	// Teacher: roll call for a course, two absentees.
	te := newClient(t, ts)
	te.login(store.TeacherUser, store.TeacherPassword)
	_, _, list := te.get("/attendance")
	mustContain(t, "staff attendance", list, "Roll Call", "Take roll call")
	roster, _ := attendance.Roster(db, own, date)
	form := url.Values{"date": {date}}
	for _, e := range roster[2:] {
		form.Add("present", fmt.Sprint(e.StudentID))
	}
	code, loc, _ = te.post(fmt.Sprintf("/attendance/%d", own), form)
	if code != http.StatusSeeOther || !strings.Contains(loc, url.QueryEscape(fmt.Sprintf("%d of %d present", len(roster)-2, len(roster)))) {
		t.Fatalf("save roll call: %d → %q", code, loc)
	}
	after, _ := attendance.Roster(db, own, date)
	for i, e := range after {
		if !e.Marked || e.Present != (i >= 2) {
			t.Errorf("entry %d = %+v", i, e)
		}
	}
	_, _, sheet := te.get(fmt.Sprintf("/attendance/%d?date=%s", own, date))
	mustContain(t, "roll call sheet", sheet, after[0].RollNo, `name="present"`, "Save roll call")
	for p, want := range map[string]int{"/attendance/999": 404, "/attendance/x": 404, fmt.Sprintf("/attendance/%d?date=1-2-3", own): 400} {
		if code, _, _ := te.get(p); code != want {
			t.Errorf("%s = %d, want %d", p, code, want)
		}
	}
}

// A page of another site can't change anything with the cookie of somebody who is signed in, or
// sign them in as somebody else. "Same site" isn't enough: that is any port of this computer.
func TestOtherSites(t *testing.T) {
	ts, db := newTestServer(t)
	st := newClient(t, ts)
	st.login(store.StudentUser(3), store.StudentPassword)
	var course int
	db.QueryRow(`SELECT course_id FROM enrollments e JOIN students s ON s.id = e.student_id JOIN users u ON u.id = s.user_id
		WHERE u.username = ? ORDER BY course_id LIMIT 1`, store.StudentUser(3)).Scan(&course)
	ask := func(method, path string, form url.Values, header, value string) (int, string) {
		req, _ := http.NewRequest(method, st.base+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if header != "" {
			req.Header.Set(header, value)
		}
		resp, err := st.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	checkIn := url.Values{"course": {fmt.Sprint(course)}}
	for _, from := range [][2]string{{"Sec-Fetch-Site", "cross-site"}, {"Sec-Fetch-Site", "same-site"}, {"Origin", "https://evil.example"}, {"Origin", "null"}} {
		for path, form := range map[string]url.Values{
			"/attendance/checkin": checkIn,
			"/login":              {"username": {store.StudentUser(4)}, "password": {store.StudentPassword}},
			"/logout":             nil,
		} {
			if code, body := ask("POST", path, form, from[0], from[1]); code != http.StatusForbidden || !strings.Contains(body, "another site") {
				t.Errorf("%s: %s, POST %s: %d", from[0], from[1], path, code)
			}
		}
		if code, _ := ask("GET", "/attendance", nil, from[0], from[1]); code != http.StatusOK {
			t.Errorf("%s: %s, a link to a page: %d", from[0], from[1], code)
		}
	}
	marked := 0
	db.QueryRow(`SELECT count(*) FROM attendance WHERE date = ? AND present = 1 AND course_id = ?`, today.Format(time.DateOnly), course).Scan(&marked)
	if _, body := ask("GET", "/attendance", nil, "", ""); marked != 0 || !strings.Contains(body, "My Attendance") {
		t.Errorf("refused requests marked %d students, or signed the student out", marked)
	}
	for _, from := range [][2]string{{"Sec-Fetch-Site", "same-origin"}, {"Origin", ts.URL}, {"", ""}} {
		if code, _ := ask("POST", "/attendance/checkin", checkIn, from[0], from[1]); code != http.StatusSeeOther {
			t.Errorf("%q %q: the check-in of this site's own page: %d", from[0], from[1], code)
		}
	}
}

// Feature 4: reports with charts.
func TestReports(t *testing.T) {
	ts, _ := newTestServer(t)
	st := newClient(t, ts)
	st.login(store.StudentUser(1), store.StudentPassword)
	for _, p := range []string{"/reports", "/reports/college", "/reports/course/1"} {
		if code, _, _ := st.get(p); code != 403 {
			t.Errorf("student %s = %d, want 403", p, code)
		}
	}

	ad := newClient(t, ts)
	ad.login(store.AdminUser, store.AdminPassword)
	_, _, idx := ad.get("/reports")
	mustContain(t, "reports index", idx, "College report", `/reports/course/1"`)

	code, _, course := ad.get("/reports/course/1")
	if code != 200 {
		t.Fatalf("course report = %d", code)
	}
	mustContain(t, "course report", course, "attendance report", "<svg", "Attendance by class day", "Students by attendance range", "Roll number")
	if n := strings.Count(course, "<rect "); n != store.ClassDays+6 {
		t.Errorf("course report has %d bars, want %d", n, store.ClassDays+6)
	}

	code, _, college := ad.get("/reports/college")
	if code != 200 {
		t.Fatalf("college report = %d", code)
	}
	mustContain(t, "college report", college, "College attendance report", "Average attendance by course", "In shortage")
	if n := strings.Count(college, "<rect "); n != store.ClassDays+6+store.CourseCount {
		t.Errorf("college report has %d bars", n)
	}
	for _, p := range []string{"/reports/course/999", "/reports/course/0", "/reports/course/x"} {
		if code, _, _ := ad.get(p); code != 404 {
			t.Errorf("%s = %d, want 404", p, code)
		}
	}
}

func TestShortenAndCharts(t *testing.T) {
	if got := shorten("Hello, world. More text", 12); got != "Hello, world…" {
		t.Errorf("shorten = %q", got)
	}
	if got := shorten("short", 12); got != "short" {
		t.Errorf("shorten = %q", got)
	}
	for n, want := range map[int]float64{0: 10, 7: 10, 11: 20, 45: 50, 51: 100, 999: 1000} {
		if got := niceMax(n); got != want {
			t.Errorf("niceMax(%d) = %v, want %v", n, got, want)
		}
	}
	if c := dailyChart(nil); len(c.Bars) != 0 {
		t.Error("empty chart has bars")
	}
	c := histogramChart([]int{1, 2, 3, 4, 5, 6})
	if len(c.Bars) != 6 || !c.Bars[3].Low || c.Bars[4].Low || c.Tilt {
		t.Errorf("histogram chart = %+v", c.Bars)
	}
}

// An unknown page gets the portal's own 404 page (with the menu and a way back),
// and the path in it is escaped.
func TestNotFoundPage(t *testing.T) {
	ts, _ := newTestServer(t)
	resp, err := http.Get(ts.URL + "/no-such-page%3Cb%3E")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d", resp.StatusCode)
	}
	for _, want := range []string{"There is no page at /no-such-page&lt;b&gt;", "Return to the Notice Board", `href="/search"`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("404 page lacks %q", want)
		}
	}
}
