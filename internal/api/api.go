// Package api holds the wire types of EcoBPF's versioned JSON API (/api/v1) and a
// small read-only client for it. It needs no eBPF code, so tools that talk to the agent (the
// dashboard's tests, On Campus's Staff Room) can import it too.
//
// Every per-function, per-process and per-stack number is an estimate. margin_j is its ±:
// how far chance alone can move it, because the agent only takes samples (package chance).
// It is 0 if nobody knows how many samples there were, for anything saved before 2026-12-26.
// Energies are in joules unless a key ends in _uj.
package api

import (
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
)

// Version is the path prefix of every endpoint.
const Version = "/api/v1"

// Endpoint paths.
const (
	PathIntervals = Version + "/intervals"
	PathFunctions = Version + "/functions"
	PathProcesses = Version + "/processes"
	PathFlame     = Version + "/flame"
	PathEndpoints = Version + "/endpoints"
	PathServices  = Version + "/services"
	PathRequests  = Version + "/requests"
	PathXray      = Version + "/xray"
	PathHealth    = Version + "/health"
	PathHistory   = Version + "/history"
	PathPrograms  = Version + "/programs"
	PathFlow      = Version + "/flow"
	PathSpikes    = Version + "/spikes"
	PathOdd       = Version + "/odd"
)

// Query defaults.
const (
	// DefaultWindow is the window of /functions, /processes and /flame when the
	// request gives none.
	DefaultWindow = 10 * time.Second
	// DefaultN is how many rows /functions and /processes return when the request
	// gives no n.
	DefaultN = 100
	// DefaultHistory is the window of /history and /programs when the request gives none.
	DefaultHistory = 24 * time.Hour
	// MaxPoints is the most points a curve can have (points=). An answer with thousands of curves
	// has fewer points in each.
	MaxPoints = 2000
)

// Health is sampler health for one interval, summed over CPUs.
type Health struct {
	CPUSamples    uint64 `json:"cpu_samples"` // non-idle samples
	Idle          uint64 `json:"idle"`        // samples that hit the idle task
	Dropped       uint64 `json:"dropped"`     // counts map full
	StackErrors   uint64 `json:"stack_errors"`
	MissingStacks int    `json:"missing_stacks"`
}

// Service is the container, pod or systemd service that a process belongs to (S30). All
// three are "" in history saved before 2026-12-26.
type Service struct {
	Name   string `json:"service"`      // caddy.service, a container's name, namespace/pod, or [unknown]
	Kind   string `json:"service_kind"` // systemd, container, pod, or cgroup if it is none of them
	Cgroup string `json:"cgroup"`       // the path of its cgroup, such as /system.slice/caddy.service
}

// ProcessEnergy is one process's estimated energy.
type ProcessEnergy struct {
	PID  uint32 `json:"pid"`
	Comm string `json:"comm"`
	Service
	EnergyJ float64 `json:"energy_j"`
	Pct     float64 `json:"pct"` // of the shown energy (after filters)
	// Samples and MarginJ are only there in /processes.
	Samples uint64  `json:"samples,omitempty"`
	MarginJ float64 `json:"margin_j,omitempty"`
}

// Interval is one attributed interval as /intervals returns it.
type Interval struct {
	Seq        uint64    `json:"seq"`  // 1, 2, 3, ... per agent run; use it as ?since=
	Time       time.Time `json:"time"` // end of the interval
	IntervalMS int64     `json:"interval_ms"`
	Event      string    `json:"event"`
	Source     string    `json:"source"`
	CPUs       int       `json:"cpus"`
	IdleWatts  float64   `json:"idle_watts"`
	Health     Health    `json:"health"`

	PackageJ           float64 `json:"package_j"`
	IdleJ              float64 `json:"idle_j"`
	ActiveJ            float64 `json:"active_j"`
	UnattributedJ      float64 `json:"unattributed_j"`
	IdleExceedsPackage bool    `json:"idle_exceeds_package"`
	InvariantErrUJ     float64 `json:"invariant_err_uj"`
	InvariantOK        bool    `json:"invariant_ok"`

	Functions int             `json:"functions"` // functions attributed in this interval
	Processes []ProcessEnergy `json:"processes"` // all processes, by energy descending
}

