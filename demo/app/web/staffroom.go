package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/auth"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/compare"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/search"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/store"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
	"github.com/AkileshD/Eco-BPF-real-/demo/loadgen/load"
)

// The Staff Room (/staff-room, admin only) is the demo's control desk: switch
// variants, turn knobs, run the built-in load, reseed, and Compare two variants by
// joules per request. Joules are only read from EcoBPF's API; EcoBPF never controls
// the app, and the app keeps working when EcoBPF is not running.

// Data sizes offered for a reseed.
var dataSizes = []int{500, 5000, 50000}

// Bounds of the form fields.
const (
	maxUsers     = 64
	maxRate      = 10000
	maxLimit     = 100
	maxSettle    = 30
	maxRun       = 120
	healthWait   = 800 * time.Millisecond
	busyReseed   = "reseed"
	busyCompare  = "compare"
	trafficStart = "start"
	trafficStop  = "stop"
)

// minRun is the shortest Compare run in seconds (a variable so tests can go faster).
var minRun = 5

// trafficSettings are the Traffic form's values.
type trafficSettings struct {
	Users int
	Mix   load.Mix
	Rate  float64
}

func defaultTraffic() trafficSettings {
	return trafficSettings{Users: load.DefaultUsers, Mix: load.DefaultMix}
}

// staffRoom is the Staff Room's state. One long task (reseed or compare) at a time.
type staffRoom struct {
	mu      sync.Mutex
	traffic trafficSettings
	runner  *load.Runner // nil = traffic stopped
	busy    string       // "", busyReseed or busyCompare

	reseed struct {
		Target, Done, Total int
		Started, Finished   time.Time
		Err                 string
	}
	cmp struct {
		Running bool
		Pair    string
		Status  compare.Status
		Result  *compare.Result
		Err     string
		cancel  context.CancelFunc
	}
}

func (s *Server) staffRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /staff-room", s.requireAdmin(s.staffRoomPage))
	mux.HandleFunc("GET "+StatusPath, s.statusJSON) // public, read-only (status.go)
	mux.HandleFunc("GET /staff-room/live", s.requireAdmin(s.staffRoomLive))
	mux.HandleFunc("POST /staff-room/variant", s.requireAdmin(s.setVariant))
	mux.HandleFunc("POST /staff-room/knobs", s.requireAdmin(s.setKnobs))
	mux.HandleFunc("POST /staff-room/traffic", s.requireAdmin(s.setTraffic))
	mux.HandleFunc("POST /staff-room/reseed", s.requireAdmin(s.startReseed))
	mux.HandleFunc("POST /staff-room/compare", s.requireAdmin(s.startCompare))
	mux.HandleFunc("POST /staff-room/compare/cancel", s.requireAdmin(s.cancelCompare))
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

// backToStaffRoom redirects to a section of the page with a one-line message (the
// query must come before the #fragment, or the message is lost).
func backToStaffRoom(w http.ResponseWriter, r *http.Request, section, msg string) {
	http.Redirect(w, r, "/staff-room?flash="+url.QueryEscape(msg)+"#"+section, http.StatusSeeOther)
}

// Close stops the built-in load and any running Compare (call it at shutdown).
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

// --- EcoBPF status ---

type energyStatus struct {
	OK   bool
	URL  string
	Text string
}

func (s *Server) energyStatus(ctx context.Context) energyStatus {
	st := energyStatus{URL: s.opts.EnergyURL}
	if s.opts.Energy == nil {
		st.Text = "EcoBPF not configured"
		return st
	}
	ctx, cancel := context.WithTimeout(ctx, healthWait)
	defer cancel()
	h, err := s.opts.Energy.Health(ctx)
	if err != nil {
		st.Text = "EcoBPF not running"
		return st
	}
	st.OK = true
	st.Text = fmt.Sprintf("EcoBPF %s: %s energy, %s sampling", h.Status, h.Source, h.Event)
	if h.LastInterval != nil {
		st.Text += ", newest interval " + h.LastInterval.Local().Format("15:04:05")
	}
	return st
}

// --- Page ---

type slotView struct {
	Name, Label string
	Active      string
	Variants    []variant.Info
}

type pairView struct{ Value, Label string }

type staffRoomData struct {
	Energy     energyStatus
	PID        int
	Busy       string
	Slots      []slotView
	Costs      []int
	Cost       int
	Limit      int
	CourseOnly bool
	Traffic    trafficSettings
	Running    bool
	Students   int
	Sizes      []int
	Pairs      []pairView
	Pair       string
	Settle     int
	Run        int
	State      string // pageState when rendered; the live frames compare against it
}

