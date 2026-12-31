// Package compare runs the Staff Room's Compare: two variants of one hot function,
// one after the other under the same load, and their estimated joules per request.
//
// They can take turns, too (Config.Rounds). Every other round starts with the other variant
// (A B B A), so what drifts during the race, such as a CPU that gets warmer, favours neither.
// Then a variant wins only if each of its runs needed less than every run of the other.
//
// For each run: make the variant active, let the load settle, then measure for a fixed
// time while sampling the app's request counter. Keep the variant active until
// EcoBPF has published an interval that ends after the run, then ask EcoBPF (read-only,
// /api/v1/functions) for the variant function's total joules in On Campus's process
// over the run window. Joules per request = that energy ÷ the requests the app counted
// for the endpoint inside the same window (EcoBPF reports the window's exact start and
// end, and the counter samples are interpolated to it).
//
// Only the variant's own function is counted (its inclusive total, which takes in
// what it calls, such as SQLite for a report), plus the helpers it runs on its own
// goroutines (variant.Info.Helpers: a goroutine's stack does not hold the variant's
// frame), so the HTTP and template work that every variant shares does not blur the
// difference. Every joule figure is an estimate.
//
// A good variant can be so cheap that no sample hits it in the whole run. Then the ± of
// something that was never seen says how much it can have used at most, and it still wins
// against one that was seen often.
//
// Each phase also reports the time per request spent in the variant (from the app's
// own timer, Config.Busy), so a Race shows speed next to energy.
package compare

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
)

// EnergyAPI is the part of EcoBPF's read-only client that Compare uses.
// *api.Client implements it; tests use a fake.
type EnergyAPI interface {
	Health(ctx context.Context) (api.HealthResponse, error)
	Functions(ctx context.Context, q api.Query) (api.FunctionsResponse, error)
}

// Clock is time for Compare (tests use a fake one that never sleeps).
type Clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }
func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Defaults.
const (
	DefaultSettle = 3 * time.Second
	DefaultRun    = 20 * time.Second
	DefaultStep   = 100 * time.Millisecond
	allFunctions  = 1 << 20 // n for /functions: every row (the variant may rank low by self)
)

// Config is one comparison.
type Config struct {
	Switch      variant.Switch       // the hot function's slot
	A, B        string               // variant names; A runs first
	Rounds      int                  // how often each of them runs; zero = 1
	Settle, Run time.Duration        // of each run; zero = the defaults
	Count       func() uint64        // requests the app counted for Switch.Endpoint()
	Busy        func() time.Duration // optional: time the app spent in the hot function, summed
	API         EnergyAPI            // nil: no joules (the result says so)
	PID         uint32               // On Campus's process id, as EcoBPF sees it
	Step        time.Duration        // counter sampling step; zero = DefaultStep
	Clock       Clock                // nil = the real clock
	Progress    func(Status)         // optional
}

// Status is what a running comparison is doing.
type Status struct {
	Phase   int           // the run, 1 to Phases
	Phases  int           // two for each round
	Variant string        // label
	Stage   string        // "settling", "measuring", "waiting for EcoBPF"
	Left    time.Duration // of this stage
	Done    float64       // how much of the run is over, 0 to 1
}

// Phase is one run of a variant, or all its runs together.
type Phase struct {
	Variant      variant.Info
	Requests     uint64  // the app's count during the measured run
	Seconds      float64 // length of the measured run
	ReqPerSec    float64
	MsPerRequest float64 // mean time in the variant per request during the run (needs Config.Busy); 0 if unknown

	HaveEnergy     bool       // EcoBPF answered for this run
	Window         api.Window // the intervals EcoBPF summed (of a single run)
	EnergyJ        float64    // the variant function's total joules in the window (estimate)
	WindowRequests float64    // the app's count inside the window (interpolated)
	JPerRequest    float64    // EnergyJ / WindowRequests; 0 if there is no result
	AtMost         bool       // no sample hit the variant: JPerRequest is the most it can have used
	Note           string     // what is missing

	Runs   []Phase // the single runs, in order; empty in a single run
	unseen float64 // the most joules that a variant can use without a single sample
}

// Result is a finished comparison.
type Result struct {
	Slot, SlotLabel   string
	Started, Finished time.Time
	Phases            [2]Phase // A's and B's runs
	Winner            string   // label of the variant with fewer joules per request; "" if none
	Saving            float64  // percent fewer joules per request than the other; the least if the winner has AtMost
	Note              string   // why there is no winner
}