// IntervalsResponse is GET /intervals?since=, or ?from=&to=.
type IntervalsResponse struct {
	Node      string     `json:"node"`
	LatestSeq uint64     `json:"latest_seq"` // 0 before the first interval
	Intervals []Interval `json:"intervals"`  // oldest first
}

// Filter echoes the filter of a request. Filters only choose what is shown: energy is
// always split over all samples.
type Filter struct {
	PID     uint32 `json:"pid"`     // 0 = all
	Comm    string `json:"comm"`    // "" = all
	Service string `json:"service"` // "" = all
}

// Window describes the intervals a /functions, /processes or /flame answer sums over.
// An interval belongs to the window when its midpoint is within Seconds of the end of
// the newest interval, or between the request's from and to.
type Window struct {
	Node      string    `json:"node"`      // the machine; see serve -node
	Seconds   float64   `json:"seconds"`   // requested window length
	CoveredS  float64   `json:"covered_s"` // length of all intervals summed; see Covered
	Intervals int       `json:"intervals"` // intervals summed
	FirstSeq  uint64    `json:"first_seq"`
	LastSeq   uint64    `json:"last_seq"`
	From      time.Time `json:"from"` // start of the oldest interval summed
	To        time.Time `json:"to"`   // end of the newest
	Filter    Filter    `json:"filter"`

	PackageJ      float64 `json:"package_j"`
	IdleJ         float64 `json:"idle_j"`
	ActiveJ       float64 `json:"active_j"`
	UnattributedJ float64 `json:"unattributed_j"`
	ShownJ        float64 `json:"shown_j"` // energy of the processes that pass the filter

	// InvariantErrUJ is Σ self (all functions, unfiltered) + unattributed − active
	// over the window, in µJ. InvariantOK is false when it is outside 1e-9 relative.
	InvariantErrUJ float64 `json:"invariant_err_uj"`
	InvariantOK    bool    `json:"invariant_ok"`

	// All samples of the window, whatever the filter. Margin needs them.
	chance.Basis

	Curve *Curve `json:"curve,omitempty"` // only with points=
}

// Covered is the time that the window's energy is from, in seconds: divide joules by it to get
// watts. It is less than From to To if something in between is missing, for example because the
// computer slept.
func (w Window) Covered() float64 {
	if w.CoveredS > 0 {
		return w.CoveredS
	}
	return w.To.Sub(w.From).Seconds() // from an agent or a file from before 2026-12-30
}

// Margin is the ± of a part of the window's energy, such as a few of its stacks. Samples and
// variances of stacks add up like their joules.
func (w Window) Margin(energyJ float64, b chance.Basis) float64 {
	return chance.Margin(energyJ, b, w.ActiveJ-w.UnattributedJ, w.Basis)
}

// Curve is the power over a window, to draw it with: one value, in watts, for each part of
// the window. There are about as many parts as points= asks for, all equally long except for
// the first and the last one.
type Curve struct {
	Times   []time.Time `json:"times"` // when each part ends
	Package []float64   `json:"package_w"`
	Idle    []float64   `json:"idle_w"`
	Shown   []float64   `json:"shown_w"` // the processes that pass the filter
}

// Function is one function of one process, or with by=program of one program, summed over a
// window. A program is every process with one name in one service.
type Function struct {
	Rank     int     `json:"rank"`
	SelfJ    float64 `json:"self_j"`
	TotalJ   float64 `json:"total_j"`
	SelfPct  float64 `json:"self_pct"` // of Window.ShownJ
	TotalPct float64 `json:"total_pct"`
	Function string  `json:"function"`
	Module   string  `json:"module"`
	PID      uint32  `json:"pid"` // 0 if there are several
	Comm     string  `json:"comm"`
	Service
	// Processes is how many processes this adds up. Only with by=program.
	Processes int `json:"processes,omitempty"`
	// SelfWeight and TotalWeight are the summed sample weights behind SelfJ and
	// TotalJ, in the unit of the interval's event: CPU cycles, or ns on cpu-clock.
	SelfWeight  uint64 `json:"self_weight"`
	TotalWeight uint64 `json:"total_weight"`
	// The margins are the ± of SelfJ and TotalJ, from this many samples.
	SelfSamples  uint64  `json:"self_samples"`
	TotalSamples uint64  `json:"total_samples"`
	SelfMarginJ  float64 `json:"self_margin_j"`
	TotalMarginJ float64 `json:"total_margin_j"`

	// SelfCurve and TotalCurve are in watts, over the parts of Window.Curve. Only with points=.
	SelfCurve  []float64 `json:"self_curve,omitempty"`
	TotalCurve []float64 `json:"total_curve,omitempty"`
}