// pageState names what the Staff Room page shows outside its live frames and what can
// change without a POST from that page: the busy banner, the data-size radio, the
// Start/Apply traffic button and each slot's active variant (a Compare swaps them).
// Each live frame gets the token the page was rendered with; when it differs from the
// current one, the frame reloads the page (M1: the page used to go stale).
func (s *Server) pageState() string {
	var b strings.Builder
	s.staff.mu.Lock()
	fmt.Fprintf(&b, "%s.%d.%t", s.staff.busy, s.students.Load(), s.staff.runner != nil)
	s.staff.mu.Unlock()
	for _, sw := range s.reg.Switches() {
		b.WriteString("." + sw.Active().Name)
	}
	return b.String()
}

func (s *Server) staffRoomPage(w http.ResponseWriter, r *http.Request) {
	d := staffRoomData{
		Energy: s.energyStatus(r.Context()), PID: os.Getpid(),
		Cost: int(s.cost.Load()), Limit: int(s.limit.Load()), CourseOnly: s.courseOnly.Load(),
		Students: int(s.students.Load()), Sizes: dataSizes,
		Settle: int(compare.DefaultSettle / time.Second), Run: int(compare.DefaultRun / time.Second),
	}
	for c := auth.MinCost; c <= auth.MaxCost; c++ {
		d.Costs = append(d.Costs, c)
	}
	for _, sw := range s.reg.Switches() {
		vs := sw.Variants()
		d.Slots = append(d.Slots, slotView{Name: sw.Name(), Label: sw.Label(), Active: sw.Active().Name, Variants: vs})
		for i := range vs {
			for j := i + 1; j < len(vs); j++ {
				d.Pairs = append(d.Pairs, pairView{
					Value: sw.Name() + ":" + vs[i].Name + ":" + vs[j].Name,
					Label: sw.Label() + ": " + vs[i].Label + " vs " + vs[j].Label})
			}
		}
	}
	d.State = s.pageState()
	s.staff.mu.Lock()
	d.Busy, d.Traffic, d.Running, d.Pair = s.staff.busy, s.staff.traffic, s.staff.runner != nil, s.staff.cmp.Pair
	s.staff.mu.Unlock()
	if d.Pair == "" && len(d.Pairs) > 0 {
		d.Pair = d.Pairs[0].Value
	}
	s.render(w, r, http.StatusOK, "staffroom", "Staff Room", d)
}

// --- Variants ---

func (s *Server) setVariant(w http.ResponseWriter, r *http.Request) {
	sw := s.reg.Switch(r.FormValue("slot"))
	if sw == nil {
		s.fail(w, r, http.StatusBadRequest, "No such function.")
		return
	}
	s.staff.mu.Lock()
	busy := s.staff.busy == busyCompare
	s.staff.mu.Unlock()
	if busy {
		backToStaffRoom(w, r, "variants", "A Compare is running; it switches variants itself. Wait for it or cancel it.")
		return
	}
	if err := s.setLogged(sw, r.FormValue("variant"), "staff-room"); err != nil {
		s.fail(w, r, http.StatusBadRequest, err.Error())
		return
	}
	a := sw.Active()
	backToStaffRoom(w, r, "variants", fmt.Sprintf("%s: %s is active from the next request (%s).", sw.Label(), a.Label, a.Short()))
}

// --- Knobs ---

