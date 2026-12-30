package web

import (
	"encoding/json"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
)

// GET /staff-room/status.json is On Campus's read-only status for EcoBPF's dashboard
// (S11 Variants tab and the swap markers on its Live chart): the active variant of
// every slot, the recent variant swaps, and the running or last Compare.
//
// It is public on purpose and allows any origin: the dashboard is served by the
// agent on another port. It changes nothing and carries no user data, only variant
// names, request counts and estimated joules the agent already shows. It sits under
// /staff-room so a reseed does not gate it.

// StatusPath is the status endpoint's path.
const StatusPath = "/staff-room/status.json"

// maxSwaps is how many swaps the status keeps (oldest dropped first).
const maxSwaps = 50

// Swap is one change of a slot's active variant.
type Swap struct {
	Time time.Time `json:"time"`
	Slot string    `json:"slot"`
	From string    `json:"from"` // variant labels
	To   string    `json:"to"`
	Func string    `json:"func"` // the new active variant's symbol, as EcoBPF names it
	By   string    `json:"by"`   // "staff-room" or "compare"
}

// swapLog keeps the last maxSwaps swaps.
type swapLog struct {
	mu   sync.Mutex
	list []Swap
}

func (l *swapLog) add(s Swap) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.list = append(l.list, s)
	if len(l.list) > maxSwaps {
		l.list = append([]Swap(nil), l.list[len(l.list)-maxSwaps:]...)
	}
}

func (l *swapLog) snapshot() []Swap {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Swap{}, l.list...)
}

// setVariant makes name active in sw and logs the swap when the variant changed.
func (s *Server) setLogged(sw variant.Switch, name, by string) error {
	from := sw.Active()
	if err := sw.Set(name); err != nil {
		return err
	}
	to := sw.Active()
	if to.Name != from.Name {
		s.swaps.add(Swap{Time: time.Now(), Slot: sw.Name(), From: from.Label, To: to.Label, Func: to.Func, By: by})
	}
	return nil
}

// loggedSwitch is a slot whose Set goes through the swap log (Compare's switches).
type loggedSwitch struct {
	variant.Switch
	s  *Server
	by string
}

func (l loggedSwitch) Set(name string) error { return l.s.setLogged(l.Switch, name, l.by) }

// StatusVariant is one variant in the status.
type StatusVariant struct {
	Name    string   `json:"name"`
	Label   string   `json:"label"`
	Kind    string   `json:"kind"` // baseline, efficient or redundant (M2)
	About   string   `json:"about"`
	Func    string   `json:"func"`
	Helpers []string `json:"helpers"` // goroutine helpers whose energy counts as the variant's (M2)
	File    string   `json:"file"`
}

// StatusSlot is one hot function's slot.
type StatusSlot struct {
	Name     string          `json:"name"`
	Label    string          `json:"label"`
	Endpoint string          `json:"endpoint"`
	Active   StatusVariant   `json:"active"`
	Variants []StatusVariant `json:"variants"`
}

// StatusPhase is one variant's run in a Compare. Joules are estimates.
type StatusPhase struct {
	Variant     StatusVariant `json:"variant"`
	Requests    uint64        `json:"requests"`
	ReqPerSec   float64       `json:"req_per_s"`
	MSPerReq    float64       `json:"ms_per_request"` // time in the variant per request (M2)
	HaveEnergy  bool          `json:"have_energy"`
	EnergyJ     float64       `json:"energy_j"`
	JPerRequest float64       `json:"j_per_request"`
	AtMost      bool          `json:"at_most"` // no sample hit it, so j_per_request is only a limit
	Note        string        `json:"note"`
}

// StatusResult is a finished Compare.
type StatusResult struct {
	Slot      string        `json:"slot"`
	SlotLabel string        `json:"slot_label"`
	Started   time.Time     `json:"started"`
	Finished  time.Time     `json:"finished"`
	Phases    []StatusPhase `json:"phases"`
	Winner    string        `json:"winner"`
	SavingPct float64       `json:"saving_pct"`
	Note      string        `json:"note"`
}

// StatusCompare is the Compare part of the status.
type StatusCompare struct {
	Running bool          `json:"running"`
	Pair    string        `json:"pair"`
	Phase   int           `json:"phase"`
	Variant string        `json:"variant"`
	Stage   string        `json:"stage"`
	LeftS   float64       `json:"left_s"`
	Error   string        `json:"error"`
	Last    *StatusResult `json:"last"` // null before the first finished Compare
}

// Status is the body of GET /staff-room/status.json.
type Status struct {
	App      string        `json:"app"`
	PID      int           `json:"pid"`
	Time     time.Time     `json:"time"`
	Students int           `json:"students"`
	Slots    []StatusSlot  `json:"slots"`
	Swaps    []Swap        `json:"swaps"` // oldest first
	Compare  StatusCompare `json:"compare"`
}

func statusVariant(i variant.Info) StatusVariant {
	return StatusVariant{Name: i.Name, Label: i.Label, Kind: i.Kind, About: i.About, Func: i.Func,
		Helpers: append([]string{}, i.Helpers...), File: i.File}
}

// status builds the current Status.
func (s *Server) status() Status {
	st := Status{App: "On Campus", PID: os.Getpid(), Time: time.Now(), Students: int(s.students.Load()),
		Slots: []StatusSlot{}, Swaps: s.swaps.snapshot()}
	for _, sw := range s.reg.Switches() {
		slot := StatusSlot{Name: sw.Name(), Label: sw.Label(), Endpoint: sw.Endpoint(), Active: statusVariant(sw.Active())}
		for _, v := range sw.Variants() {
			slot.Variants = append(slot.Variants, statusVariant(v))
		}
		st.Slots = append(st.Slots, slot)
	}
	s.staff.mu.Lock()
	c := s.staff.cmp
	s.staff.mu.Unlock()
	st.Compare = StatusCompare{Running: c.Running, Pair: c.Pair, Error: c.Err}
	if c.Running {
		st.Compare.Phase, st.Compare.Variant, st.Compare.Stage = c.Status.Phase, c.Status.Variant, c.Status.Stage
		st.Compare.LeftS = c.Status.Left.Seconds()
	}
	if r := c.Result; r != nil {
		last := &StatusResult{Slot: r.Slot, SlotLabel: r.SlotLabel, Started: r.Started, Finished: r.Finished,
			Winner: r.Winner, SavingPct: r.Saving, Note: r.Note}
		for _, p := range r.Phases {
			last.Phases = append(last.Phases, StatusPhase{
				Variant: statusVariant(p.Variant), Requests: p.Requests, ReqPerSec: p.ReqPerSec, MSPerReq: p.MsPerRequest,
				HaveEnergy: p.HaveEnergy, EnergyJ: p.EnergyJ, JPerRequest: p.JPerRequest, AtMost: p.AtMost, Note: p.Note,
			})
		}
		st.Compare.Last = last
	}
	return st
}

func (s *Server) statusJSON(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if err := json.NewEncoder(w).Encode(s.status()); err != nil {
		s.serverError(w, r, err)
	}
}