// FunctionsResponse is GET /functions?window=&pid=&comm=&service=&by=&function=&points=&n=. Here
// and in the next five, from= and to= (RFC 3339 times) ask for a time in the past instead of
// window=. by=program adds up the processes of each program. function= is a full name and can be
// there several times; with points=, everything comes with a curve.
type FunctionsResponse struct {
	Window    Window     `json:"window"`
	Count     int        `json:"count"`     // functions before the n cut
	Functions []Function `json:"functions"` // by self, then total, descending
}

// ProcessesResponse is GET /processes?window=&pid=&comm=&service=&n=.
type ProcessesResponse struct {
	Window    Window          `json:"window"`
	Count     int             `json:"count"` // processes before the n cut
	Processes []ProcessEnergy `json:"processes"`
}

// Stack is one folded stack of one process, summed over a window.
type Stack struct {
	PID          uint32   `json:"pid"`
	Comm         string   `json:"comm"`
	Service      string   `json:"service"` // /processes has the rest about it
	Frames       []string `json:"frames"`  // root first, leaf last; the leaf gets EnergyJ as self
	EnergyJ      float64  `json:"energy_j"`
	chance.Basis          // for the ± of any group of stacks: see Window.Margin

	// Curve is in watts, over the parts of Window.Curve. Only with points=.
	Curve []float64 `json:"curve,omitempty"`
}

// FlameResponse is GET /flame?window=&pid=&comm=&service=&points=. Σ stacks energy_j over all
// processes = Σ self of all functions.
type FlameResponse struct {
	Window Window  `json:"window"`
	Count  int     `json:"count"`
	Stacks []Stack `json:"stacks"` // by energy descending
}

// FlowResponse is GET /flow?window=&pid=&comm=&service=&points=: the way of the energy through
// every program (S47). Σ programs energy_j = window.shown_j.
type FlowResponse struct {
	Window   Window        `json:"window"`
	Programs []FlowProgram `json:"programs"` // by energy descending
}

// FlowProgram is every process with one name in one service.
type FlowProgram struct {
	Comm    string     `json:"comm"`
	Service string     `json:"service"`
	PIDs    []uint32   `json:"pids"`
	EnergyJ float64    `json:"energy_j"`
	MarginJ float64    `json:"margin_j"`
	Samples uint64     `json:"samples"`
	Steps   []FlowStep `json:"steps"`           // a server's requests and the work outside them; for other programs, functions
	More    int        `json:"more"`            // see FlowStep
	Curve   []float64  `json:"curve,omitempty"` // watts in each part of the window (window.curve), only with points=; steps and burned have it too
}

// FlowStep is one stop on the way: a request, one of the program's own functions, or work
// without any own code. Its energy went on to Steps, or was used in Burned: in the function
// itself and in library code that it called.
type FlowStep struct {
	Name      string     `json:"name"`       // of a function in full; in words for the kinds outside and other
	Kind      string     `json:"kind"`       // request, outside, function or other
	StartedBy string     `json:"started_by"` // for own work outside requests: the function that handed it over, or ""
	EnergyJ   float64    `json:"energy_j"`
	MarginJ   float64    `json:"margin_j"`
	Samples   uint64     `json:"samples"`
	Steps     []FlowStep `json:"steps"`  // by energy descending
	Burned    []Burned   `json:"burned"` // by energy descending
	More      int        `json:"more"`   // how many of both are left out, because each has less than 0.5% of all energy
	Curve     []float64  `json:"curve,omitempty"`
}

