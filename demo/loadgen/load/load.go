// Package load is On Campus's load generator, shared by the demo/loadgen CLI and the
// Staff Room's Traffic section.
//
// Fake students read the notice board, log in, search and mark attendance; a teacher pulls attendance
// reports. Each user is a goroutine with its own cookie jar that picks its next action
// from a weighted Mix. Without a rate limit every user sends its next request as soon
// as the last one is answered (a closed loop), which keeps the CPU clearly busy.
package load

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Action is one kind of user request. Stats are kept per action.
type Action string

// The actions, in the order stats are shown.
const (
	Notices    Action = "notices"    // GET / (the notice board)
	Login      Action = "login"      // POST /login (bcrypt: the CPU spike)
	Search     Action = "search"     // GET /search?q=...
	Attendance Action = "attendance" // GET /attendance, then POST /attendance/checkin
	Report     Action = "report"     // teacher: GET /reports/college or /reports/course/{id}
)

// Actions lists every action.
var Actions = []Action{Notices, Login, Search, Attendance, Report}

// Mix holds the relative weights of the actions; 0 turns one off.
type Mix struct {
	Notices, Login, Search, Attendance, Report int
}

// DefaultMix is mostly searches and check-ins, with some notice-board views, logins
// and reports.
var DefaultMix = Mix{Notices: 2, Login: 1, Search: 5, Attendance: 3, Report: 1}

// Weight returns the weight of a.
func (m Mix) Weight(a Action) int {
	switch a {
	case Notices:
		return m.Notices
	case Login:
		return m.Login
	case Search:
		return m.Search
	case Attendance:
		return m.Attendance
	case Report:
		return m.Report
	}
	return 0
}

func (m Mix) total() int { return m.Notices + m.Login + m.Search + m.Attendance + m.Report }

// String is the -mix flag form: "notices=2,login=1,search=5,attendance=3,report=1".
func (m Mix) String() string {
	parts := make([]string, len(Actions))
	for i, a := range Actions {
		parts[i] = fmt.Sprintf("%s=%d", a, m.Weight(a))
	}
	return strings.Join(parts, ",")
}

// ParseMix reads the -mix flag form. Actions left out get weight 0.
func ParseMix(s string) (Mix, error) {
	var m Mix
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if !ok || err != nil || n < 0 {
			return m, fmt.Errorf("load: bad mix entry %q (want action=weight, weight ≥ 0)", part)
		}
		switch Action(strings.TrimSpace(k)) {
		case Notices:
			m.Notices = n
		case Login:
			m.Login = n
		case Search:
			m.Search = n
		case Attendance:
			m.Attendance = n
		case Report:
			m.Report = n
		default:
			return m, fmt.Errorf("load: unknown action %q (notices, login, search, attendance, report)", k)
		}
	}
	if m.total() == 0 {
		return m, errors.New("load: the mix has no action with a weight above 0")
	}
	return m, nil
}

// Report scopes.
const (
	ScopeCollege = "college"
	ScopeCourse  = "course"
)

// Defaults.
const (
	DefaultUsers    = 4
	DefaultStudents = 500
	courses         = 20 // On Campus seeds 20 courses (ids 1..20)
)

// Config describes a load.
type Config struct {
	BaseURL     string  // On Campus, e.g. http://127.0.0.1:8080
	Users       int     // concurrent fake students (default DefaultUsers)
	Mix         Mix     // zero value = DefaultMix
	Rate        float64 // total requests per second over all users; 0 = no limit
	Students    int     // seeded students to log in as (s0001..); default 500
	ReportScope string  // ScopeCollege (default) or ScopeCourse
	Seed        uint64  // picks usernames, actions and queries; same seed, same sequence per user
	// Client is the transport (tests); nil means a pooled client with a 60 s timeout.
	// Each user still gets its own cookie jar.
	Client *http.Client
}

