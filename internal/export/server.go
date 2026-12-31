package export

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/endpoint"
	"github.com/AkileshD/Eco-BPF-real-/internal/fingerprint"
	"github.com/AkileshD/Eco-BPF-real-/internal/spike"
)

// Info is the agent's fixed configuration, shown by /health.
type Info struct {
	Node       string // the machine's name
	Event      string
	Source     string
	IdleWatts  float64
	IdleSource string
	FreqHz     int
	CPUs       int
	Interval   time.Duration
	Requests   bool // tells the requests of web servers apart
	Xray       bool // and knows when their answers are out
}

// Status is the collector's running state, shown by /health.
type Status struct {
	Skipped   uint64 // implausible RAPL intervals dropped
	LastError string // why the last one was dropped
}

// EndpointsNote explains /endpoints to a reader of the raw JSON.
const EndpointsNote = "estimated: each stack's energy goes to the request handler frame in it (Go net/http; for Caddy, the module at work); stacks outside a handler count in other_j"

// Server serves /api/v1 from a ring of intervals, and older ones from the history. It is
// read-only and safe for concurrent use (ring and history do the locking; intervals are
// never changed after Push).
type Server struct {
	ring    *Ring[Interval]
	history *History
	info    Info
	status  func() Status
	mux     *http.ServeMux
	turn    chan struct{} // has one entry for each answer that is being made
}

// atOnce is how many answers are made at the same time; the others wait. One can need 100 MB on
// a busy machine, and the agent has to stay small.
const atOnce = 3

// NewServer returns the API handler. history and status may be nil.
func NewServer(ring *Ring[Interval], history *History, info Info, status func() Status) *Server {
	s := &Server{ring: ring, history: history, info: info, status: status, mux: http.NewServeMux(), turn: make(chan struct{}, atOnce)}
	s.mux.HandleFunc("GET "+api.PathIntervals, s.intervals)
	s.mux.HandleFunc("GET "+api.PathFunctions, s.functions)
	s.mux.HandleFunc("GET "+api.PathProcesses, s.processes)
	s.mux.HandleFunc("GET "+api.PathFlame, s.flame)
	s.mux.HandleFunc("GET "+api.PathEndpoints, s.endpoints)
	s.mux.HandleFunc("GET "+api.PathServices, s.services)
	s.mux.HandleFunc("GET "+api.PathRequests, s.requests)
	s.mux.HandleFunc("GET "+api.PathXray, s.xray)
	s.mux.HandleFunc("GET "+api.PathHealth, s.health)
	s.mux.HandleFunc("GET "+api.PathHistory, s.minutes)
	s.mux.HandleFunc("GET "+api.PathPrograms, s.programs)
	s.mux.HandleFunc("GET "+api.PathFlow, s.flow)
	s.mux.HandleFunc("GET "+api.PathSpikes, s.spikes)
	s.mux.HandleFunc("GET "+api.PathOdd, s.odd)
	s.mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such endpoint: "+r.URL.Path)
	})
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != api.PathHealth { // that one is small, and says whether the agent is alive
		select {
		case s.turn <- struct{}{}:
			defer func() { <-s.turn }()
		case <-r.Context().Done(): // nobody waits for it any more
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) intervals(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("from") || r.URL.Query().Has("to") {
		s.pastIntervals(w, r)
		return
	}
	var since uint64
	if v := r.URL.Query().Get("since"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "since: want an interval seq (a non-negative integer)")
			return
		}
		since = n
	}
	resp := api.IntervalsResponse{Node: s.info.Node, Intervals: []api.Interval{}}
	for _, iv := range s.ring.Snapshot() {
		resp.LatestSeq = iv.Seq
		if iv.Seq > since {
			resp.Intervals = append(resp.Intervals, iv.Interval)
		}
	}
	writeJSON(w, resp)
}

// pastIntervals is /intervals?from=&to=.
func (s *Server) pastIntervals(w http.ResponseWriter, r *http.Request) {
	q, ivs, ok := s.ask(w, r, false)
	if !ok {
		return
	}
	resp := api.IntervalsResponse{Node: s.info.Node, Intervals: []api.Interval{}}
	if last, ok := s.ring.Last(); ok {
		resp.LatestSeq = last.Seq
	}
	for _, iv := range Select(ivs, q.span) {
		resp.Intervals = append(resp.Intervals, iv.Interval)
	}
	writeJSON(w, resp)
}

func (s *Server) functions(w http.ResponseWriter, r *http.Request) {
	points, err := parsePoints(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	by := r.URL.Query().Get("by")
	if by != "" && by != "process" && by != "program" {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("by: want process or program (got %q)", by))
		return
	}
	if q, ivs, ok := s.ask(w, r, true); ok {
		pick := Pick{Filter: q.filter, ByProgram: by == "program",
			Names: slices.DeleteFunc(r.URL.Query()["function"], func(name string) bool { return name == "" })}
		resp := Functions(ivs, q.span, pick, q.n)
		if points > 0 {
			Curves(&resp, ivs, q.span, pick, points)
		}
		resp.Window.Node = s.info.Node
		writeJSON(w, resp)
	}
}