// Burned is the energy that a function itself used on this way.
type Burned struct {
	Function string    `json:"function"`
	EnergyJ  float64   `json:"energy_j"`
	MarginJ  float64   `json:"margin_j"`
	Samples  uint64    `json:"samples"`
	Curve    []float64 `json:"curve,omitempty"`
}

// EndpointsResponse is GET /endpoints?window=&pid=&comm=&service=&n=: joules per request
// handler over a window (S12). Each stack's energy goes to the handler frame found in
// it (Go net/http servers, and Caddy by module; see internal/endpoint). Σ endpoints
// energy_j + other_j = window.shown_j.
type EndpointsResponse struct {
	Window    Window           `json:"window"`
	Count     int              `json:"count"`     // endpoints before the n cut
	Endpoints []EndpointEnergy `json:"endpoints"` // by energy descending
	OtherJ    float64          `json:"other_j"`   // shown energy in stacks with no handler frame
	Note      string           `json:"note"`
}

// EndpointEnergy is one handler of one process, summed over a window. An estimate,
// like every per-function number.
type EndpointEnergy struct {
	Rank     int    `json:"rank"`
	Endpoint string `json:"endpoint"` // the handler without its package path, e.g. web.(*Server).search; for Caddy, the module, e.g. file_server
	Handler  string `json:"handler"`  // the full handler function name
	PID      uint32 `json:"pid"`
	Comm     string `json:"comm"`
	Service
	EnergyJ float64 `json:"energy_j"`
	Pct     float64 `json:"pct"` // of window.shown_j
	Samples uint64  `json:"samples"`
	MarginJ float64 `json:"margin_j"`
}

// ServicesResponse is GET /services?window=&pid=&comm=&service=&n=: joules per container,
// pod and systemd service. Every process is in one of the rows, so Σ services energy_j =
// window.shown_j.
type ServicesResponse struct {
	Window   Window          `json:"window"`
	Count    int             `json:"count"`    // services before the n cut
	Services []ServiceEnergy `json:"services"` // by energy descending
}

// ServiceEnergy is one service, with all its processes, summed over a window.
type ServiceEnergy struct {
	Rank int `json:"rank"`
	Service
	EnergyJ float64 `json:"energy_j"`
	Pct     float64 `json:"pct"` // of window.shown_j
	Samples uint64  `json:"samples"`
	MarginJ float64 `json:"margin_j"`
}

// RequestsResponse is GET /requests?window=&pid=&comm=&service=&n=&by=: joules per page of
// every Go web server that had a request (serve -requests). by=site sums them per host. The
// window counts only the time when the agent looked at requests. In the history, a minute has
// the 50 pages of each server that used the most by name, and the rest in more_j.
type RequestsResponse struct {
	Window  Window         `json:"window"`
	Servers []ServerEnergy `json:"servers"` // by energy descending
}

// ServerEnergy is one web server over a window. Its pages, more_j and rest_j add up to its
// energy_j.
type ServerEnergy struct {
	PID  uint32 `json:"pid"`
	Comm string `json:"comm"`
	Service
	EnergyJ  float64      `json:"energy_j"` // of the whole process
	Samples  uint64       `json:"samples"`
	MarginJ  float64      `json:"margin_j"`
	Requests uint64       `json:"requests"` // that began in the window
	Count    int          `json:"count"`    // pages before the n cut
	Pages    []PageEnergy `json:"pages"`    // by energy descending
	MoreJ    float64      `json:"more_j"`   // of pages that are not in the list: cut by n, or too many to tell apart
	RestJ    float64      `json:"rest_j"`   // for no page in particular, such as garbage collection
}

// PageEnergy is one kind of request: its method, its host and its path, in which {id} stands
// for a number or a secret. With by=site, only the host is given.
type PageEnergy struct {
	Method   string  `json:"method,omitempty"`
	Host     string  `json:"host"`
	Path     string  `json:"path,omitempty"`
	Requests uint64  `json:"requests"`
	EnergyJ  float64 `json:"energy_j"`
	Pct      float64 `json:"pct"` // of the server's energy_j
	Samples  uint64  `json:"samples"`
	MarginJ  float64 `json:"margin_j"`
}