// Run runs both variants and puts the slot back to the variant that was active
// before. It returns an error only for a bad config or a cancelled ctx; EcoBPF not
// answering is part of the Result.
func Run(ctx context.Context, cfg Config) (Result, error) {
	if cfg.Switch == nil || cfg.Count == nil {
		return Result{}, errors.New("compare: no slot or request counter")
	}
	if cfg.A == cfg.B {
		return Result{}, errors.New("compare: pick two different variants")
	}
	infos := map[string]variant.Info{}
	for _, v := range cfg.Switch.Variants() {
		infos[v.Name] = v
	}
	for _, n := range []string{cfg.A, cfg.B} {
		if _, ok := infos[n]; !ok {
			return Result{}, fmt.Errorf("compare: %s has no variant %q", cfg.Switch.Name(), n)
		}
	}
	cfg.Rounds = max(cfg.Rounds, 1)
	if cfg.Settle <= 0 {
		cfg.Settle = DefaultSettle
	}
	if cfg.Run <= 0 {
		cfg.Run = DefaultRun
	}
	if cfg.Step <= 0 {
		cfg.Step = DefaultStep
	}
	if cfg.Clock == nil {
		cfg.Clock = realClock{}
	}
	before := cfg.Switch.Active().Name
	defer cfg.Switch.Set(before)

	res := Result{Slot: cfg.Switch.Name(), SlotLabel: cfg.Switch.Label(), Started: cfg.Clock.Now()}
	names, runs := [2]string{cfg.A, cfg.B}, [2][]Phase{}
	for round := range cfg.Rounds {
		order := [2]int{0, 1}
		if round%2 == 1 {
			order = [2]int{1, 0}
		}
		for i, side := range order {
			p, err := runPhase(ctx, cfg, 2*round+i+1, names[side])
			if err != nil {
				return res, err
			}
			runs[side] = append(runs[side], p)
		}
	}
	res.Phases = [2]Phase{together(runs[0]), together(runs[1])}
	res.Finished = cfg.Clock.Now()
	pickWinner(&res)
	return res, nil
}

// point is one sample of the app's request counter (and busy time).
type point struct {
	t    time.Time
	n    uint64
	busy time.Duration
}

// countAt is the counter at t, linear between samples and clamped to the ends.
func countAt(series []point, t time.Time) float64 {
	if len(series) == 0 {
		return 0
	}
	if !t.After(series[0].t) {
		return float64(series[0].n)
	}
	for i := 1; i < len(series); i++ {
		a, b := series[i-1], series[i]
		if !t.After(b.t) {
			span := b.t.Sub(a.t).Seconds()
			if span <= 0 {
				return float64(b.n)
			}
			f := t.Sub(a.t).Seconds() / span
			return float64(a.n) + f*(float64(b.n)-float64(a.n))
		}
	}
	return float64(series[len(series)-1].n)
}

func runPhase(ctx context.Context, cfg Config, num int, name string) (Phase, error) {
	if err := cfg.Switch.Set(name); err != nil {
		return Phase{}, err
	}
	p := Phase{Variant: cfg.Switch.Active()}
	clock := cfg.Clock
	busy := cfg.Busy
	if busy == nil {
		busy = func() time.Duration { return 0 }
	}
	series := []point{{clock.Now(), cfg.Count(), busy()}}
	sample := func() { series = append(series, point{clock.Now(), cfg.Count(), busy()}) }
	report := func(stage string, left time.Duration) {
		if cfg.Progress != nil {
			done := float64(clock.Now().Sub(series[0].t)) / float64(cfg.Settle+cfg.Run)
			cfg.Progress(Status{Phase: num, Phases: 2 * cfg.Rounds, Variant: p.Variant.Label, Stage: stage, Left: max(left, 0), Done: min(done, 1)})
		}
	}
	// waitUntil sleeps in steps, sampling the counter after each one.
	waitUntil := func(end time.Time, stage string) error {
		for now := clock.Now(); now.Before(end); now = clock.Now() {
			report(stage, end.Sub(now))
			if err := clock.Sleep(ctx, min(cfg.Step, end.Sub(now))); err != nil {
				return err
			}
			sample()
		}
		return nil
	}

	if err := waitUntil(series[0].t.Add(cfg.Settle), "settling"); err != nil {
		return p, err
	}
	first := series[len(series)-1]
	if err := waitUntil(first.t.Add(cfg.Run), "measuring"); err != nil {
		return p, err
	}
	last := series[len(series)-1]
	p.Requests = last.n - first.n
	p.Seconds = last.t.Sub(first.t).Seconds()
	if p.Seconds > 0 {
		p.ReqPerSec = float64(p.Requests) / p.Seconds
	}
	if p.Requests > 0 && last.busy > first.busy {
		p.MsPerRequest = float64(last.busy-first.busy) / float64(time.Millisecond) / float64(p.Requests)
	}
	if cfg.API == nil {
		p.Note = "EcoBPF is not configured, so there are no joules."
		return p, nil
	}

	// Keep this variant active until EcoBPF has an interval that ends after the run,
	// so the window's last interval holds this variant's work only.
	interval := time.Second
	var newest time.Time
	for {
		h, err := cfg.API.Health(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return p, ctx.Err()
			}
			p.Note = "EcoBPF not running: " + err.Error()
			return p, nil
		}
		if h.IntervalMS > 0 {
			interval = time.Duration(h.IntervalMS) * time.Millisecond
		}
		if h.LastInterval != nil && !h.LastInterval.Before(last.t) {
			newest = *h.LastInterval
			break
		}
		if clock.Now().Sub(last.t) > 3*interval+2*time.Second {
			if h.LastInterval == nil {
				p.Note = "EcoBPF has not published an interval yet."
				return p, nil
			}
			newest = *h.LastInterval
			p.Note = "EcoBPF published no interval after the run; the window may miss its end."
			break
		}
		report("waiting for EcoBPF", 0)
		if err := clock.Sleep(ctx, cfg.Step); err != nil {
			return p, err
		}
		sample()
	}

	resp, err := cfg.API.Functions(ctx, api.Query{Window: newest.Sub(first.t), PID: cfg.PID, N: allFunctions})
	if err != nil {
		if ctx.Err() != nil {
			return p, ctx.Err()
		}
		p.Note = "EcoBPF not running: " + err.Error()
		return p, nil
	}
	p.HaveEnergy = true
	p.Window = resp.Window
	for _, f := range resp.Functions {
		if p.Variant.Owns(f.Function) && f.PID == cfg.PID {
			p.EnergyJ += f.TotalJ
		}
	}
	p.WindowRequests = countAt(series, resp.Window.To) - countAt(series, resp.Window.From)
	switch {
	case resp.Window.Intervals == 0:
		p.addNote("EcoBPF's window holds no intervals.")
	case resp.Window.ShownJ == 0 && p.EnergyJ == 0:
		p.addNote(fmt.Sprintf("EcoBPF saw nothing of On Campus (pid %d) during the run.", cfg.PID))
	case p.WindowRequests <= 0:
		p.addNote("No requests inside EcoBPF's window.")
	default:
		p.unseen = resp.Window.Margin(0, chance.Basis{})
		p.perRequest()
		if p.JPerRequest == 0 { // an agent from before the sample count
			p.addNote(fmt.Sprintf("No sample hit %s, and this EcoBPF is too old to say how much that can hide.", p.Variant.Short()))
		}
	}
	return p, nil
}