func (c Config) withDefaults() (Config, error) {
	if c.BaseURL == "" {
		return c, errors.New("load: no base URL")
	}
	if _, err := url.Parse(c.BaseURL); err != nil {
		return c, err
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if c.Users <= 0 {
		c.Users = DefaultUsers
	}
	if c.Mix.total() == 0 {
		c.Mix = DefaultMix
	}
	if c.Students <= 0 {
		c.Students = DefaultStudents
	}
	if c.Rate < 0 {
		c.Rate = 0
	}
	switch c.ReportScope {
	case "":
		c.ReportScope = ScopeCollege
	case ScopeCollege, ScopeCourse:
	default:
		return c, fmt.Errorf("load: report scope %q (want %s or %s)", c.ReportScope, ScopeCollege, ScopeCourse)
	}
	if c.Client == nil {
		c.Client = &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{
			MaxIdleConns: 4 * c.Users, MaxIdleConnsPerHost: 4 * c.Users, IdleConnTimeout: 30 * time.Second}}
	}
	return c, nil
}

// Runner is a running load. Stop it with Stop.
type Runner struct {
	cfg    Config
	stats  *recorder
	cancel context.CancelFunc
	done   chan struct{}
}

// Start begins the load in the background. It runs until Stop or ctx ends.
func Start(ctx context.Context, cfg Config) (*Runner, error) {
	cfg, err := cfg.withDefaults()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	r := &Runner{cfg: cfg, stats: newRecorder(time.Now), cancel: cancel, done: make(chan struct{})}
	var tokens <-chan time.Time
	if cfg.Rate > 0 {
		t := time.NewTicker(time.Duration(float64(time.Second) / cfg.Rate))
		go func() { <-ctx.Done(); t.Stop() }()
		tokens = t.C
	}
	var wg sync.WaitGroup
	for i := 0; i < cfg.Users; i++ {
		u := newUser(cfg, i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			u.run(ctx, tokens, r.stats)
		}()
	}
	go func() { wg.Wait(); close(r.done) }()
	return r, nil
}

// Stop ends the load and waits for every user to finish its request.
func (r *Runner) Stop() {
	r.cancel()
	<-r.done
}

// Done is closed when every user has stopped.
func (r *Runner) Done() <-chan struct{} { return r.done }

// Config is the configuration in use (defaults filled in).
func (r *Runner) Config() Config { return r.cfg }

// Stats returns the counts so far.
func (r *Runner) Stats() Stats { return r.stats.snapshot() }

// user is one fake student, with a teacher session for report actions.
type user struct {
	cfg              Config
	rng              *rand.Rand
	username         string
	student, teacher *http.Client // own cookie jars, shared transport
	teacherIn        bool
}

