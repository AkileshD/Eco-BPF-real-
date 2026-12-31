package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/auth"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/compare"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/search"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/store"
	"github.com/AkileshD/Eco-BPF-real-/demo/loadgen/load"
)

// The Staff Room (/staff-room, admin only) is the demo's control desk: pick each
// feature's version, play a scenario, run the built-in load, turn knobs, reseed, and
// Race two versions by joules per request. Joules are only read from EcoBPF's API;
// EcoBPF never controls the app, and the app keeps working when EcoBPF is not running.
//
// M2: the page is one small Preact app (static/staffroom/) over a JSON API under
// /staff-room/api/. GET state returns everything the page shows; each POST changes one
// thing and answers {"message": ...} or {"error": ...}. The page polls state once a
// second, so a change made anywhere (another tab, a Race swapping versions, a reseed
// finishing) shows up by itself.

// Data sizes offered for a reseed.
var dataSizes = []int{500, 5000, 50000}

// Bounds of the inputs.
const (
	maxUsers    = 64
	maxRate     = 10000
	maxLimit    = 100
	maxSettle   = 30
	maxRun      = 120
	maxRounds   = 4
	maxBody     = 1 << 14 // bytes of a POST body
	healthWait  = 800 * time.Millisecond
	busyReseed  = "reseed"
	busyCompare = "race"
)

// minRun is the shortest Race run in seconds (a variable so tests can go faster).
var minRun = 5

// trafficSettings are the built-in load's settings.
type trafficSettings struct {
	Users int
	Mix   load.Mix
	Rate  float64
}

func defaultTraffic() trafficSettings {
	return trafficSettings{Users: load.DefaultUsers, Mix: load.DefaultMix}
}

// staffRoom is the Staff Room's state. One long task (reseed or race) at a time.
type staffRoom struct {
	mu       sync.Mutex
	traffic  trafficSettings
	scenario string       // the scenario the traffic came from; "" after a manual change
	runner   *load.Runner // nil = traffic stopped
	busy     string       // "", busyReseed or busyCompare

	reseed struct {
		Target, Done, Total int
		Started, Finished   time.Time
		Err                 string
	}
	cmp struct {
		Running bool
		Pair    string // "slot:a:b"
		Status  compare.Status
		Result  *compare.Result
		Err     string
		cancel  context.CancelFunc
	}
}

func (s *Server) staffRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /staff-room", s.requireAdmin(s.staffRoomPage))
	mux.HandleFunc("GET "+StatusPath, s.statusJSON) // public, read-only (status.go)
	mux.HandleFunc("GET /staff-room/api/state", s.staffGet(s.apiState))
	mux.HandleFunc("GET /staff-room/api/lanes", s.staffGet(s.apiLanes))
	mux.HandleFunc("GET /staff-room/api/source", s.staffGet(s.apiSource))
	mux.HandleFunc("POST /staff-room/api/variant", s.staffPost(s.apiVariant))
	mux.HandleFunc("POST /staff-room/api/knobs", s.staffPost(s.apiKnobs))
	mux.HandleFunc("POST /staff-room/api/traffic", s.staffPost(s.apiTraffic))
	mux.HandleFunc("POST /staff-room/api/scenario", s.staffPost(s.apiScenario))
	mux.HandleFunc("POST /staff-room/api/reseed", s.staffPost(s.apiReseed))
	mux.HandleFunc("POST /staff-room/api/race", s.staffPost(s.apiRace))
	mux.HandleFunc("POST /staff-room/api/race/cancel", s.staffPost(s.apiRaceCancel))
}

// requireAdmin lets only the admin account in: anyone else who is logged in gets 403.
func (s *Server) requireAdmin(h http.HandlerFunc) http.HandlerFunc {
	return s.requireLogin(func(w http.ResponseWriter, r *http.Request) {
		if s.user(r).Role != store.RoleAdmin {
			s.fail(w, r, http.StatusForbidden, "The Staff Room is for the administrator only.")
			return
		}
		h(w, r)
	})
}

// staffRoomPage serves the page shell; static/staffroom/app.js does the rest.
func (s *Server) staffRoomPage(w http.ResponseWriter, r *http.Request) {
	b, err := fs.ReadFile(staticFS, "static/staffroom/index.html")
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(b)
}

// Close stops the built-in load and any running Race (call it at shutdown).
func (s *Server) Close() {
	s.staff.mu.Lock()
	if s.staff.cmp.cancel != nil {
		s.staff.cmp.cancel()
	}
	r := s.staff.runner
	s.staff.runner = nil
	s.staff.mu.Unlock()
	if r != nil {
		r.Stop()
	}
}

