package web

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"sort"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/auth"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/compare"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
	"github.com/AkileshD/Eco-BPF-real-/demo/loadgen/load"
	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

// GET /staff-room/api/state: everything the Staff Room page shows. It is the public
// status (status.go) plus the controls' values, the built-in load's numbers, and two
// live gauges: the app's CPU use (from the OS) and, when EcoBPF answers, the
// estimated watts of each feature's active version.

// liveWindow is how far back the live energy looks.
const liveWindow = 5 * time.Second

type energyStatus struct {
	OK   bool   `json:"ok"`
	URL  string `json:"url"`
	Text string `json:"text"`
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
	return st
}

type actionJSON struct {
	Action    string  `json:"action"`
	Requests  uint64  `json:"requests"`
	Errors    uint64  `json:"errors"`
	ReqPerSec float64 `json:"req_per_s"`
	MeanMS    float64 `json:"mean_ms"`
	P95MS     float64 `json:"p95_ms"`
	LastError string  `json:"last_error,omitempty"`
}

type trafficJSON struct {
	Running   bool           `json:"running"`
	Users     int            `json:"users"`
	Rate      float64        `json:"rate"`
	Mix       map[string]int `json:"mix"`
	ReqPerSec float64        `json:"req_per_s"`
	Requests  uint64         `json:"requests"`
	Errors    uint64         `json:"errors"`
	ElapsedS  float64        `json:"elapsed_s"`
	Actions   []actionJSON   `json:"actions"` // empty while stopped
}

type reseedJSON struct {
	Target   int     `json:"target"`
	Done     int     `json:"done"`
	Total    int     `json:"total"`
	Pct      int     `json:"pct"` // rounded down, so 100 only when done
	Seconds  float64 `json:"seconds"`
	Finished bool    `json:"finished"`
	Err      string  `json:"error"`
}

// hotJSON is one feature's request counter and time in its hot function, both since
// start; the page turns two polls into "requests a second" and "ms per request".
type hotJSON struct {
	Requests uint64  `json:"requests"`
	BusyMS   float64 `json:"busy_ms"`
}

// liveFunc is one of the app's busiest functions right now (estimate).
type liveFunc struct {
	Function string  `json:"function"` // short name, e.g. search.rankNaive
	SelfW    float64 `json:"self_w"`
}

// liveEnergy is EcoBPF's view of On Campus over the last liveWindow (estimates).
type liveEnergy struct {
	WindowS float64            `json:"window_s"`
	AppW    float64            `json:"app_w"` // the whole process
	Slots   map[string]float64 `json:"slots"` // slot → watts of its active version (function + helpers)
	Top     []liveFunc         `json:"top"`   // by self energy, at most 5
}

type limitsJSON struct {
	CostMin   int   `json:"cost_min"`
	CostMax   int   `json:"cost_max"`
	LimitMax  int   `json:"limit_max"`
	UsersMax  int   `json:"users_max"`
	RateMax   int   `json:"rate_max"`
	SettleMax int   `json:"settle_max"`
	RunMin    int   `json:"run_min"`
	RunMax    int   `json:"run_max"`
	RoundsMax int   `json:"rounds_max"`
	Settle    int   `json:"settle"` // defaults
	Run       int   `json:"run"`
	Sizes     []int `json:"sizes"`
}

type stateJSON struct {
	Status
	Energy    energyStatus       `json:"energy"`
	Busy      string             `json:"busy"` // "", "reseed" or "race"
	Knobs     knobs              `json:"knobs"`
	Limits    limitsJSON         `json:"limits"`
	Actions   []string           `json:"actions"` // the traffic mix's keys, in order
	Traffic   trafficJSON        `json:"traffic"`
	Scenario  string             `json:"scenario"` // what the traffic came from; "" = set by hand
	Scenarios []scenario         `json:"scenarios"`
	Reseed    reseedJSON         `json:"reseed"`
	Hot       map[string]hotJSON `json:"hot"` // endpoint → counters
	Cores     int                `json:"cores"`
	CPUS      float64            `json:"cpu_s"` // the process's CPU time so far; -1 if unknown
	Live      *liveEnergy        `json:"live_energy"`
}

