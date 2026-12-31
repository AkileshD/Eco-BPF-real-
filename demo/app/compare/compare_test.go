package compare

import (
	"cmp"
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
)

type fn func()

//go:noinline
func slow() {}

//go:noinline
func fast() {}

//go:noinline
func other() {}

//go:noinline
func fastHelper() {} // fast's goroutine helper

const pid = 4242

const perSample = 0.5 // joules that one sample of the fake agent stands for

// world is a fake On Campus + EcoBPF: a clock that jumps instead of sleeping, an app
// that serves reqPerSec[variant] requests a second, and an agent that publishes one
// interval per whole second with joulesPerReq[variant] joules per request on the
// active variant's function (for "fast", half of it on its goroutine helper), plus
// shared handler energy and a closure row inside the variant's own stack (already
// in its total), which must not count. The app spends msPerReq[variant] ms per
// request in the variant.
type world struct {
	now          time.Time
	slot         *variant.Slot[fn]
	reqPerSec    map[string]float64
	joulesPerReq map[string]float64
	msPerReq     map[string]float64
	requests     float64
	busy         time.Duration
	perSecond    map[int64]map[string]float64 // interval end (unix s) → function → joules
	unseen       bool                         // the agent sees nothing of On Campus
	old          bool                         // the agent doesn't tell the number of samples
	warmer       float64                      // how much more each request needs with every second, 0.001 = 0.1%
	healthErr    error
	funcsErr     error
	asked        int           // how often the agent was asked for functions
	failAt       int           // the agent does not answer that question, counted from 1
	lag          time.Duration // the agent publishes an interval this long after it ends
	statuses     []Status
}

func newWorld() *world {
	slot := variant.NewSlot("demo", "Demo", "demo",
		variant.Variant[fn]{Name: "slow", Label: "Slow", Kind: variant.KindBaseline, Fn: slow},
		variant.Variant[fn]{Name: "fast", Label: "Fast", Kind: variant.KindEfficient, Fn: fast, Helpers: []any{fastHelper}},
		variant.Variant[fn]{Name: "other", Label: "Other", Kind: variant.KindRedundant, Fn: other})
	return &world{
		now:          time.Unix(1_000_000, 0),
		slot:         slot,
		reqPerSec:    map[string]float64{"slow": 40, "fast": 160, "other": 10},
		joulesPerReq: map[string]float64{"slow": 0.02, "fast": 0.004, "other": 0.5},
		msPerReq:     map[string]float64{"slow": 12, "fast": 3, "other": 1},
		perSecond:    map[int64]map[string]float64{},
		lag:          300 * time.Millisecond,
	}
}

func (w *world) Now() time.Time { return w.now }

// Sleep advances time in 10 ms ticks, serving requests and booking their energy to
// the second they happen in.
func (w *world) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	const tick = 25 * time.Millisecond // whole requests per tick at 40 and 160 req/s
	for left := d; left > 0; left -= tick {
		step := min(tick, left)
		active := w.slot.Active()
		n := w.reqPerSec[active.Name] * step.Seconds()
		w.requests += n
		sec := w.now.Add(step).Add(-time.Nanosecond).Unix() + 1 // the interval this tick ends in
		if w.perSecond[sec] == nil {
			w.perSecond[sec] = map[string]float64{}
		}
		j := n * w.joulesPerReq[active.Name] * (1 + w.warmer*w.now.Sub(time.Unix(1_000_000, 0)).Seconds())
		if len(active.Helpers) > 0 {
			w.perSecond[sec][active.Helpers[0]] += j / 2
			j /= 2
		}
		w.perSecond[sec][active.Func] += j
		w.perSecond[sec][active.Func+".func1"] += j / 3 // a sort closure: inside the total already
		w.busy += time.Duration(n * float64(w.msPerReq[active.Name]*float64(time.Millisecond)))
		w.perSecond[sec]["main.handler"] += n * 0.1 // shared work, never counted
		w.now = w.now.Add(step)
	}
	return nil
}