// XrayResponse is GET /xray?window=&pid=&comm=&service=&method=&host=&path=&n=: when the
// requests for a page use their energy (serve -xray). Every kind of request that matches has a
// row. Only what the agent has in memory: the history on disk doesn't know it.
type XrayResponse struct {
	Window Window `json:"window"`
	Count  int    `json:"count"` // before the n cut
	Pages  []Xray `json:"pages"` // by energy descending
}

// Xray is one kind of request to one web server, before its answer was out and after that. The
// energies are the sum over all its requests: divided by their number, they are the average of
// one.
//
// Meanwhile is work that this page started on other goroutines, done after another request had
// begun or was answered. So it is not known whether that was before or after this page's
// answer, and it has no steps.
type Xray struct {
	PID  uint32 `json:"pid"`
	Comm string `json:"comm"`
	Service
	Method    string    `json:"method"`
	Host      string    `json:"host"`
	Path      string    `json:"path"`
	Requests  uint64    `json:"requests"` // that began in the window
	Before    XrayPhase `json:"before"`
	After     XrayPhase `json:"after"`
	Meanwhile XrayPhase `json:"meanwhile"`
}

// XrayPhase is the time before the answer, or the time after it. Its steps add up to its
// energy, and so does its work.
//
// Work of the kind request ran on the goroutine that answers the request: that is the energy in
// /requests. Everything else ran on other goroutines of the server. If only one page calls the
// function that started such work, it is that page's. Of the rest it is only known that this was
// the last request that began or was answered before it: with many requests at once, it can be
// for another one.
type XrayPhase struct {
	EnergyJ float64    `json:"energy_j"`
	Samples uint64     `json:"samples"`
	MarginJ float64    `json:"margin_j"`
	Steps   []XrayStep `json:"steps"` // from the beginning of the phase up to the last one with a sample
	Work    []XrayWork `json:"work"`  // by energy descending
}

// XrayStep is a part of the time since the request began, or since its answer. Each is as long
// as all before it together.
type XrayStep struct {
	FromMS   float64 `json:"from_ms"`
	ToMS     float64 `json:"to_ms"`
	RequestJ float64 `json:"request_j"` // on the goroutine that answers it
	BesideJ  float64 `json:"beside_j"`  // on other goroutines of the server
	Samples  uint64  `json:"samples"`
}

// XrayWork is the energy of one kind of work.
type XrayWork struct {
	Name      string  `json:"name"`       // a function in full, or in words what it is
	Kind      string  `json:"kind"`       // request, function (one of the program's own, on another goroutine) or other
	StartedBy string  `json:"started_by"` // the function that handed it over, or ""
	EnergyJ   float64 `json:"energy_j"`
	Samples   uint64  `json:"samples"`
	MarginJ   float64 `json:"margin_j"`
}

// HealthResponse is GET /health.
type HealthResponse struct {
	Status     string  `json:"status"` // "ok", or "waiting" before the first interval
	Version    string  `json:"version"`
	Node       string  `json:"node"` // the machine; see serve -node
	Event      string  `json:"event"`
	Source     string  `json:"source"`
	IdleWatts  float64 `json:"idle_watts"`
	IdleSource string  `json:"idle_source"` // -idle-watts, a calibration.json path, or none
	FreqHz     int     `json:"freq_hz"`
	CPUs       int     `json:"cpus"`
	IntervalMS int64   `json:"interval_ms"` // configured
	Keep       int     `json:"keep"`        // ring buffer capacity (intervals)
	Held       int     `json:"held"`        // intervals in the ring now
	Requests   bool    `json:"requests"`    // tells requests apart (serve -requests)
	Xray       bool    `json:"xray"`        // and knows when their answers are out (serve -xray)

	LastSeq      uint64     `json:"last_seq"`
	LastInterval *time.Time `json:"last_interval"` // null before the first interval
	Sampler      Health     `json:"sampler"`       // of the newest interval
	Skipped      uint64     `json:"skipped"`       // implausible RAPL intervals dropped
	LastError    string     `json:"last_error"`

	History *HistoryHealth `json:"history"` // null when nothing is saved on disk
}