// --- JSON plumbing ---

// apiError is an error the page shows as is, with its HTTP status.
type apiError struct {
	code int
	msg  string
}

func (e apiError) Error() string { return e.msg }

// badInput is a 400: the request asks for something that does not exist or is out
// of range.
func badInput(format string, a ...any) error {
	return apiError{http.StatusBadRequest, fmt.Sprintf(format, a...)}
}

// notNow is a 409: the request is fine but a long task is running.
func notNow(format string, a ...any) error {
	return apiError{http.StatusConflict, fmt.Sprintf(format, a...)}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("staff room: write json: %v", err)
	}
}

// adminAPI checks the session for an API call. Unlike requireAdmin it answers in
// JSON (401 or 403), not with a redirect or an HTML page.
func (s *Server) adminAPI(w http.ResponseWriter, r *http.Request) bool {
	u := s.user(r)
	switch {
	case u == nil:
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Your session ended. Log in as the administrator again."})
		return false
	case u.Role != store.RoleAdmin:
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "The Staff Room is for the administrator only."})
		return false
	}
	return true
}

func (s *Server) staffGet(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.adminAPI(w, r) {
			h(w, r)
		}
	}
}

// staffPost wraps a change. Besides the admin session it needs a JSON body, which no form can
// send.
func (s *Server) staffPost(h func(r *http.Request) (string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.adminAPI(w, r) {
			return
		}
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Send JSON."})
			return
		}
		msg, err := h(r)
		var ae apiError
		switch {
		case errors.As(err, &ae):
			writeJSON(w, ae.code, map[string]string{"error": ae.msg})
		case err != nil:
			log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Something went wrong: " + err.Error()})
		default:
			writeJSON(w, http.StatusOK, map[string]string{"message": msg})
		}
	}
}

// decode reads a JSON body into v; unknown fields are an error (a typo in the page).
func decode(r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBody))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return badInput("Bad request: %v.", err)
	}
	return nil
}

// --- Versions ---

func (s *Server) apiSource(w http.ResponseWriter, r *http.Request) {
	sw := s.reg.Switch(r.URL.Query().Get("slot"))
	if sw != nil {
		for _, v := range sw.Variants() {
			if v.Name == r.URL.Query().Get("variant") {
				writeJSON(w, http.StatusOK, map[string]string{"file": v.File, "func": v.Func, "source": v.Source})
				return
			}
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "No such version."})
}

func (s *Server) apiVariant(r *http.Request) (string, error) {
	var in struct{ Slot, Variant string }
	if err := decode(r, &in); err != nil {
		return "", err
	}
	sw := s.reg.Switch(in.Slot)
	if sw == nil {
		return "", badInput("No feature called %q.", in.Slot)
	}
	s.staff.mu.Lock()
	racing := s.staff.busy == busyCompare
	s.staff.mu.Unlock()
	if racing {
		return "", notNow("A race is running and switches versions itself. Wait for it or stop it.")
	}
	if err := s.setLogged(sw, in.Variant, "staff-room"); err != nil {
		return "", badInput("%s has no version %q.", sw.Label(), in.Variant)
	}
	a := sw.Active()
	return fmt.Sprintf("%s: %s from the next request.", sw.Label(), a.Label), nil
}

// --- Knobs ---

type knobs struct {
	Cost  int    `json:"cost"`
	Limit int    `json:"limit"`
	Scope string `json:"scope"` // load.ScopeCollege or load.ScopeCourse
}

func (s *Server) currentKnobs() knobs {
	k := knobs{Cost: int(s.cost.Load()), Limit: int(s.limit.Load()), Scope: load.ScopeCollege}
	if s.courseOnly.Load() {
		k.Scope = load.ScopeCourse
	}
	return k
}

func (s *Server) apiKnobs(r *http.Request) (string, error) {
	k := s.currentKnobs()
	if err := decode(r, &k); err != nil { // fields left out keep their value
		return "", err
	}
	if k.Cost < auth.MinCost || k.Cost > auth.MaxCost || k.Limit < 1 || k.Limit > maxLimit ||
		(k.Scope != load.ScopeCollege && k.Scope != load.ScopeCourse) {
		return "", badInput("Knobs: password strength %d–%d, results 1–%d, reports per course or for the college.", auth.MinCost, auth.MaxCost, maxLimit)
	}
	s.staff.mu.Lock()
	busy := s.staff.busy
	s.staff.mu.Unlock()
	if busy != "" {
		return "", notNow("A %s is running; change the knobs after it.", busy)
	}
	msgs, err := s.applyKnobs(k)
	if err != nil {
		return "", err
	}
	if len(msgs) == 0 {
		return "Knobs unchanged.", nil
	}
	return "Knobs: " + strings.Join(msgs, ", ") + ".", nil
}