func (w *world) count() uint64 { return uint64(w.requests) }

func (w *world) busyTime() time.Duration { return w.busy }

// newest is the end of the newest published interval.
func (w *world) newest() time.Time { return w.now.Add(-w.lag).Truncate(time.Second) }

func (w *world) Health(ctx context.Context) (api.HealthResponse, error) {
	if w.healthErr != nil {
		return api.HealthResponse{}, w.healthErr
	}
	t := w.newest()
	return api.HealthResponse{Status: "ok", IntervalMS: 1000, LastInterval: &t}, nil
}

// Functions applies the agent's midpoint window rule to whole-second intervals.
func (w *world) Functions(ctx context.Context, q api.Query) (api.FunctionsResponse, error) {
	if w.asked++; w.funcsErr != nil || w.asked == w.failAt {
		return api.FunctionsResponse{}, cmp.Or(w.funcsErr, errors.New("timeout"))
	}
	if q.PID != pid || q.N < 100000 {
		return api.FunctionsResponse{}, errors.New("wrong query")
	}
	end := w.newest()
	var r api.FunctionsResponse
	totals := map[string]float64{}
	for sec := end.Unix(); ; sec-- {
		mid := time.Unix(sec, 0).Add(-500 * time.Millisecond)
		if end.Sub(mid) > q.Window {
			break
		}
		for f, j := range w.perSecond[sec] {
			totals[f] += j
		}
		r.Window.Intervals++
		r.Window.From = time.Unix(sec-1, 0)
	}
	r.Window.To = end
	if w.unseen {
		return r, nil
	}
	r.Window.ShownJ = totals["main.handler"]
	if !w.old {
		r.Window.Basis = chance.Basis{Samples: 100, Variance: 100 * perSample * perSample}
		r.Window.ActiveJ = 100 * perSample
	}
	for f, j := range totals {
		r.Functions = append(r.Functions, api.Function{Function: f, PID: pid, TotalJ: j})
	}
	r.Functions = append(r.Functions, api.Function{Function: w.slot.Variants()[0].Func, PID: pid + 1, TotalJ: 99}) // another process
	return r, nil
}

func (w *world) config(a, b string) Config {
	return Config{Switch: w.slot, A: a, B: b, Count: w.count, Busy: w.busyTime, API: w, PID: pid, Clock: w,
		Progress: func(s Status) { w.statuses = append(w.statuses, s) }}
}

func near(a, b float64) bool { return math.Abs(a-b) <= 1e-6*math.Max(1, math.Abs(b)) }

// The headline: J/request comes out as the true per-request energy of each variant's
// function, the cheaper one wins, and the slot goes back to what it was.
func TestCompareMath(t *testing.T) {
	w := newWorld()
	w.slot.Set("other")
	res, err := Run(context.Background(), w.config("slow", "fast"))
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"slow", "fast"} {
		p := res.Phases[i]
		if p.Variant.Name != name || !p.HaveEnergy || p.Note != "" {
			t.Fatalf("phase %d: %+v", i+1, p)
		}
		if !near(p.JPerRequest, w.joulesPerReq[name]) {
			t.Errorf("%s: %.6f J/request, want %.6f", name, p.JPerRequest, w.joulesPerReq[name])
		}
		if math.Abs(p.MsPerRequest-w.msPerReq[name]) > 0.05 {
			t.Errorf("%s: %.3f ms/request, want %.0f", name, p.MsPerRequest, w.msPerReq[name])
		}
		if p.Seconds != DefaultRun.Seconds() || math.Abs(p.ReqPerSec-w.reqPerSec[name]) > 0.1 {
			t.Errorf("%s: %v s, %.2f req/s", name, p.Seconds, p.ReqPerSec)
		}
		// The window covers the measured run (rounded out to whole intervals).
		if len(p.Runs) != 1 || p.Runs[0].Window.Intervals < 20 || p.Runs[0].Window.Intervals > 22 || !near(p.EnergyJ, p.WindowRequests*w.joulesPerReq[name]) {
			t.Errorf("%s: runs %+v, %.3f J for %.1f requests", name, p.Runs, p.EnergyJ, p.WindowRequests)
		}
	}
	if res.Winner != "Fast" || !near(res.Saving, 80) || res.Note != "" {
		t.Errorf("winner %q saving %.2f%% note %q", res.Winner, res.Saving, res.Note)
	}
	if w.slot.Active().Name != "other" {
		t.Errorf("slot left on %s", w.slot.Active().Name)
	}
	if res.Slot != "demo" || res.SlotLabel != "Demo" || !res.Finished.After(res.Started) {
		t.Errorf("result header %+v", res)
	}
	stages := map[string]bool{}
	for _, s := range w.statuses {
		stages[s.Stage] = true
	}
	if !stages["settling"] || !stages["measuring"] || !stages["waiting for EcoBPF"] {
		t.Errorf("stages seen: %v", stages)
	}

	// The order does not matter: B first gives the same answer.
	w2 := newWorld()
	res2, _ := Run(context.Background(), w2.config("fast", "slow"))
	if res2.Winner != "Fast" || !near(res2.Saving, 80) {
		t.Errorf("reversed: %q %.2f", res2.Winner, res2.Saving)
	}
}