// HistoryHealth is what the agent has saved on disk.
type HistoryHealth struct {
	LimitBytes int64      `json:"limit_bytes"`
	UsedBytes  int64      `json:"used_bytes"`
	Minutes    int        `json:"minutes"`    // files, one for each minute
	Oldest     *time.Time `json:"oldest"`     // start of the oldest one; null if there is none
	LastError  string     `json:"last_error"` // why the last minute could not be saved
}

// HistoryResponse is GET /history?window=, or ?from=&to=: one summary for each saved
// minute, to find a past spike in. The minute that is running is not in it yet.
type HistoryResponse struct {
	Node       string          `json:"node"`
	From       time.Time       `json:"from"`
	To         time.Time       `json:"to"`
	Minutes    []HistoryMinute `json:"minutes"`    // oldest first
	Unreadable int             `json:"unreadable"` // saved minutes that could not be read
}

// HistoryMinute sums up one saved minute.
type HistoryMinute struct {
	From      time.Time         `json:"from"`
	To        time.Time         `json:"to"`
	Seconds   float64           `json:"seconds"` // recorded in it; a restart leaves less than 60
	PackageJ  float64           `json:"package_j"`
	ActiveJ   float64           `json:"active_j"`
	PeakWatts float64           `json:"peak_watts"` // package power of its highest interval
	Functions []HistoryFunction `json:"functions"`  // the biggest ones, and the biggest of each of Programs
	Programs  []HistoryProgram  `json:"programs"`   // the biggest ones; null if saved before 2026-12-26
}

// HistoryProgram is every process with one name.
type HistoryProgram struct {
	Comm    string  `json:"comm"`
	EnergyJ float64 `json:"energy_j"`
}

// HistoryFunction is one of a program's own functions, with the library code it called.
// Work without an own function counts for the one its thread started with. Minutes saved
// before 2026-12-26 have no caller and no kind.
type HistoryFunction struct {
	Comm     string  `json:"comm"`
	Function string  `json:"function"`
	Caller   string  `json:"caller"` // the own function that called it for most of its energy; "" if none
	Kind     string  `json:"kind"`   // what it is if it is not the program's own, such as "the kernel"; "" if it is
	EnergyJ  float64 `json:"energy_j"`
}

// ProgramsResponse is GET /programs?window=&points=, or ?from=&to=: every program that used
// the CPU in that time (S36). It sums up the saved minutes that start in it.
type ProgramsResponse struct {
	Node       string    `json:"node"`
	From       time.Time `json:"from"`
	To         time.Time `json:"to"`
	Seconds    float64   `json:"seconds"`    // recorded in that time; minutes saved by an older agent do not count
	PackageJ   float64   `json:"package_j"`  // used in them, idle included
	Programs   []Program `json:"programs"`   // by energy descending
	Unreadable int       `json:"unreadable"` // saved minutes that could not be read

	Curve *Curve `json:"curve,omitempty"` // only with points=
}

// Program is every process with one name that runs one file.
type Program struct {
	Comm     string    `json:"comm"`     // [kernel] for all of the kernel's own threads, ? for processes that ended too soon
	File     string    `json:"file"`     // as the program sees it: a container has its own paths. "" for these two, ? if unknown
	Services []string  `json:"services"` // where it ran; /services has the rest about them
	Seconds  float64   `json:"seconds"`  // of the minutes in which it used the CPU
	EnergyJ  float64   `json:"energy_j"` // an estimate
	First    time.Time `json:"first"`    // when the first of these minutes started
	Last     time.Time `json:"last"`     // when the last one ended

	Curve []float64 `json:"curve,omitempty"` // in watts, over the parts of the response's curve
}

// Error is the body of every non-200 answer.
type Error struct {
	Error string `json:"error"`
}