// applyKnobs sets the knobs that differ and says what changed.
func (s *Server) applyKnobs(k knobs) ([]string, error) {
	var msgs []string
	if int32(k.Cost) != s.cost.Load() {
		start := time.Now()
		s.gate.RLock()
		err := store.SetPasswords(s.db, func(pw string) (string, error) { return auth.Hash(pw, k.Cost) })
		s.gate.RUnlock()
		if err != nil {
			return nil, err
		}
		s.cost.Store(int32(k.Cost))
		msgs = append(msgs, fmt.Sprintf("password strength %d (demo passwords rehashed in %v)", k.Cost, time.Since(start).Round(time.Millisecond)))
	}
	if int32(k.Limit) != s.limit.Load() {
		s.limit.Store(int32(k.Limit))
		msgs = append(msgs, fmt.Sprintf("%d search results", k.Limit))
	}
	if courseOnly := k.Scope == load.ScopeCourse; courseOnly != s.courseOnly.Load() {
		s.courseOnly.Store(courseOnly)
		msgs = append(msgs, k.Scope+" reports in the built-in load")
		s.restartTraffic()
	}
	return msgs, nil
}

// --- Traffic ---

func (s *Server) loadConfig(t trafficSettings) load.Config {
	scope := load.ScopeCollege
	if s.courseOnly.Load() {
		scope = load.ScopeCourse
	}
	return load.Config{BaseURL: s.opts.BaseURL, Users: t.Users, Mix: t.Mix, Rate: t.Rate,
		Students: int(s.students.Load()), ReportScope: scope, Seed: uint64(time.Now().UnixNano())}
}

// startTrafficLocked starts the built-in load if it is stopped. Hold staff.mu.
func (s *Server) startTrafficLocked() error {
	if s.staff.runner != nil {
		return nil
	}
	r, err := load.Start(context.Background(), s.loadConfig(s.staff.traffic))
	if err != nil {
		return err
	}
	s.staff.runner = r
	return nil
}

// stopTraffic stops the built-in load and says whether it was running.
func (s *Server) stopTraffic() bool {
	s.staff.mu.Lock()
	r := s.staff.runner
	s.staff.runner = nil
	s.staff.mu.Unlock()
	if r != nil {
		r.Stop()
	}
	return r != nil
}

// restartTraffic applies new settings to a running load.
func (s *Server) restartTraffic() {
	if s.stopTraffic() {
		s.staff.mu.Lock()
		s.startTrafficLocked()
		s.staff.mu.Unlock()
	}
}

// trafficIn is the traffic request. Action "stop" needs nothing else; "start" and
// "apply" (save, and restart if running) need users, rate and mix.
type trafficIn struct {
	Action string         `json:"action"`
	Users  int            `json:"users"`
	Rate   float64        `json:"rate"`
	Mix    map[string]int `json:"mix"` // action name → weight
}

func (s *Server) apiTraffic(r *http.Request) (string, error) {
	var in trafficIn
	if err := decode(r, &in); err != nil {
		return "", err
	}
	if in.Action == "stop" {
		s.staff.mu.Lock()
		racing := s.staff.busy == busyCompare
		s.staff.mu.Unlock()
		if racing {
			return "", notNow("A race is running on this traffic; stop the race first.")
		}
		s.stopTraffic()
		return "Traffic stopped.", nil
	}
	if in.Action != "start" && in.Action != "apply" {
		return "", badInput("Traffic action: start, apply or stop.")
	}
	t, err := parseTraffic(in)
	if err != nil {
		return "", err
	}
	return s.setTraffic(t, "", in.Action == "start")
}

// setTraffic saves t (from scenario, "" for a manual change) and restarts the load
// if it runs or start is set.
func (s *Server) setTraffic(t trafficSettings, scenario string, start bool) (string, error) {
	s.staff.mu.Lock()
	if s.staff.busy != "" {
		busy := s.staff.busy
		s.staff.mu.Unlock()
		return "", notNow("A %s is running; change the traffic after it.", busy)
	}
	s.staff.traffic, s.staff.scenario = t, scenario
	running := s.staff.runner != nil
	s.staff.mu.Unlock()
	if !running && !start {
		return fmt.Sprintf("Traffic saved: %d users, %s.", t.Users, rateText(t.Rate)), nil
	}
	s.stopTraffic()
	s.staff.mu.Lock()
	err := s.startTrafficLocked()
	s.staff.mu.Unlock()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Traffic running: %d users, %s.", t.Users, rateText(t.Rate)), nil
}