func TestCompareWithoutEcoBPF(t *testing.T) {
	w := newWorld()
	cfg := w.config("slow", "fast")
	cfg.API = nil
	res, err := Run(context.Background(), cfg)
	if err != nil || res.Phases[0].Requests == 0 || res.Phases[0].HaveEnergy || !strings.Contains(res.Phases[0].Note, "not configured") || res.Winner != "" {
		t.Errorf("no API: %v %+v", err, res)
	}

	w = newWorld()
	w.healthErr = errors.New("connection refused")
	res, err = Run(context.Background(), w.config("slow", "fast"))
	if err != nil || !strings.Contains(res.Phases[1].Note, "EcoBPF not running: connection refused") || !strings.Contains(res.Note, "No winner") {
		t.Errorf("agent down: %v %+v", err, res)
	}

	w = newWorld()
	w.funcsErr = errors.New("500")
	res, _ = Run(context.Background(), w.config("slow", "fast"))
	if !strings.Contains(res.Phases[0].Note, "EcoBPF not running: 500") {
		t.Errorf("functions error: %+v", res.Phases[0])
	}
}

// The Mac case: the agent answers, but has no samples from On Campus.
func TestCompareNoSamples(t *testing.T) {
	w := newWorld()
	w.unseen = true
	res, err := Run(context.Background(), w.config("slow", "fast"))
	if err != nil {
		t.Fatal(err)
	}
	if p := res.Phases[1]; !p.HaveEnergy || p.JPerRequest != 0 || p.AtMost || !strings.Contains(p.Note, "saw nothing of On Campus (pid 4242)") {
		t.Errorf("phase 2: %+v", p)
	}
	if want := "No winner: there are no joules for " + res.Phases[0].Variant.Label + ". EcoBPF saw nothing of On Campus (pid 4242) during the run."; res.Winner != "" || res.Note != want {
		t.Errorf("without joules: winner %q, note %q, want none and %q", res.Winner, res.Note, want)
	}
}

