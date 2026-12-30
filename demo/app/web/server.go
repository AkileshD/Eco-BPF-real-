// Package web is On Campus's HTTP layer: routes, handlers and server-rendered pages.
//
// Handlers stay thin: each feature's work is in its own package's hot function
// (the notice board, password check, search ranking, check-in and report builder,
// plus attendance.Mark), so EcoBPF shows them as separate frames. Handlers call
// whichever variant the Registry holds (see registry.go); the Staff Room
// (staffroom.go) switches it.
package web

import (
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/attendance"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/auth"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/compare"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/notices"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/report"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/search"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/store"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// Options configure a Server. Zero values get the defaults noted.
type Options struct {
	// Energy is EcoBPF's read-only API (an *api.Client); nil means "not configured".
	// EcoBPF never controls the app: the Staff Room only reads joules from it.
	Energy    compare.EnergyAPI
	EnergyURL string // shown in the Staff Room
	BaseURL   string // the app's own URL, for the built-in load (Traffic)
	Students  int    // students in the seeded database (default store.DefaultStudents)
	Cost      int    // bcrypt cost of the seeded hashes (default auth.DefaultCost)
	Seed      uint64 // data seed, reused by reseeds
}

// Server serves On Campus.
type Server struct {
	db       *sql.DB
	sessions *auth.Sessions
	reg      *Registry
	pages    map[string]*template.Template
	now      func() time.Time // tests fix "today"
	opts     Options

	corpus atomic.Pointer[search.Corpus] // rebuilt on reseed
	hot    hotCounters                   // requests served per endpoint (Compare)

	// Knobs (Staff Room).
	cost       atomic.Int32 // bcrypt cost of the stored hashes
	limit      atomic.Int32 // search result count
	courseOnly atomic.Bool  // built-in load pulls course reports, not college ones
	students   atomic.Int32 // seeded students

	// A reseed sets reseeding (new requests get 503) and takes gate for writing
	// (waits for requests in flight). Every other request holds gate for reading.
	reseeding atomic.Bool
	gate      sync.RWMutex

	origins http.CrossOriginProtection
	staff   staffRoom
	swaps   swapLog // variant swaps, for the status endpoint
}

const sessionCookie = "oncampus_session"

// New returns a Server over a seeded database. Every request calls the variant the
// registry holds at that moment.
func New(db *sql.DB, reg *Registry, opts Options) (*Server, error) {
	pages, err := parsePages()
	if err != nil {
		return nil, err
	}
	if opts.Students <= 0 {
		opts.Students = store.DefaultStudents
	}
	if opts.Cost <= 0 {
		opts.Cost = auth.DefaultCost
	}
	corpus, err := search.LoadCorpus(db)
	if err != nil {
		return nil, err
	}
	s := &Server{db: db, sessions: auth.NewSessions(), reg: reg, pages: pages, now: time.Now, opts: opts, hot: newHotCounters()}
	s.corpus.Store(corpus)
	s.cost.Store(int32(opts.Cost))
	s.limit.Store(search.DefaultLimit)
	s.students.Store(int32(opts.Students))
	s.staff.traffic = defaultTraffic()
	return s, nil
}

// pageNames are the page templates; each is parsed together with base.html.
var pageNames = []string{"notices", "notice", "login", "search", "attendance_student", "attendance_staff", "rollcall", "reports", "report", "error"}

var funcs = template.FuncMap{
	"pct":   func(p float64) string { return strconv.FormatFloat(p, 'f', 1, 64) + "%" },
	"short": func(s string, n int) string { return shorten(s, n) },
	"day": func(d string) string {
		t, err := time.Parse(time.DateOnly, d)
		if err != nil {
			return d
		}
		return t.Format("2 Jan 2006")
	},
	"staff": func(u *auth.User) bool { return u != nil && u.Role != store.RoleStudent },
	"admin": func(u *auth.User) bool { return u != nil && u.Role == store.RoleAdmin },
	"low":   func(p float64) bool { return p < report.ShortageBelow },
	"inc":   func(i int) int { return i + 1 },
}

func parsePages() (map[string]*template.Template, error) {
	pages := map[string]*template.Template{}
	for _, name := range pageNames {
		t, err := template.New(name).Funcs(funcs).ParseFS(templateFS, "templates/base.html", "templates/"+name+".html")
		if err != nil {
			return nil, err
		}
		pages[name] = t
	}
	return pages, nil
}

// Handler returns the routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))

	mux.HandleFunc("GET /{$}", s.noticeBoard)
	mux.HandleFunc("GET /notices/{id}", s.notice)
	mux.HandleFunc("GET /login", s.loginForm)
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("GET /search", s.requireLogin(s.search))
	mux.HandleFunc("GET /attendance", s.requireLogin(s.attendance))
	mux.HandleFunc("POST /attendance/checkin", s.requireLogin(s.checkIn))
	mux.HandleFunc("GET /attendance/{course}", s.requireStaff(s.rollCall))
	mux.HandleFunc("POST /attendance/{course}", s.requireStaff(s.saveRollCall))
	mux.HandleFunc("GET /reports", s.requireStaff(s.reports))
	mux.HandleFunc("GET /reports/college", s.requireStaff(s.collegeReport))
	mux.HandleFunc("GET /reports/course/{id}", s.requireStaff(s.courseReport))
	s.staffRoutes(mux)
	// Any other GET gets the portal's own "not found" page (header, menu, a way back)
	// instead of Go's bare "404 page not found".
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, http.StatusNotFound, "There is no page at "+r.URL.Path+". It may have moved, or the link is wrong.")
	})
	return s.sameSite(s.gated(mux))
}

