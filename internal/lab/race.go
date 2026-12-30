package lab

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/loadgen/load"
	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

// Race is how both copies are loaded: the same requests in the same order, at the same rate.
type Race struct {
	Agent    *api.Client
	Load     load.Config   // without its BaseURL
	Versions string        // of the hot functions, for both copies, such as "search=cached"
	Settle   time.Duration // before counting starts
	Run      time.Duration
	Runs     int  // of each copy, at least 1
	Strict   bool // a page that differs from the start is an error of the patch, not a warning in the result
	Progress func(string)
}

// PatchError says that the patched copy does not work. Any other error is not the patch's fault.
type PatchError struct{ Err error }

func (e *PatchError) Error() string { return "the patched copy: " + e.Err.Error() }
func (e *PatchError) Unwrap() error { return e.Err }

// errAgent marks an error of the agent, which no copy can help.
var errAgent = errors.New("lab mode reads the joules from a running agent (ecobpf serve)")

// of says which copy an error is about.
func of(name string, err error) error {
	switch {
	case errors.Is(err, errAgent), errors.Is(err, context.Canceled):
		return err
	case name == patchedCopy:
		return &PatchError{err}
	}
	return fmt.Errorf("the %s copy: %w", name, err)
}

const patchedCopy = "patched"

// Lap is what one copy did. Joules are estimates.
type Lap struct {
	Requests    float64 `json:"requests"` // in the window that the joules are for
	Errors      uint64  `json:"errors"`
	Seconds     float64 `json:"seconds"`
	EnergyJ     float64 `json:"energy_j"` // of the whole program, not of one function
	JPerRequest float64 `json:"j_per_request"`
	MsMean      float64 `json:"ms_mean"` // time per request, seen by the load
}

// Result compares the two copies.
type Result struct {
	Changed  []string `json:"changed"`
	Same     bool     `json:"same_answers"`
	Differs  string   `json:"differs"`  // the first page that does not match
	Original Lap      `json:"original"` // its middle run, by joules per request
	Patched  Lap      `json:"patched"`
	Runs     Runs     `json:"runs"`
	Source   string   `json:"source"` // of the watts; "mock" means that they are made up
}

// Runs are all runs of both copies, in the order they happened.
type Runs struct {
	Original []Lap `json:"original"`
	Patched  []Lap `json:"patched"`
}

// enough is how many runs of each copy can show that a difference is no accident. With 4,
// all runs of one copy are above all of the other by chance once in 35 times, with 5 once
// in 126.
const enough = 4

// Clear reports whether the difference is more than chance: every run of one copy needed
// more joules per request than any run of the other. known is false after too few runs.
func (r Runs) Clear() (clear, known bool) {
	if len(r.Original) < enough || len(r.Patched) < enough {
		return false, false
	}
	lowO, highO := Spread(r.Original)
	lowP, highP := Spread(r.Patched)
	return highP < lowO || highO < lowP, true
}

// Spread is the lowest and the highest joules per request.
func Spread(laps []Lap) (low, high float64) {
	low, high = laps[0].JPerRequest, laps[0].JPerRequest
	for _, l := range laps[1:] {
		low, high = min(low, l.JPerRequest), max(high, l.JPerRequest)
	}
	return low, high
}

// middle is the run with the median joules per request.
func middle(laps []Lap) Lap {
	sorted := slices.SortedFunc(slices.Values(laps), func(a, b Lap) int { return cmp.Compare(a.JPerRequest, b.JPerRequest) })
	return sorted[len(sorted)/2]
}

// Saving is how many percent fewer joules a request needs with the patch.
func (r Result) Saving() float64 {
	if r.Original.JPerRequest == 0 {
		return 0
	}
	return 100 * (1 - r.Patched.JPerRequest/r.Original.JPerRequest)
}

// Compare runs both built copies, one after the other: first to look at their answers,
// which already stops most bad patches, then under load, Runs times. A patch that shows old
// data is always an error.
func (r Race) Compare(ctx context.Context, original, patched string) (Result, error) {
	var res Result
	h, err := r.Agent.Health(ctx)
	if err != nil {
		return res, fmt.Errorf("%w: %v", errAgent, err)
	}
	res.Source = h.Source
	copies := []struct {
		name, program string
		laps          *[]Lap
	}{{"original", original, &res.Runs.Original}, {patchedCopy, patched, &res.Runs.Patched}}
	var looks [2]Looks
	for i, c := range copies {
		r.Progress("looking at the answers of the " + c.name + " copy")
		if looks[i], err = r.answers(ctx, c.program); err != nil {
			return res, of(c.name, err)
		}
	}
	res.Differs, err = looks[0].against(looks[1])
	res.Same = res.Differs == ""
	if err == nil && r.Strict && !res.Same {
		err = fmt.Errorf("it answers %s differently from the original", res.Differs)
	}
	if err != nil {
		return res, &PatchError{err}
	}
	for n := range r.Runs {
		for _, c := range copies {
			r.Progress(fmt.Sprintf("run %d of %d: loading the %s copy for %v", n+1, r.Runs, c.name, r.Settle+r.Run))
			lap, _, err := r.lap(ctx, c.program, 1)
			if err != nil {
				return res, of(c.name, err)
			}
			*c.laps = append(*c.laps, lap)
		}
		// Original, patched, patched, original: a computer that gets warmer is hard on both.
		slices.Reverse(copies)
	}
	res.Original, res.Patched = middle(res.Runs.Original), middle(res.Runs.Patched)
	return res, nil
}