func (s *Server) setKnobs(w http.ResponseWriter, r *http.Request) {
	cost, err1 := strconv.Atoi(r.FormValue("cost"))
	limit, err2 := strconv.Atoi(r.FormValue("limit"))
	scope := r.FormValue("scope")
	if err1 != nil || err2 != nil || cost < auth.MinCost || cost > auth.MaxCost || limit < 1 || limit > maxLimit ||
		(scope != load.ScopeCollege && scope != load.ScopeCourse) {
		s.fail(w, r, http.StatusBadRequest, fmt.Sprintf("Knobs: bcrypt cost %d–%d, result count 1–%d, report size course or college.", auth.MinCost, auth.MaxCost, maxLimit))
		return
	}
	s.staff.mu.Lock()
	busy := s.staff.busy
	s.staff.mu.Unlock()
	if busy != "" {
		backToStaffRoom(w, r, "knobs", "A "+busy+" is running; change the knobs after it.")
		return
	}
	var msgs []string
	if int32(cost) != s.cost.Load() {
		start := time.Now()
		s.gate.RLock()
		err := store.SetPasswords(s.db, func(pw string) (string, error) { return auth.Hash(pw, cost) })
		s.gate.RUnlock()
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.cost.Store(int32(cost))
		msgs = append(msgs, fmt.Sprintf("bcrypt cost %d (demo passwords rehashed in %v)", cost, time.Since(start).Round(time.Millisecond)))
	}
	if int32(limit) != s.limit.Load() {
		s.limit.Store(int32(limit))
		msgs = append(msgs, fmt.Sprintf("%d search results", limit))
	}
	if courseOnly := scope == load.ScopeCourse; courseOnly != s.courseOnly.Load() {
		s.courseOnly.Store(courseOnly)
		msgs = append(msgs, scope+" reports in the built-in load")
		s.restartTraffic()
	}
	if len(msgs) == 0 {
		backToStaffRoom(w, r, "knobs", "Knobs unchanged.")
		return
	}
	backToStaffRoom(w, r, "knobs", "Knobs: "+strings.Join(msgs, ", ")+".")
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

func (s *Server) setTraffic(w http.ResponseWriter, r *http.Request) {
	action := r.FormValue("action")
	if action == trafficStop {
		s.staff.mu.Lock()
		comparing := s.staff.busy == busyCompare
		s.staff.mu.Unlock()
		if comparing {
			backToStaffRoom(w, r, "traffic", "A Compare is running on this load; cancel it first.")
			return
		}
		s.stopTraffic()
		backToStaffRoom(w, r, "traffic", "Traffic stopped.")
		return
	}
	t, err := parseTraffic(r)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, err.Error())
		return
	}
	s.staff.mu.Lock()
	if s.staff.busy != "" {
		s.staff.mu.Unlock()
		backToStaffRoom(w, r, "traffic", "A "+s.staff.busy+" is running; change the traffic after it.")
		return
	}
	s.staff.traffic = t
	running := s.staff.runner != nil
	s.staff.mu.Unlock()
	if running || action == trafficStart {
		s.stopTraffic()
		s.staff.mu.Lock()
		err = s.startTrafficLocked()
		s.staff.mu.Unlock()
		if err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	msg := fmt.Sprintf("Traffic settings saved: %d users, mix %s, %s.", t.Users, t.Mix, rateText(t.Rate))
	if running || action == trafficStart {
		msg = fmt.Sprintf("Traffic running: %d users, mix %s, %s.", t.Users, t.Mix, rateText(t.Rate))
	}
	backToStaffRoom(w, r, "traffic", msg)
}

func rateText(rate float64) string {
	if rate <= 0 {
		return "no rate limit"
	}
	return fmt.Sprintf("at most %g req/s", rate)
}

func parseTraffic(r *http.Request) (trafficSettings, error) {
	var t trafficSettings
	var err error
	if t.Users, err = strconv.Atoi(r.FormValue("users")); err != nil || t.Users < 1 || t.Users > maxUsers {
		return t, fmt.Errorf("Fake users: 1–%d.", maxUsers)
	}
	if t.Rate, err = strconv.ParseFloat(r.FormValue("rate"), 64); err != nil || t.Rate < 0 || t.Rate > maxRate {
		return t, fmt.Errorf("Rate: 0 (no limit) to %d requests a second.", maxRate)
	}
	parts := make([]string, 0, len(load.Actions))
	for _, a := range load.Actions {
		parts = append(parts, string(a)+"="+strings.TrimSpace(r.FormValue(string(a))))
	}
	if t.Mix, err = load.ParseMix(strings.Join(parts, ",")); err != nil {
		return t, fmt.Errorf("Action mix: whole numbers ≥ 0, at least one above 0.")
	}
	return t, nil
}

// --- Data size ---

func (s *Server) startReseed(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.FormValue("students"))
	valid := false
	for _, size := range dataSizes {
		valid = valid || n == size
	}
	if err != nil || !valid {
		s.fail(w, r, http.StatusBadRequest, "Pick one of the offered data sizes.")
		return
	}
	s.staff.mu.Lock()
	if s.staff.busy != "" {
		s.staff.mu.Unlock()
		backToStaffRoom(w, r, "data", "A "+s.staff.busy+" is already running.")
		return
	}
	s.staff.busy = busyReseed
	s.staff.reseed.Target, s.staff.reseed.Done, s.staff.reseed.Total = n, 0, 0
	s.staff.reseed.Started, s.staff.reseed.Finished, s.staff.reseed.Err = time.Now(), time.Time{}, ""
	s.staff.mu.Unlock()
	go s.reseed(n)
	backToStaffRoom(w, r, "data", fmt.Sprintf("Reseeding with %d students; traffic pauses until it is done.", n))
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

// --- Compare ---