// sameSite refuses every change that a page of another site asks for. The browser would send
// it with the cookie of whoever is signed in here. Reading is fine: another site can link to a
// page, but it never sees the answer.
func (s *Server) sameSite(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch err := s.origins.Check(r); {
		case err == nil:
			h.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/staff-room/api/"):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Request from another site refused."})
		default:
			s.fail(w, r, http.StatusForbidden, "This request came from a page of another site, so nothing was changed.")
		}
	})
}

// gated answers 503 while a reseed runs, and otherwise holds the gate for reading
// while the request runs. The Staff Room and static files are never gated: they
// must keep working to show the reseed's progress.
func (s *Server) gated(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/staff-room") || strings.HasPrefix(r.URL.Path, "/static/") {
			h.ServeHTTP(w, r)
			return
		}
		if s.reseeding.Load() {
			w.Header().Set("Retry-After", "5")
			s.fail(w, r, http.StatusServiceUnavailable, "On Campus is reloading its data. Please try again in a moment.")
			return
		}
		s.gate.RLock()
		defer s.gate.RUnlock()
		h.ServeHTTP(w, r)
	})
}

// served returns the request counter of an endpoint (see Endpoints).
func (s *Server) served(endpoint string) func() uint64 { return s.hot.count(endpoint) }

// page is what every template gets.
type page struct {
	Title string
	User  *auth.User
	Flash string
	Today string
	Data  any
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name, title string, data any) {
	p := page{Title: title, User: s.user(r), Flash: r.URL.Query().Get("flash"), Today: s.today(), Data: data}
	var b strings.Builder
	if err := s.pages[name].ExecuteTemplate(&b, "base", p); err != nil {
		log.Printf("render %s: %v", name, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprint(w, b.String())
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, status int, msg string) {
	s.render(w, r, status, "error", http.StatusText(status), msg)
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
	s.fail(w, r, http.StatusInternalServerError, "Something went wrong. Please try again.")
}

func (s *Server) today() string { return s.now().Format(time.DateOnly) }

// user returns the logged-in user, or nil.
func (s *Server) user(r *http.Request) *auth.User {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	u, ok := s.sessions.Get(c.Value)
	if !ok {
		return nil
	}
	return &u
}

func (s *Server) requireLogin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.user(r) == nil {
			http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		h(w, r)
	}
}

func (s *Server) requireStaff(h http.HandlerFunc) http.HandlerFunc {
	return s.requireLogin(func(w http.ResponseWriter, r *http.Request) {
		if s.user(r).Role == store.RoleStudent {
			s.fail(w, r, http.StatusForbidden, "This page is for teaching staff only.")
			return
		}
		h(w, r)
	})
}

// redirectFlash redirects to path with a one-line message shown on the next page.
func redirectFlash(w http.ResponseWriter, r *http.Request, path, msg string) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	http.Redirect(w, r, path+sep+"flash="+url.QueryEscape(msg), http.StatusSeeOther)
}

// --- Notice board (idle baseline) ---

func (s *Server) noticeBoard(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	if kind != store.KindNotice && kind != store.KindNote {
		kind = ""
	}
	latest := s.reg.Notices.Get() // the active variant, read once per request
	start := time.Now()
	list, err := latest(s.db, kind, notices.PageSize)
	s.hot.done(EndpointNotices, start)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "notices", "Notice Board", struct {
		Kind    string
		Notices []notices.Notice
	}{kind, list})
}

func (s *Server) notice(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "No such notice.")
		return
	}
	n, err := notices.Get(s.db, id)
	if errors.Is(err, sql.ErrNoRows) {
		s.fail(w, r, http.StatusNotFound, "No such notice.")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "notice", n.Title, n)
}

// --- Login (bcrypt spike) ---

type loginData struct {
	Next, Username, Error string
	Accounts              [][2]string
}

func (s *Server) demoAccounts() [][2]string {
	return [][2]string{
		{store.StudentUser(1) + " … " + store.StudentUser(int(s.students.Load())), store.StudentPassword},
		{store.TeacherUser, store.TeacherPassword},
		{store.AdminUser, store.AdminPassword},
	}
}

func (s *Server) loginForm(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "login", "Log in", loginData{Next: safeNext(r.URL.Query().Get("next")), Accounts: s.demoAccounts()})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	username := strings.TrimSpace(r.FormValue("username"))
	next := safeNext(r.FormValue("next"))
	check := s.reg.Login.Get() // the active variant, read once per request
	start := time.Now()
	u, err := auth.LoginWith(s.db, username, r.FormValue("password"), check)
	if err == nil {
		s.hot.done(EndpointLogin, start)
	}
	if errors.Is(err, auth.ErrBadLogin) {
		s.render(w, r, http.StatusUnauthorized, "login", "Log in",
			loginData{Next: next, Username: username, Error: "Wrong username or password.", Accounts: s.demoAccounts()})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: s.sessions.Start(u), Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.sessions.End(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// safeNext keeps redirects on this site (a local path, not //host or a URL).
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return "/"
	}
	return next
}