// perRequest divides the joules by the requests.
func (p *Phase) perRequest() {
	p.AtMost = p.EnergyJ == 0
	if p.AtMost {
		p.JPerRequest = p.unseen / p.WindowRequests
	} else {
		p.JPerRequest = p.EnergyJ / p.WindowRequests
	}
}

// together adds up the runs of one variant. If one of them has no joules, the sum has none.
func together(runs []Phase) Phase {
	sum := Phase{Variant: runs[0].Variant, HaveEnergy: true, Runs: runs}
	complete, busy := true, 0.0
	for _, r := range runs {
		sum.Requests += r.Requests
		sum.Seconds += r.Seconds
		busy += r.MsPerRequest * float64(r.Requests)
		sum.HaveEnergy = sum.HaveEnergy && r.HaveEnergy
		sum.EnergyJ += r.EnergyJ
		sum.WindowRequests += r.WindowRequests
		sum.unseen = max(sum.unseen, r.unseen)
		complete = complete && r.JPerRequest > 0
		if !strings.Contains(sum.Note, r.Note) {
			sum.addNote(r.Note)
		}
	}
	if sum.Seconds > 0 {
		sum.ReqPerSec = float64(sum.Requests) / sum.Seconds
	}
	if sum.Requests > 0 {
		sum.MsPerRequest = busy / float64(sum.Requests)
	}
	if complete {
		sum.perRequest()
	}
	return sum
}

func (p *Phase) addNote(n string) {
	if p.Note != "" {
		p.Note += " "
	}
	p.Note += n
}

// clearly is how many times more a variant has to use than one that was never seen can have
// used. The limit of that one is about two samples, so this makes six against none for the same
// number of requests. Between two equals, chance does that in one of 30 races.
const clearly = 3

func pickWinner(res *Result) {
	for _, p := range res.Phases {
		if p.JPerRequest <= 0 {
			res.Note = strings.TrimSpace("No winner: there are no joules for " + p.Variant.Label + ". " + p.Note)
			return
		}
	}
	a, b := res.Phases[0], res.Phases[1]
	win, lose := a, b
	if b.JPerRequest < a.JPerRequest {
		win, lose = b, a
	}
	if lose.AtMost || win.AtMost && lose.JPerRequest < clearly*win.JPerRequest {
		res.Note = "No winner: too few samples hit these versions. More requests per second show the difference."
		return
	}
	if !apart(win.Runs, lose.Runs) {
		res.Note = "No winner: the runs of the two versions overlap, so the difference can be chance."
		return
	}
	res.Winner = win.Variant.Label
	res.Saving = 100 * (1 - win.JPerRequest/lose.JPerRequest)
}

// apart says that each of the low runs needed less than every one of the high ones. A run
// without a sample of its variant can have used less than its JPerRequest, but not more.
func apart(low, high []Phase) bool {
	for _, l := range low {
		for _, h := range high {
			if h.AtMost || l.JPerRequest >= h.JPerRequest {
				return false
			}
		}
	}
	return true
}