func rateText(rate float64) string {
	if rate <= 0 {
		return "as fast as they can"
	}
	return fmt.Sprintf("at most %g requests a second", rate)
}

func parseTraffic(in trafficIn) (trafficSettings, error) {
	t := trafficSettings{Users: in.Users, Rate: in.Rate}
	if t.Users < 1 || t.Users > maxUsers {
		return t, badInput("Users: 1–%d.", maxUsers)
	}
	if t.Rate < 0 || t.Rate > maxRate {
		return t, badInput("Rate: 0 (no limit) to %d requests a second.", maxRate)
	}
	parts := make([]string, 0, len(in.Mix))
	for a, n := range in.Mix {
		parts = append(parts, fmt.Sprintf("%s=%d", a, n))
	}
	mix, err := load.ParseMix(strings.Join(parts, ","))
	if err != nil {
		return t, badInput("Mix: whole numbers ≥ 0 for %s, at least one above 0.", actionList())
	}
	t.Mix = mix
	return t, nil
}

func actionList() string {
	names := make([]string, len(load.Actions))
	for i, a := range load.Actions {
		names[i] = string(a)
	}
	return strings.Join(names, ", ")
}

// --- Scenarios ---

func (s *Server) apiScenario(r *http.Request) (string, error) {
	var in struct{ Name string }
	if err := decode(r, &in); err != nil {
		return "", err
	}
	sc, ok := findScenario(in.Name)
	if !ok {
		return "", badInput("No scenario called %q.", in.Name)
	}
	s.staff.mu.Lock()
	busy := s.staff.busy
	s.staff.mu.Unlock()
	if busy != "" {
		return "", notNow("A %s is running; play a scenario after it.", busy)
	}
	k := s.currentKnobs()
	k.Limit = sc.Limit
	k.Scope = load.ScopeCollege
	if sc.CourseReports {
		k.Scope = load.ScopeCourse
	}
	if _, err := s.applyKnobs(k); err != nil {
		return "", err
	}
	if _, err := s.setTraffic(trafficSettings{Users: sc.Users, Rate: sc.Rate, Mix: sc.Mix}, sc.Name, true); err != nil {
		return "", err
	}
	return sc.Label + " is playing: " + sc.About, nil
}

// --- Data size ---

func (s *Server) apiReseed(r *http.Request) (string, error) {
	var in struct{ Students int }
	if err := decode(r, &in); err != nil {
		return "", err
	}
	valid := false
	for _, size := range dataSizes {
		valid = valid || in.Students == size
	}
	if !valid {
		return "", badInput("Pick one of the offered data sizes.")
	}
	s.staff.mu.Lock()
	defer s.staff.mu.Unlock()
	if s.staff.busy != "" {
		return "", notNow("A %s is already running.", s.staff.busy)
	}
	s.staff.busy = busyReseed
	s.staff.reseed.Target, s.staff.reseed.Done, s.staff.reseed.Total = in.Students, 0, 0
	s.staff.reseed.Started, s.staff.reseed.Finished, s.staff.reseed.Err = time.Now(), time.Time{}, ""
	go s.reseed(in.Students)
	return fmt.Sprintf("Reloading with %d students; traffic pauses until it is done.", in.Students), nil
}

// reseed replaces the data with n students. It pauses the built-in load, holds the
// gate (other pages answer 503 meanwhile), then starts the load again if it ran.
func (s *Server) reseed(n int) {
	wasRunning := s.stopTraffic()
	s.reseeding.Store(true)
	s.gate.Lock()
	err := store.Reset(s.db)
	if err == nil {
		cost := int(s.cost.Load())
		err = store.Seed(s.db, store.SeedConfig{Students: n, Seed: s.opts.Seed,
			Hash: func(pw string) (string, error) { return auth.Hash(pw, cost) },
			Progress: func(done, total int) {
				s.staff.mu.Lock()
				s.staff.reseed.Done, s.staff.reseed.Total = done, total
				s.staff.mu.Unlock()
			}})
	}
	if err == nil {
		var c *search.Corpus
		if c, err = search.LoadCorpus(s.db); err == nil {
			s.corpus.Store(c) // a new corpus: Optimized's index is rebuilt, Cached's cache is empty
		}
	}
	if err == nil {
		s.students.Store(int32(n))
		s.sessions.Retain(func(u auth.User) bool { return u.StudentID <= n })
	}
	s.gate.Unlock()
	s.reseeding.Store(false)

	s.staff.mu.Lock()
	defer s.staff.mu.Unlock()
	s.staff.busy = ""
	s.staff.reseed.Finished = time.Now()
	if err != nil {
		s.staff.reseed.Err = err.Error()
	}
	if wasRunning {
		s.startTrafficLocked()
	}
}