// --- Search (medium) ---

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	var results []search.Result
	if q != "" {
		rank := s.reg.Search.Get() // the active variant, read once per request
		start := time.Now()
		results = rank(s.corpus.Load(), q, int(s.limit.Load()))
		s.hot.done(EndpointSearch, start)
	}
	s.render(w, r, http.StatusOK, "search", "Search", struct {
		Query   string
		Results []search.Result
	}{q, results})
}

// --- Attendance (light) ---

func (s *Server) attendance(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	if u.Role == store.RoleStudent {
		sum, err := attendance.StudentSummary(s.db, u.StudentID, s.today())
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.render(w, r, http.StatusOK, "attendance_student", "My Attendance", sum)
		return
	}
	courses, err := attendance.Courses(s.db)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "attendance_staff", "Roll Call", courses)
}

func (s *Server) checkIn(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	cid, err := strconv.Atoi(r.FormValue("course"))
	if u.Role != store.RoleStudent || err != nil {
		s.fail(w, r, http.StatusBadRequest, "Only students can check in, to one of their own courses.")
		return
	}
	checkIn := s.reg.Attendance.Get() // the active variant, read once per request
	start := time.Now()
	err = checkIn(s.db, u.StudentID, cid, s.today())
	if err == nil {
		s.hot.done(EndpointAttendance, start)
	}
	if errors.Is(err, attendance.ErrNotEnrolled) {
		s.fail(w, r, http.StatusBadRequest, "You are not enrolled in that course.")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	redirectFlash(w, r, "/attendance", "Marked present for today.")
}

// courseAndDate reads the {course} path value and the date parameter (default today).
func (s *Server) courseAndDate(w http.ResponseWriter, r *http.Request) (attendance.Course, string, bool) {
	id, err := strconv.Atoi(r.PathValue("course"))
	var c attendance.Course
	if err == nil {
		c, err = attendance.GetCourse(s.db, id)
	}
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "No such course.")
		return c, "", false
	}
	date := r.FormValue("date")
	if date == "" {
		date = s.today()
	}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		s.fail(w, r, http.StatusBadRequest, "Dates are written YYYY-MM-DD.")
		return c, "", false
	}
	return c, date, true
}

func (s *Server) rollCall(w http.ResponseWriter, r *http.Request) {
	c, date, ok := s.courseAndDate(w, r)
	if !ok {
		return
	}
	entries, err := attendance.Roster(s.db, c.ID, date)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "rollcall", "Roll Call: "+c.Code, struct {
		Course  attendance.Course
		Date    string
		Entries []attendance.Entry
	}{c, date, entries})
}

func (s *Server) saveRollCall(w http.ResponseWriter, r *http.Request) {
	c, date, ok := s.courseAndDate(w, r)
	if !ok {
		return
	}
	present := map[int]bool{}
	for _, v := range r.PostForm["present"] {
		if id, err := strconv.Atoi(v); err == nil {
			present[id] = true
		}
	}
	n, err := attendance.Mark(s.db, c.ID, date, present)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	redirectFlash(w, r, fmt.Sprintf("/attendance/%d?date=%s", c.ID, date),
		fmt.Sprintf("Roll call saved: %d of %d present.", n, c.Enrolled))
}

// --- Reports (heavy) ---

func (s *Server) reports(w http.ResponseWriter, r *http.Request) {
	courses, err := attendance.Courses(s.db)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "reports", "Attendance Reports", courses)
}

func (s *Server) collegeReport(w http.ResponseWriter, r *http.Request) {
	s.showReport(w, r, report.Scope{})
}

func (s *Server) courseReport(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		s.fail(w, r, http.StatusNotFound, "No such course.")
		return
	}
	s.showReport(w, r, report.Scope{CourseID: id})
}

// reportView is a report plus its charts.
type reportView struct {
	report.Report
	DailyChart, HistChart, CourseChart BarChart
}

func (s *Server) showReport(w http.ResponseWriter, r *http.Request, scope report.Scope) {
	build := s.reg.Report.Get() // the active variant, read once per request
	start := time.Now()
	rep, err := build(s.db, scope)
	if err == nil {
		s.hot.done(EndpointReport, start)
	}
	if errors.Is(err, sql.ErrNoRows) {
		s.fail(w, r, http.StatusNotFound, "No such course.")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	v := reportView{Report: rep, DailyChart: dailyChart(rep.Daily), HistChart: histogramChart(rep.Histogram)}
	if scope.CourseID == 0 {
		v.CourseChart = courseChart(rep.Courses)
	}
	s.render(w, r, http.StatusOK, "report", rep.Title, v)
}

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimRight(string(r[:n]), " ,.;:") + "…"
}