func (r Race) answers(ctx context.Context, program string) (Looks, error) {
	p, err := Start(ctx, program, r.Load.Students, r.Versions)
	if err != nil {
		return nil, err
	}
	defer p.Stop()
	return p.Answers(ctx)
}

// Profile loads the original alone. It returns what a request needs, and the n functions that
// use the most.
func (r Race) Profile(ctx context.Context, original string, n int) (Lap, []api.Function, error) {
	r.Progress(fmt.Sprintf("loading the original copy for %v, to see where its energy goes", r.Settle+r.Run))
	lap, functions, err := r.lap(ctx, original, n)
	if err != nil {
		err = of("original", err)
	}
	return lap, functions, err
}

func (r Race) lap(ctx context.Context, program string, n int) (lap Lap, _ []api.Function, err error) {
	p, err := Start(ctx, program, r.Load.Students, r.Versions)
	if err != nil {
		return lap, nil, err
	}
	defer p.Stop()
	cfg := r.Load
	cfg.BaseURL = p.URL
	runner, err := load.Start(ctx, cfg)
	if err != nil {
		return lap, nil, err
	}
	defer runner.Stop()
	var counts []count
	look := func(until time.Time) error {
		for time.Now().Before(until) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-p.done:
				return p.explain(nil)
			case <-time.After(50 * time.Millisecond):
				counts = append(counts, count{time.Now(), float64(runner.Stats().Requests)})
			}
		}
		return nil
	}
	if err := look(time.Now().Add(r.Settle)); err != nil {
		return lap, nil, err
	}
	from := time.Now()
	before := runner.Stats()
	if err := look(from.Add(r.Run)); err != nil {
		return lap, nil, err
	}
	to := time.Now()
	after := runner.Stats()
	if after.Requests == before.Requests {
		return lap, nil, p.explain(fmt.Errorf("it answered nothing in %v of load", r.Run))
	}
	// The load goes on until the agent has the whole run, so that its last interval is
	// like the others.
	for {
		h, err := r.Agent.Health(ctx)
		if err != nil {
			return lap, nil, fmt.Errorf("%w: %v", errAgent, err)
		}
		if h.LastInterval != nil && !h.LastInterval.Before(to) {
			break
		}
		if time.Since(to) > 15*time.Second {
			return lap, nil, fmt.Errorf("%w: it stopped publishing", errAgent)
		}
		if err := look(time.Now().Add(200 * time.Millisecond)); err != nil {
			return lap, nil, err
		}
	}
	got, err := r.Agent.Functions(ctx, api.Query{From: from, To: to, PID: p.PID, N: n})
	if err != nil {
		return lap, nil, fmt.Errorf("%w: %v", errAgent, err)
	}
	w := got.Window
	lap = Lap{
		Requests: countAt(counts, w.To) - countAt(counts, w.From), Errors: after.Errors - before.Errors,
		Seconds: w.Covered(), EnergyJ: w.ShownJ, MsMean: mean(before, after),
	}
	if whole := w.To.Sub(w.From).Seconds(); whole > lap.Seconds {
		lap.Requests *= lap.Seconds / whole // the agent left something out, and its energy too
	}
	if lap.Requests <= 0 || lap.EnergyJ <= 0 {
		return lap, nil, fmt.Errorf("the agent saw %.2f J of it in %.0f requests, too little to compare", lap.EnergyJ, lap.Requests)
	}
	lap.JPerRequest = lap.EnergyJ / lap.Requests
	return lap, got.Functions, nil
}

// mean is the time per request between two looks at the load, in milliseconds.
func mean(before, after load.Stats) float64 {
	total := func(s load.Stats) (ms float64) {
		for _, a := range s.Actions {
			ms += float64(a.Requests) * float64(a.Mean) / float64(time.Millisecond)
		}
		return ms
	}
	return (total(after) - total(before)) / float64(after.Requests-before.Requests)
}

// count is how many requests were done at a time.
type count struct {
	at time.Time
	n  float64
}

// countAt is the count at t, on a straight line between two looks. The agent's window
// starts and ends a little off from ours.
func countAt(counts []count, t time.Time) float64 {
	for i, b := range counts {
		if t.After(b.at) {
			continue
		}
		if i == 0 {
			return b.n
		}
		a := counts[i-1]
		return a.n + (b.n-a.n)*t.Sub(a.at).Seconds()/b.at.Sub(a.at).Seconds()
	}
	if len(counts) == 0 {
		return 0
	}
	return counts[len(counts)-1].n
}