func (s *Server) flow(w http.ResponseWriter, r *http.Request) {
	points, err := parsePoints(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if q, ivs, ok := s.ask(w, r, false); ok {
		resp := Flow(ivs, q.span, q.filter, endpoint.Default, points)
		resp.Window.Node = s.info.Node
		writeJSON(w, resp)
	}
}

func (s *Server) processes(w http.ResponseWriter, r *http.Request) {
	if q, ivs, ok := s.ask(w, r, true); ok {
		resp := Processes(ivs, q.span, q.filter, q.n)
		resp.Window.Node = s.info.Node
		writeJSON(w, resp)
	}
}

func (s *Server) flame(w http.ResponseWriter, r *http.Request) {
	points, err := parsePoints(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if q, ivs, ok := s.ask(w, r, false); ok {
		resp := Flame(ivs, q.span, q.filter)
		if points > 0 {
			FlameCurves(&resp, ivs, q.span, q.filter, points)
		}
		resp.Window.Node = s.info.Node
		writeJSON(w, resp)
	}
}

func (s *Server) endpoints(w http.ResponseWriter, r *http.Request) {
	if q, ivs, ok := s.ask(w, r, true); ok {
		resp := Endpoints(ivs, q.span, q.filter, q.n, endpoint.Default)
		resp.Window.Node = s.info.Node
		writeJSON(w, resp)
	}
}

func (s *Server) services(w http.ResponseWriter, r *http.Request) {
	if q, ivs, ok := s.ask(w, r, true); ok {
		resp := Services(ivs, q.span, q.filter, q.n)
		resp.Window.Node = s.info.Node
		writeJSON(w, resp)
	}
}

func (s *Server) requests(w http.ResponseWriter, r *http.Request) {
	by := r.URL.Query().Get("by")
	switch {
	case !s.info.Requests:
		writeError(w, http.StatusNotFound, "this agent does not tell requests apart; start it with -requests")
		return
	case by != "" && by != "site":
		writeError(w, http.StatusBadRequest, "by: want site, or leave it out to get every page")
		return
	}
	if q, ivs, ok := s.ask(w, r, true); ok {
		resp := Requests(ivs, q.span, q.filter, q.n, by == "site")
		resp.Window.Node = s.info.Node
		writeJSON(w, resp)
	}
}

func (s *Server) xray(w http.ResponseWriter, r *http.Request) {
	if !s.info.Xray {
		writeError(w, http.StatusNotFound, "this agent does not look into requests; start it with -xray")
		return
	}
	if q, ok := s.read(w, r, true); ok {
		v := r.URL.Query()
		resp := Xray(s.ring.Snapshot(), q.span, q.filter, page{v.Get("method"), v.Get("host"), v.Get("path")}, q.n)
		resp.Window.Node = s.info.Node
		writeJSON(w, resp)
	}
}

// read reads what a request asks about. It answers a bad request itself, and then ok is false.
func (s *Server) read(w http.ResponseWriter, r *http.Request, withN bool) (q query, ok bool) {
	q, err := parseQuery(r.URL.Query(), withN)
	if err == nil {
		err = s.tooLong(q.span)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
	}
	return q, err == nil
}

// ask is read, and then gets the intervals from the memory and the history (and some around
// them; Select picks).
func (s *Server) ask(w http.ResponseWriter, r *http.Request, withN bool) (q query, ivs []Interval, ok bool) {
	if q, ok = s.read(w, r, withN); !ok {
		return q, nil, false
	}
	ivs = s.ring.Snapshot()
	if s.history == nil || q.span.To.IsZero() || len(ivs) > 0 && !q.span.From.Before(ivs[0].Start) {
		return q, ivs, true
	}
	// The ring starts after from: what came before it is in the history.
	to := q.span.To
	if len(ivs) > 0 && ivs[0].Start.Before(to) {
		to = ivs[0].Start
	}
	old, err := s.history.Between(q.span.From, to)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "history: "+err.Error())
		return q, nil, false
	}
	return q, append(old, ivs...), true
}

// tooLong refuses a from..to that would need more memory than the ring itself has.
func (s *Server) tooLong(span Span) error {
	longest := time.Duration(s.ring.Cap()) * s.info.Interval
	if length := span.To.Sub(span.From); length > longest {
		return fmt.Errorf("from and to are %v apart; this agent sums up at most %v at a time (-keep %d)", length, longest, s.ring.Cap())
	}
	return nil
}

// past reads which time /history or /programs is asked about. If ok is false, it has
// answered with an error.
func (s *Server) past(w http.ResponseWriter, r *http.Request) (span Span, ok bool) {
	if s.history == nil {
		writeError(w, http.StatusNotFound, "this agent saves no history; start it with -history FOLDER")
		return span, false
	}
	span, err := parseSpan(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return span, false
	}
	if span.To.IsZero() {
		if !r.URL.Query().Has("window") {
			span.Window = api.DefaultHistory
		}
		span.To = time.Now()
		span.From = span.To.Add(-span.Window)
	}
	return span, true
}