// --- Race (compare.Run) ---

type raceIn struct {
	Slot   string `json:"slot"`
	A      string `json:"a"`
	B      string `json:"b"`
	Rounds int    `json:"rounds"` // how often each version runs
	Settle int    `json:"settle"` // seconds
	Run    int    `json:"run"`    // seconds
}

// length is about how long the race takes. After each run it waits for EcoBPF's next interval.
func (in raceIn) length() string {
	if s := 2 * in.Rounds * (in.Settle + in.Run + 2); s < 100 {
		return fmt.Sprintf("%d seconds", s)
	} else {
		return fmt.Sprintf("%d minutes", (s+30)/60)
	}
}

func (s *Server) apiRace(r *http.Request) (string, error) {
	in := raceIn{Rounds: 1, Settle: int(compare.DefaultSettle / time.Second), Run: int(compare.DefaultRun / time.Second)}
	if err := decode(r, &in); err != nil {
		return "", err
	}
	sw := s.reg.Switch(in.Slot)
	if sw == nil {
		return "", badInput("No feature called %q.", in.Slot)
	}
	names := map[string]bool{}
	for _, v := range sw.Variants() {
		names[v.Name] = true
	}
	if !names[in.A] || !names[in.B] || in.A == in.B {
		return "", badInput("Pick two different versions of %s.", sw.Label())
	}
	if in.Rounds < 1 || in.Rounds > maxRounds || in.Settle < 0 || in.Settle > maxSettle || in.Run < minRun || in.Run > maxRun {
		return "", badInput("Race: 1–%d runs of each version, warm-up 0–%d s, run %d–%d s.", maxRounds, maxSettle, minRun, maxRun)
	}
	s.staff.mu.Lock()
	defer s.staff.mu.Unlock()
	if s.staff.busy != "" {
		return "", notNow("A %s is already running.", s.staff.busy)
	}
	if s.staff.traffic.Mix.Weight(load.Action(sw.Endpoint())) == 0 {
		return "", notNow("The traffic sends no %s requests, so a race of %s would see none. Give %s a share under Traffic first.", sw.Endpoint(), sw.Label(), sw.Endpoint())
	}
	startedTraffic := s.staff.runner == nil
	if err := s.startTrafficLocked(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.staff.busy = busyCompare
	s.staff.cmp.Running, s.staff.cmp.Pair, s.staff.cmp.Err, s.staff.cmp.Result = true, in.Slot+":"+in.A+":"+in.B, "", nil
	s.staff.cmp.Status = compare.Status{}
	s.staff.cmp.cancel = cancel
	cfg := compare.Config{
		Switch: loggedSwitch{sw, s, "compare"}, A: in.A, B: in.B, Rounds: in.Rounds,
		Settle: time.Duration(in.Settle) * time.Second, Run: time.Duration(in.Run) * time.Second,
		Count: s.served(sw.Endpoint()), Busy: s.hot.busy(sw.Endpoint()), API: s.opts.Energy, PID: uint32(os.Getpid()),
		Progress: func(st compare.Status) {
			s.staff.mu.Lock()
			s.staff.cmp.Status = st
			s.staff.mu.Unlock()
		},
	}
	if in.Settle == 0 {
		cfg.Settle = time.Nanosecond // 0 means "default" to compare.Run
	}
	go func() {
		res, err := compare.Run(ctx, cfg)
		cancel()
		if startedTraffic {
			s.stopTraffic()
		}
		s.staff.mu.Lock()
		defer s.staff.mu.Unlock()
		s.staff.busy = ""
		s.staff.cmp.Running = false
		s.staff.cmp.cancel = nil
		if err != nil {
			s.staff.cmp.Err = err.Error()
			return
		}
		s.staff.cmp.Result = &res
	}()
	return "Race started. It takes about " + in.length() + ".", nil
}

func (s *Server) apiRaceCancel(r *http.Request) (string, error) {
	s.staff.mu.Lock()
	defer s.staff.mu.Unlock()
	if s.staff.cmp.cancel == nil {
		return "No race is running.", nil
	}
	s.staff.cmp.cancel()
	return "Race stopped.", nil
}