func (s *Server) apiState(w http.ResponseWriter, r *http.Request) {
	st := stateJSON{
		Status: s.status(), Energy: s.energyStatus(r.Context()), Knobs: s.currentKnobs(), Scenarios: scenarios,
		Hot: map[string]hotJSON{}, Cores: runtime.GOMAXPROCS(0), CPUS: -1,
		Limits: limitsJSON{CostMin: auth.MinCost, CostMax: auth.MaxCost, LimitMax: maxLimit, UsersMax: maxUsers, RateMax: maxRate,
			SettleMax: maxSettle, RunMin: minRun, RunMax: maxRun, RoundsMax: maxRounds, Settle: int(compare.DefaultSettle / time.Second),
			Run: int(compare.DefaultRun / time.Second), Sizes: dataSizes},
	}
	for _, a := range load.Actions {
		st.Actions = append(st.Actions, string(a))
	}
	for _, e := range Endpoints {
		st.Hot[e] = hotJSON{Requests: s.hot.count(e)(), BusyMS: float64(s.hot.busy(e)()) / float64(time.Millisecond)}
	}
	if cpu, ok := processCPU(); ok {
		st.CPUS = cpu.Seconds()
	}

	s.staff.mu.Lock()
	runner, t := s.staff.runner, s.staff.traffic
	st.Busy, st.Scenario = s.staff.busy, s.staff.scenario
	rs := s.staff.reseed
	s.staff.mu.Unlock()

	st.Traffic = trafficJSON{Running: runner != nil, Users: t.Users, Rate: t.Rate, Mix: map[string]int{}, Actions: []actionJSON{}}
	for _, a := range load.Actions {
		st.Traffic.Mix[string(a)] = t.Mix.Weight(a)
	}
	if runner != nil {
		ls := runner.Stats()
		st.Traffic.ReqPerSec, st.Traffic.Requests, st.Traffic.Errors, st.Traffic.ElapsedS = ls.ReqPerSec, ls.Requests, ls.Errors, ls.Elapsed.Seconds()
		for _, a := range ls.Actions {
			st.Traffic.Actions = append(st.Traffic.Actions, actionJSON{Action: string(a.Action), Requests: a.Requests, Errors: a.Errors,
				ReqPerSec: a.ReqPerSec, MeanMS: ms(a.Mean), P95MS: ms(a.P95), LastError: a.LastError})
		}
	}

	st.Reseed = reseedJSON{Target: rs.Target, Done: rs.Done, Total: rs.Total, Err: rs.Err, Finished: !rs.Finished.IsZero()}
	end := rs.Finished
	if end.IsZero() {
		end = time.Now()
	}
	if !rs.Started.IsZero() {
		st.Reseed.Seconds = end.Sub(rs.Started).Seconds()
	}
	if rs.Total > 0 {
		st.Reseed.Pct = 100 * rs.Done / rs.Total
	}

	if st.Energy.OK {
		st.Live = s.liveEnergy(r.Context())
	}
	writeJSON(w, http.StatusOK, st)
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// GET /staff-room/api/lanes: the estimated watts of every feature over the last five
// minutes, for the curves beside the versions.

const (
	lanesWindow = 5 * time.Minute
	lanesPoints = 150
)

type lanesJSON struct {
	Times []time.Time          `json:"times"` // when each value ends; empty without EcoBPF
	Slots map[string][]float64 `json:"slots"` // no entry = no samples
}

func (s *Server) apiLanes(w http.ResponseWriter, r *http.Request) {
	out := lanesJSON{Times: []time.Time{}, Slots: map[string][]float64{}}
	if s.opts.Energy == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	// All versions of a feature count, so that the curve goes on when it is switched.
	q := api.Query{Window: lanesWindow, PID: uint32(os.Getpid()), Points: lanesPoints}
	slot := map[string]string{} // function: whose feature it is
	for _, sw := range s.reg.Switches() {
		for _, v := range sw.Variants() {
			for _, name := range append([]string{v.Func}, v.Helpers...) {
				slot[name] = sw.Name()
				q.Functions = append(q.Functions, name)
			}
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), healthWait)
	defer cancel()
	resp, err := s.opts.Energy.Functions(ctx, q)
	if err == nil && resp.Window.Curve != nil {
		out.Times = resp.Window.Curve.Times
		for _, f := range resp.Functions {
			name := slot[f.Function]
			if name == "" || len(f.TotalCurve) != len(out.Times) {
				continue
			}
			if out.Slots[name] == nil {
				out.Slots[name] = make([]float64, len(out.Times))
			}
			for i, watts := range f.TotalCurve {
				out.Slots[name][i] += watts
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// liveEnergy asks EcoBPF for On Campus's functions over the last liveWindow and sums
// each slot's active version (its function and helpers). Nil if EcoBPF does not
// answer in time.
func (s *Server) liveEnergy(ctx context.Context) *liveEnergy {
	ctx, cancel := context.WithTimeout(ctx, healthWait)
	defer cancel()
	resp, err := s.opts.Energy.Functions(ctx, api.Query{Window: liveWindow, PID: uint32(os.Getpid()), N: 1 << 20})
	if err != nil {
		return nil
	}
	secs := resp.Window.To.Sub(resp.Window.From).Seconds()
	if secs <= 0 {
		return nil
	}
	le := &liveEnergy{WindowS: secs, Slots: map[string]float64{}}
	active := map[string]variant.Info{}
	for _, sw := range s.reg.Switches() {
		active[sw.Name()] = sw.Active()
		le.Slots[sw.Name()] = 0
	}
	var top []liveFunc
	for _, f := range resp.Functions {
		if f.PID != uint32(os.Getpid()) {
			continue
		}
		le.AppW += f.SelfJ / secs
		for name, a := range active {
			if a.Owns(f.Function) {
				le.Slots[name] += f.TotalJ / secs
			}
		}
		if f.SelfJ > 0 {
			top = append(top, liveFunc{Function: variant.Short(f.Function), SelfW: f.SelfJ / secs})
		}
	}
	sort.Slice(top, func(i, j int) bool { return top[i].SelfW > top[j].SelfW })
	le.Top = top[:min(5, len(top))]
	return le
}
