// Package api holds the wire types of EcoBPF's versioned JSON API (/api/v1) and a
// small read-only client for it. It only needs the standard library, so tools that
// talk to the agent (the dashboard's tests, On Campus's Staff Room) can import it
// without pulling in eBPF code.
//
// Every per-function, per-process and per-stack number is an estimate.
// Energies are in joules unless a key ends in _uj.
package api

import "time"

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
	PathHealth    = Version + "/health"
	PathHistory   = Version + "/history"
	PathPrograms  = Version + "/programs"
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
}

// Function is one function of one process, summed over a window.
type Function struct {
	Rank     int     `json:"rank"`
	SelfJ    float64 `json:"self_j"`
	TotalJ   float64 `json:"total_j"`
	SelfPct  float64 `json:"self_pct"` // of Window.ShownJ
	TotalPct float64 `json:"total_pct"`
	Function string  `json:"function"`
	Module   string  `json:"module"`
	PID      uint32  `json:"pid"`
	Comm     string  `json:"comm"`
	Service
	// SelfWeight and TotalWeight are the summed sample weights behind SelfJ and
	// TotalJ, in the unit of the interval's event: CPU cycles, or ns on cpu-clock.
	// There is no per-function sample count: the eBPF map sums weight per stack.
	SelfWeight  uint64 `json:"self_weight"`
	TotalWeight uint64 `json:"total_weight"`
}

// FunctionsResponse is GET /functions?window=&pid=&comm=&service=&n=. Here and in the next
// four, from= and to= (RFC 3339 times) ask for a time in the past instead of window=.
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
	PID     uint32   `json:"pid"`
	Comm    string   `json:"comm"`
	Service string   `json:"service"` // /processes has the rest about it
	Frames  []string `json:"frames"`  // root first, leaf last; the leaf gets EnergyJ as self
	EnergyJ float64  `json:"energy_j"`
}

// FlameResponse is GET /flame?window=&pid=&comm=&service=. Σ stacks energy_j over all
// processes = Σ self of all functions.
type FlameResponse struct {
	Window Window  `json:"window"`
	Count  int     `json:"count"`
	Stacks []Stack `json:"stacks"` // by energy descending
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
	Functions []HistoryFunction `json:"functions"`  // the ones that used the most, first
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

// ProgramsResponse is GET /programs?window=, or ?from=&to=: every program that used the CPU
// in that time (S36). It sums up the saved minutes that start in it.
type ProgramsResponse struct {
	Node       string    `json:"node"`
	From       time.Time `json:"from"`
	To         time.Time `json:"to"`
	Seconds    float64   `json:"seconds"`    // recorded in that time; minutes saved by an older agent do not count
	PackageJ   float64   `json:"package_j"`  // used in them, idle included
	Programs   []Program `json:"programs"`   // by energy descending
	Unreadable int       `json:"unreadable"` // saved minutes that could not be read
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
}

// Error is the body of every non-200 answer.
type Error struct {
	Error string `json:"error"`
}