// minutes is /history.
func (s *Server) minutes(w http.ResponseWriter, r *http.Request) {
	if span, ok := s.past(w, r); ok {
		resp := api.HistoryResponse{Node: s.info.Node, From: span.From, To: span.To}
		resp.Minutes, resp.Unreadable = s.history.Minutes(span.From, span.To)
		writeJSON(w, resp)
	}
}

func (s *Server) programs(w http.ResponseWriter, r *http.Request) {
	points, err := parsePoints(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if span, ok := s.past(w, r); ok {
		resp := s.history.Programs(span.From, span.To, points)
		resp.Node = s.info.Node
		writeJSON(w, resp)
	}
}

// spikes is /spikes: the minutes of /history that used far more than usual (S28).
func (s *Server) spikes(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(cmp.Or(r.URL.Query().Get("n"), strconv.Itoa(api.DefaultN)))
	if err != nil || n < 1 {
		writeError(w, http.StatusBadRequest, "n: want a positive integer")
		return
	}
	if span, ok := s.past(w, r); ok {
		minutes, _ := s.history.Minutes(span.From, span.To)
		writeJSON(w, spike.Find(minutes, n))
	}
}

// odd is /odd: the programs that ran in that time and hardly ever in what was saved before
// it (S36). With nothing saved before, learned_seconds is 0 and nothing is odd.
func (s *Server) odd(w http.ResponseWriter, r *http.Request) {
	if span, ok := s.past(w, r); ok {
		before := s.history.Programs(time.Time{}, span.From, 0)
		var now api.ProgramsResponse
		if before.Seconds > 0 {
			now = s.history.Programs(span.From, span.To, 0)
		}
		now.From, now.To = span.From, span.To
		writeJSON(w, fingerprint.Find(before, now, fingerprint.DefaultRules))
	}
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	h := api.HealthResponse{
		Status: "waiting", Version: "v1", Node: s.info.Node,
		Event: s.info.Event, Source: s.info.Source, IdleWatts: s.info.IdleWatts, IdleSource: s.info.IdleSource,
		FreqHz: s.info.FreqHz, CPUs: s.info.CPUs, IntervalMS: s.info.Interval.Milliseconds(),
		Keep: s.ring.Cap(), Held: s.ring.Len(), Requests: s.info.Requests, Xray: s.info.Xray,
	}
	if last, ok := s.ring.Last(); ok {
		h.Status = "ok"
		h.LastSeq = last.Seq
		t := last.Time
		h.LastInterval = &t
		h.Sampler = last.Health
	}
	if s.status != nil {
		st := s.status()
		h.Skipped, h.LastError = st.Skipped, st.LastError
	}
	if s.history != nil {
		h.History = s.history.Health()
	}
	writeJSON(w, h)
}

type query struct {
	span   Span
	filter api.Filter
	n      int
}

// parseQuery reads window or from and to, pid, comm, service and, when withN, n (0 = all
// rows).
func parseQuery(v url.Values, withN bool) (query, error) {
	q := query{n: api.DefaultN}
	var err error
	if q.span, err = parseSpan(v); err != nil {
		return q, err
	}
	if p := v.Get("pid"); p != "" {
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return q, fmt.Errorf("pid: not a valid pid (%q)", p)
		}
		q.filter.PID = uint32(n)
	}
	q.filter.Comm, q.filter.Service = v.Get("comm"), v.Get("service")
	if s := v.Get("n"); s != "" {
		if !withN {
			return q, errors.New("n: not supported here")
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return q, fmt.Errorf("n: want a non-negative integer (got %q)", s)
		}
		q.n = n
	}
	return q, nil
}

// parsePoints reads points: how many values a curve may have; 0 = no curve.
func parsePoints(v url.Values) (int, error) {
	s := v.Get("points")
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > api.MaxPoints {
		return 0, fmt.Errorf("points: want 1 to %d (got %q)", api.MaxPoints, s)
	}
	return n, nil
}

// parseSpan reads window (a Go duration such as 30s or 5m, or "all"), or from and to
// (RFC 3339 times).
func parseSpan(v url.Values) (Span, error) {
	window, from, to := v.Get("window"), v.Get("from"), v.Get("to")
	switch {
	case from != "" || to != "":
		var span Span
		var errFrom, errTo error
		span.From, errFrom = time.Parse(time.RFC3339, from)
		span.To, errTo = time.Parse(time.RFC3339, to)
		switch {
		case window != "":
			return span, errors.New("window: not together with from and to")
		case errFrom != nil || errTo != nil:
			return span, fmt.Errorf("from, to: want two times such as 2027-02-13T09:30:00Z (got %q and %q)", from, to)
		case !span.From.Before(span.To):
			return span, errors.New("from must be before to")
		}
		return span, nil
	case window == "":
		return Last(api.DefaultWindow), nil
	case window == "all":
		return Last(math.MaxInt64), nil
	}
	d, err := time.ParseDuration(window)
	if err != nil || d <= 0 {
		return Span{}, fmt.Errorf("window: want a positive duration such as 30s, or all (got %q)", window)
	}
	return Last(d), nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v) // a write error means the client went away
}

func writeError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(api.Error{Error: msg})
}