func newUser(cfg Config, i int) *user {
	rng := rand.New(rand.NewPCG(cfg.Seed, uint64(i)+1))
	n := 1 + (i*7919+rng.IntN(cfg.Students))%cfg.Students
	client := func() *http.Client {
		jar, _ := cookiejar.New(nil)
		return &http.Client{Jar: jar, Transport: cfg.Client.Transport, Timeout: cfg.Client.Timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &user{cfg: cfg, rng: rng, username: fmt.Sprintf("s%04d", n), student: client(), teacher: client()}
}

func (u *user) run(ctx context.Context, tokens <-chan time.Time, rec *recorder) {
	loggedIn := false
	for ctx.Err() == nil {
		if tokens != nil {
			select {
			case <-tokens:
			case <-ctx.Done():
				return
			}
		}
		a := Login
		if loggedIn {
			a = u.pick()
		}
		start := time.Now()
		err := u.do(ctx, a)
		if ctx.Err() != nil {
			return // stopped mid-request: not an app error
		}
		rec.add(a, time.Since(start), err)
		if a == Login {
			loggedIn = err == nil
		}
		if errors.Is(err, errLoggedOut) {
			loggedIn = false // the app restarted or reseeded: log in again
		}
		if err != nil && a == Login {
			// Back off a little so a down app is not hammered.
			select {
			case <-time.After(200 * time.Millisecond):
			case <-ctx.Done():
			}
		}
	}
}

// pick chooses the next action by weight.
func (u *user) pick() Action {
	n := u.rng.IntN(u.cfg.Mix.total())
	for _, a := range Actions {
		if n < u.cfg.Mix.Weight(a) {
			return a
		}
		n -= u.cfg.Mix.Weight(a)
	}
	return Search // unreachable
}

var errLoggedOut = errors.New("load: session gone (redirected to /login)")

func (u *user) do(ctx context.Context, a Action) error {
	switch a {
	case Notices:
		_, err := u.get(ctx, u.student, "/")
		return err
	case Login:
		return u.login(ctx, u.student, u.username, "student")
	case Search:
		_, err := u.get(ctx, u.student, "/search?q="+url.QueryEscape(queries[u.rng.IntN(len(queries))]))
		return err
	case Attendance:
		body, err := u.get(ctx, u.student, "/attendance")
		if err != nil {
			return err
		}
		// Any of the student's courses: a check-in is an upsert, so checking in again
		// is the same work, and the action never runs dry (a student would otherwise be
		// present everywhere after a few check-ins, and a check-in race would see none).
		ids := courseRow.FindAllStringSubmatch(body, -1)
		if len(ids) == 0 {
			return nil // enrolled in nothing
		}
		return u.post(ctx, u.student, "/attendance/checkin", url.Values{"course": {ids[u.rng.IntN(len(ids))][1]}}, "/attendance")
	case Report:
		if !u.teacherIn {
			if err := u.login(ctx, u.teacher, "teacher", "teacher"); err != nil {
				return err
			}
			u.teacherIn = true
		}
		path := "/reports/college"
		if u.cfg.ReportScope == ScopeCourse {
			path = fmt.Sprintf("/reports/course/%d", 1+u.rng.IntN(courses))
		}
		_, err := u.get(ctx, u.teacher, path)
		if errors.Is(err, errLoggedOut) {
			u.teacherIn = false
		}
		return err
	}
	return fmt.Errorf("load: unknown action %q", a)
}

// courseRow finds the course rows on a student's attendance page.
var courseRow = regexp.MustCompile(`data-course="(\d+)"`)

func (u *user) login(ctx context.Context, c *http.Client, name, pw string) error {
	return u.post(ctx, c, "/login", url.Values{"username": {name}, "password": {pw}}, "/")
}

// get fetches path and expects 200.
func (u *user) get(ctx context.Context, c *http.Client, path string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.cfg.BaseURL+path, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode == http.StatusSeeOther && strings.HasPrefix(resp.Header.Get("Location"), "/login") {
		return "", errLoggedOut
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: %s", path, resp.Status)
	}
	return string(body), nil
}

// post submits a form and expects a 303 redirect to a path starting with want.
func (u *user) post(ctx context.Context, c *http.Client, path string, form url.Values, want string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.cfg.BaseURL+path, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if resp.StatusCode == http.StatusSeeOther && strings.HasPrefix(loc, "/login") {
		return errLoggedOut
	}
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(loc, want) {
		return fmt.Errorf("POST %s: %s", path, resp.Status)
	}
	return nil
}

// queries are what fake students search for: course topics and notice subjects that
// the seeded notice board contains, plus a few that match nothing.
var queries = []string{
	"binary trees", "hashing", "deadlocks", "paging", "normalization", "TCP congestion", "register allocation",
	"Fourier transform", "flip-flops", "Karnaugh maps", "modulation", "CMOS layout", "filters amplifiers",
	"Carnot cycle", "Bernoulli equation", "welding casting", "heat convection", "turbines boilers",
	"beams trusses", "soil compaction", "traffic flow", "cement curing", "retaining walls drainage",
	"examination timetable", "library hours", "placement drive", "scholarship applications", "fee payment deadline",
	"sports meet", "guest lecture", "hostel mess", "blood donation", "internship", "project review",
	"assignment due", "quiz", "tutorial problems", "lecture notes", "identity cards", "quantum chromodynamics",
}
