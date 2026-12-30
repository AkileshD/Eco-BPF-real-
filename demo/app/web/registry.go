package web

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/attendance"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/auth"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/notices"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/report"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/search"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
)

// Endpoints whose hot function has variants. Each name is also the built-in load's
// action for it (demo/loadgen/load), which Compare needs to drive that endpoint.
const (
	EndpointNotices    = "notices"
	EndpointLogin      = "login"
	EndpointSearch     = "search"
	EndpointAttendance = "attendance"
	EndpointReport     = "report"
)

// Endpoints lists them in the order the Staff Room shows them (a student's day).
var Endpoints = []string{EndpointNotices, EndpointLogin, EndpointSearch, EndpointAttendance, EndpointReport}

// Registry holds On Campus's swappable hot functions (the S8a seam, M2: one per
// feature). Handlers read the active variant once per request, so a swap applies to
// the next request.
type Registry struct {
	Notices    *variant.Slot[notices.LatestFunc]
	Login      *variant.Slot[auth.CheckFunc]
	Search     *variant.Slot[search.RankFunc]
	Attendance *variant.Slot[attendance.CheckInFunc]
	Report     *variant.Slot[report.BuildFunc]
}

// NewRegistry registers every compiled-in variant; the first of each is active (the
// baseline: Standard, Naive, Row-by-row).
func NewRegistry() *Registry {
	return &Registry{
		Notices:    variant.NewSlot("notices", "Notice board", EndpointNotices, notices.Variants()...),
		Login:      variant.NewSlot("login", "Login check", EndpointLogin, auth.Variants()...),
		Search:     variant.NewSlot("search", "Search ranking", EndpointSearch, search.Variants()...),
		Attendance: variant.NewSlot("attendance", "Attendance check-in", EndpointAttendance, attendance.Variants()...),
		Report:     variant.NewSlot("report", "Report builder", EndpointReport, report.Variants()...),
	}
}

// Switches lists the slots in the order the Staff Room shows them.
func (r *Registry) Switches() []variant.Switch {
	return []variant.Switch{r.Notices, r.Login, r.Search, r.Attendance, r.Report}
}

// Switch returns the slot called name, or nil.
func (r *Registry) Switch(name string) variant.Switch {
	for _, s := range r.Switches() {
		if s.Name() == name {
			return s
		}
	}
	return nil
}

// Pick makes versions active by name, such as "search=optimized,report=batched".
func (r *Registry) Pick(versions string) error {
	for _, v := range strings.FieldsFunc(versions, func(c rune) bool { return c == ',' }) {
		name, version, _ := strings.Cut(v, "=")
		s := r.Switch(name)
		if s == nil {
			var known []string
			for _, s := range r.Switches() {
				known = append(known, s.Name())
			}
			return fmt.Errorf("%q has no versions: want %s", name, strings.Join(known, ", "))
		}
		if s.Set(version) != nil {
			var known []string
			for _, v := range s.Variants() {
				known = append(known, v.Name)
			}
			return fmt.Errorf("%s has no version %q: want %s", name, version, strings.Join(known, ", "))
		}
	}
	return nil
}

// hotCounter counts an endpoint's requests that ran its hot function, and the time
// spent in it (for Compare's "time per request").
type hotCounter struct {
	n    atomic.Uint64
	busy atomic.Int64 // nanoseconds
}

// hotCounters has one counter per endpoint in Endpoints; the map is never written
// after newHotCounters.
type hotCounters map[string]*hotCounter

func newHotCounters() hotCounters {
	c := hotCounters{}
	for _, e := range Endpoints {
		c[e] = &hotCounter{}
	}
	return c
}

// done counts one request of endpoint whose hot function started at start.
func (c hotCounters) done(endpoint string, start time.Time) {
	if h := c[endpoint]; h != nil {
		h.busy.Add(int64(time.Since(start)))
		h.n.Add(1)
	}
}

// count returns endpoint's request counter (always 0 for an unknown endpoint).
func (c hotCounters) count(endpoint string) func() uint64 {
	if h := c[endpoint]; h != nil {
		return h.n.Load
	}
	return func() uint64 { return 0 }
}

// busy returns endpoint's time-in-hot-function counter.
func (c hotCounters) busy(endpoint string) func() time.Duration {
	if h := c[endpoint]; h != nil {
		return func() time.Duration { return time.Duration(h.busy.Load()) }
	}
	return func() time.Duration { return 0 }
}