func (s *Server) startCompare(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.FormValue("pair"), ":")
	var sw variant.Switch
	if len(parts) == 3 {
		sw = s.reg.Switch(parts[0])
	}
	settle, err1 := strconv.Atoi(r.FormValue("settle"))
	run, err2 := strconv.Atoi(r.FormValue("run"))
	if sw == nil || err1 != nil || err2 != nil || settle < 0 || settle > maxSettle || run < minRun || run > maxRun {
		s.fail(w, r, http.StatusBadRequest, fmt.Sprintf("Compare: pick a pair, settle 0–%d s, run %d–%d s.", maxSettle, minRun, maxRun))
		return
	}
	s.staff.mu.Lock()
	defer s.staff.mu.Unlock()
	if s.staff.busy != "" {
		backToStaffRoom(w, r, "compare", "A "+s.staff.busy+" is already running.")
		return
	}
	if s.staff.traffic.Mix.Weight(load.Action(sw.Endpoint())) == 0 {
		backToStaffRoom(w, r, "compare", fmt.Sprintf("The traffic mix sends no %s requests; give %s a weight above 0 under Traffic first.", sw.Endpoint(), sw.Endpoint()))
		return
	}
	startedTraffic := s.staff.runner == nil
	if err := s.startTrafficLocked(); err != nil {
		s.serverError(w, r, err)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.staff.busy = busyCompare
	s.staff.cmp.Running, s.staff.cmp.Pair, s.staff.cmp.Err, s.staff.cmp.Result = true, r.FormValue("pair"), "", nil
	s.staff.cmp.Status = compare.Status{}
	s.staff.cmp.cancel = cancel
	cfg := compare.Config{
		Switch: loggedSwitch{sw, s, "compare"}, A: parts[1], B: parts[2],
		Settle: time.Duration(settle) * time.Second, Run: time.Duration(run) * time.Second,
		Count: s.served(sw.Endpoint()), API: s.opts.Energy, PID: uint32(os.Getpid()),
		Progress: func(st compare.Status) {
			s.staff.mu.Lock()
			s.staff.cmp.Status = st
			s.staff.mu.Unlock()
		},
	}
	if settle == 0 {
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
	backToStaffRoom(w, r, "compare", fmt.Sprintf("Compare started: about %d s.", 2*(settle+run+2)))
}

func (s *Server) cancelCompare(w http.ResponseWriter, r *http.Request) {
	s.staff.mu.Lock()
	if s.staff.cmp.cancel != nil {
		s.staff.cmp.cancel()
	}
	s.staff.mu.Unlock()
	backToStaffRoom(w, r, "compare", "Compare cancelled.")
}

// --- Live frames ---

// Each live section is a small page in an iframe that reloads itself every second.
// Its only script reloads the parent page when pageState changed (Stale is set),
// dropping the old ?flash= message;
// without script, the frame shows a link that does the same.

type liveData struct {
	Part   string
	Energy energyStatus

	Running bool
	Stats   load.Stats

	Busy     string
	Students int
	Reseed   struct {
		Target, Done, Total int
		Pct                 int // rounded down, so 100 only when done
		Saving              bool
		Seconds             float64
		Err                 string
		Finished            bool
	}

	Comparing  bool
	Status     compare.Status
	Result     *compare.Result
	CompareErr string

	Stale bool // the parent page was rendered with another pageState
}

func (s *Server) staffRoomLive(w http.ResponseWriter, r *http.Request) {
	d := liveData{Part: r.URL.Query().Get("part"), Students: int(s.students.Load())}
	if v := r.URL.Query().Get("v"); v != "" && v != s.pageState() {
		d.Stale = true
	}
	if d.Part == "compare" {
		d.Energy = s.energyStatus(r.Context())
	}
	s.staff.mu.Lock()
	runner := s.staff.runner
	d.Busy = s.staff.busy
	rs := s.staff.reseed
	d.Reseed.Target, d.Reseed.Done, d.Reseed.Total, d.Reseed.Err = rs.Target, rs.Done, rs.Total, rs.Err
	d.Reseed.Finished = !rs.Finished.IsZero()
	end := rs.Finished
	if end.IsZero() {
		end = time.Now()
	}
	if !rs.Started.IsZero() {
		d.Reseed.Seconds = end.Sub(rs.Started).Seconds()
	}
	if rs.Total > 0 {
		d.Reseed.Pct = 100 * rs.Done / rs.Total
		d.Reseed.Saving = rs.Done == rs.Total-1
	}
	d.Comparing, d.Status, d.Result, d.CompareErr = s.staff.cmp.Running, s.staff.cmp.Status, s.staff.cmp.Result, s.staff.cmp.Err
	s.staff.mu.Unlock()
	if runner != nil {
		d.Running, d.Stats = true, runner.Stats()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.live.ExecuteTemplate(w, "staffroom_live", d); err != nil {
		s.serverError(w, r, err)
	}
}
