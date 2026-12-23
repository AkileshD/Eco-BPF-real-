package export

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/endpoint"
)

// Info is the agent's fixed configuration, shown by /health.
type Info struct {
	Event      string
	Source     string
	IdleWatts  float64
	IdleSource string
	FreqHz     int
	CPUs       int
	Interval   time.Duration
}

// Status is the collector's running state, shown by /health.
type Status struct {
	Skipped   uint64 // implausible RAPL intervals dropped
	LastError string // why the last one was dropped
}

// EndpointsNote explains /endpoints to a reader of the raw JSON.
const EndpointsNote = "estimated: each stack's energy goes to the request handler frame in it (Go net/http; for Caddy, the module at work); stacks outside a handler count in other_j"

// Server serves /api/v1 from a ring of intervals. It is read-only and safe for
// concurrent use (the ring does the locking; intervals are never changed after Push).
type Server struct {
	ring   *Ring[Interval]
	info   Info
	status func() Status
	mux    *http.ServeMux
}

// NewServer returns the API handler. status may be nil.
func NewServer(ring *Ring[Interval], info Info, status func() Status) *Server {
	s := &Server{ring: ring, info: info, status: status, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET "+api.PathIntervals, s.intervals)
	s.mux.HandleFunc("GET "+api.PathFunctions, s.functions)
	s.mux.HandleFunc("GET "+api.PathProcesses, s.processes)
	s.mux.HandleFunc("GET "+api.PathFlame, s.flame)
	s.mux.HandleFunc("GET "+api.PathEndpoints, s.endpoints)
	s.mux.HandleFunc("GET "+api.PathHealth, s.health)
	s.mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such endpoint: "+r.URL.Path)
	})
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

func (s *Server) intervals(w http.ResponseWriter, r *http.Request) {
	var since uint64
	if v := r.URL.Query().Get("since"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "since: want an interval seq (a non-negative integer)")
			return
		}
		since = n
	}
	resp := api.IntervalsResponse{Intervals: []api.Interval{}}
	for _, iv := range s.ring.Snapshot() {
		resp.LatestSeq = iv.Seq
		if iv.Seq > since {
			resp.Intervals = append(resp.Intervals, iv.Interval)
		}
	}
	writeJSON(w, resp)
}

func (s *Server) functions(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r.URL.Query(), true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, Functions(s.ring.Snapshot(), q.window, q.filter, q.n))
}

func (s *Server) processes(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r.URL.Query(), true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, Processes(s.ring.Snapshot(), q.window, q.filter, q.n))
}

func (s *Server) flame(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r.URL.Query(), false)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, Flame(s.ring.Snapshot(), q.window, q.filter))
}

func (s *Server) endpoints(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r.URL.Query(), true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, Endpoints(s.ring.Snapshot(), q.window, q.filter, q.n, endpoint.Default))
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	h := api.HealthResponse{
		Status: "waiting", Version: "v1",
		Event: s.info.Event, Source: s.info.Source, IdleWatts: s.info.IdleWatts, IdleSource: s.info.IdleSource,
		FreqHz: s.info.FreqHz, CPUs: s.info.CPUs, IntervalMS: s.info.Interval.Milliseconds(),
		Keep: s.ring.Cap(), Held: s.ring.Len(),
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
	writeJSON(w, h)
}

type query struct {
	window time.Duration
	filter api.Filter
	n      int
}

// parseQuery reads window (a Go duration such as 30s or 5m, or "all"), pid, comm
// and, when withN, n (0 = all rows).
func parseQuery(v url.Values, withN bool) (query, error) {
	q := query{window: api.DefaultWindow, n: api.DefaultN}
	switch w := v.Get("window"); w {
	case "":
	case "all":
		q.window = math.MaxInt64
	default:
		d, err := time.ParseDuration(w)
		if err != nil || d <= 0 {
			return q, fmt.Errorf("window: want a positive duration such as 30s, or all (got %q)", w)
		}
		q.window = d
	}
	if p := v.Get("pid"); p != "" {
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return q, fmt.Errorf("pid: not a valid pid (%q)", p)
		}
		q.filter.PID = uint32(n)
	}
	q.filter.Comm = v.Get("comm")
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