// A variant that is so cheap that no sample hits it: it wins with the most that it can have
// used, unless the other one was hardly seen either.
func TestCompareTooCheapToSee(t *testing.T) {
	w := newWorld()
	w.joulesPerReq["fast"] = 0
	for _, order := range [][2]string{{"slow", "fast"}, {"fast", "slow"}} {
		res, err := Run(context.Background(), w.config(order[0], order[1]))
		if err != nil {
			t.Fatal(err)
		}
		fast, slow := res.Phases[0], res.Phases[1]
		if order[0] == "slow" {
			fast, slow = slow, fast
		}
		most := 1.96 * perSample / fast.WindowRequests
		if !fast.AtMost || slow.AtMost || !near(fast.JPerRequest, most) || fast.EnergyJ != 0 || fast.Note != "" {
			t.Errorf("%v: fast %+v, want at most %g J per request", order, fast, most)
		}
		if res.Winner != "Fast" || !near(res.Saving, 100*(1-most/slow.JPerRequest)) || res.Note != "" {
			t.Errorf("%v: winner %q, saving %.2f%%, note %q", order, res.Winner, res.Saving, res.Note)
		}
	}

	for name, joules := range map[string]float64{"about one sample of slow": 0.0005, "none of slow": 0} {
		w.joulesPerReq["slow"] = joules
		res, err := Run(context.Background(), w.config("slow", "fast"))
		if err != nil {
			t.Fatal(err)
		}
		if res.Winner != "" || !strings.Contains(res.Note, "too few samples") {
			t.Errorf("%s: winner %q, note %q", name, res.Winner, res.Note)
		}
	}

	w.old, w.joulesPerReq["slow"] = true, 0.02
	res, err := Run(context.Background(), w.config("slow", "fast"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Winner != "" || res.Phases[0].Note != "" || !strings.Contains(res.Phases[1].Note, "No sample hit compare.fast, and this EcoBPF is too old") {
		t.Errorf("an old agent: winner %q, notes %q and %q", res.Winner, res.Phases[0].Note, res.Phases[1].Note)
	}
}

// Two versions take turns, A B B A. A processor that gets warmer then costs both the same, and
// the race has a winner only if each run of one needed less than every run of the other.
func TestCompareTurns(t *testing.T) {
	w := newWorld()
	cfg := w.config("slow", "fast")
	cfg.Rounds = 4
	res, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for i, s := range w.statuses {
		if i == 0 || s.Phase != w.statuses[i-1].Phase {
			order = append(order, s.Variant)
		} else if s.Done < w.statuses[i-1].Done {
			t.Errorf("run %d went back from %.2f to %.2f", s.Phase, w.statuses[i-1].Done, s.Done)
		}
		if s.Phase != len(order) || s.Phases != 8 || s.Done < 0 || s.Done > 1 || s.Stage == "waiting for EcoBPF" && s.Done != 1 {
			t.Errorf("status %+v in run %d of 8", s, len(order))
		}
	}
	if got := strings.Join(order, " "); got != "Slow Fast Fast Slow Slow Fast Fast Slow" {
		t.Errorf("order: %s", got)
	}
	for i, name := range []string{"slow", "fast"} {
		p := res.Phases[i]
		var requests uint64
		for _, r := range p.Runs {
			requests += r.Requests
			if r.Variant.Name != name || !near(r.JPerRequest, w.joulesPerReq[name]) {
				t.Errorf("%s: run %+v", name, r)
			}
		}
		if len(p.Runs) != 4 || p.Requests != requests || p.Seconds != 4*DefaultRun.Seconds() || math.Abs(p.ReqPerSec-w.reqPerSec[name]) > 0.1 ||
			!near(p.JPerRequest, w.joulesPerReq[name]) || math.Abs(p.MsPerRequest-w.msPerReq[name]) > 0.05 {
			t.Errorf("%s together: %+v", name, p)
		}
	}
	if res.Winner != "Fast" || !near(res.Saving, 80) || res.Note != "" {
		t.Errorf("winner %q, saving %.2f%%, note %q", res.Winner, res.Saving, res.Note)
	}

	// Two versions that need the same, on a processor that gets warmer: whoever runs second loses
	// a race of one round. If they take turns, both need the same, and nobody wins.
	for rounds, most := range map[int]float64{1: 3, 2: 0.2, 4: 0.2} {
		w := newWorld()
		w.warmer = 0.001
		w.reqPerSec["fast"], w.joulesPerReq["fast"] = w.reqPerSec["slow"], w.joulesPerReq["slow"]
		cfg := w.config("slow", "fast")
		cfg.Rounds = rounds
		res, err := Run(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		off := 100 * math.Abs(res.Phases[1].JPerRequest/res.Phases[0].JPerRequest-1)
		if off > most || rounds > 1 && (res.Winner != "" || !strings.Contains(res.Note, "overlap")) || rounds == 1 && (off < 2 || res.Winner != "Slow") {
			t.Errorf("%d rounds: %.2f%% apart, winner %q, note %q", rounds, off, res.Winner, res.Note)
		}
	}

	// EcoBPF does not answer for one run: the other runs alone would not be the same work.
	w = newWorld()
	w.failAt = 3
	cfg = w.config("slow", "fast")
	cfg.Rounds = 2
	res, err = Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if fast := res.Phases[1]; fast.HaveEnergy || fast.JPerRequest != 0 || fast.Note != "EcoBPF not running: timeout" || res.Phases[0].JPerRequest == 0 || res.Winner != "" {
		t.Errorf("one run without an answer: %+v, winner %q", fast, res.Winner)
	}
}

// Of a cheap version, some runs have a sample and some have none.
func TestApart(t *testing.T) {
	run := func(j float64, atMost bool) Phase { return Phase{JPerRequest: j, AtMost: atMost} }
	seen := []Phase{run(3, false), run(4, false)}
	for name, c := range map[string]struct {
		low, high []Phase
		want      bool
	}{
		"below all":          {[]Phase{run(1, false), run(2, false)}, seen, true},
		"one is not":         {[]Phase{run(1, false), run(3, false)}, seen, false},
		"unseen, but below":  {[]Phase{run(1, false), run(2, true)}, seen, true},
		"unseen, may be not": {[]Phase{run(1, false), run(3.5, true)}, seen, false},
		"the other unseen":   {[]Phase{run(1, false)}, []Phase{run(3, false), run(4, true)}, false},
	} {
		if got := apart(c.low, c.high); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// An agent that stops publishing: Compare gives up waiting and says so.
func TestCompareStaleAgent(t *testing.T) {
	w := newWorld()
	w.lag = time.Hour
	res, err := Run(context.Background(), w.config("slow", "fast"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Phases[0].Note, "no interval after the run") {
		t.Errorf("stale agent: %+v", res.Phases[0])
	}
}

func TestCompareBadConfig(t *testing.T) {
	w := newWorld()
	for name, cfg := range map[string]Config{
		"same":    w.config("slow", "slow"),
		"unknown": w.config("slow", "nope"),
		"no slot": {A: "a", B: "b", Count: w.count},
	} {
		if _, err := Run(context.Background(), cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w.slot.Set("other")
	if _, err := Run(ctx, w.config("slow", "fast")); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	if w.slot.Active().Name != "other" {
		t.Error("cancelled run left the slot switched")
	}
}

func TestCountAt(t *testing.T) {
	t0 := time.Unix(100, 0)
	s := []point{{t: t0, n: 10}, {t: t0.Add(time.Second), n: 20}, {t: t0.Add(time.Second), n: 20}, {t: t0.Add(3 * time.Second), n: 40}}
	for _, c := range []struct {
		at   time.Duration
		want float64
	}{{-time.Second, 10}, {0, 10}, {500 * time.Millisecond, 15}, {time.Second, 20}, {2 * time.Second, 30}, {9 * time.Second, 40}} {
		if got := countAt(s, t0.Add(c.at)); got != c.want {
			t.Errorf("countAt(+%v) = %v, want %v", c.at, got, c.want)
		}
	}
	if countAt(nil, t0) != 0 {
		t.Error("empty series")
	}
	if got := countAt([]point{{t: t0, n: 1}, {t: t0, n: 5}}, t0.Add(time.Nanosecond)); got != 5 {
		t.Errorf("zero-length span: %v", got)
	}
}

func TestRealClock(t *testing.T) {
	c := realClock{}
	start := c.Now()
	if err := c.Sleep(context.Background(), 5*time.Millisecond); err != nil || c.Now().Sub(start) < 5*time.Millisecond {
		t.Error("sleep")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Sleep(ctx, time.Hour); err == nil {
		t.Error("cancelled sleep returned nil")
	}
}
