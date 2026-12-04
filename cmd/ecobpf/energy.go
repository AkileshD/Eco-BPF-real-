package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/calibrate"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/rapl"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
	"github.com/AkileshD/Eco-BPF-real-/internal/top"
)

// energySymbolizer is what `energy` needs from symbol.Resolver (kernel frames are
// collapsed, so it never needs kallsyms).
type energySymbolizer interface {
	symbol.Symbolizer
	Refresh()
}

// Replaced by tests.
var (
	openEnergySymbolizer = func() energySymbolizer { return symbol.NewHost(symbol.Config{}) }
	openEnergyMeter      = func(sf *sourceFlags) (*rapl.Meter, string, error) { return sf.meter() }
	getenv               = os.Getenv
)

// energyOptions are the parsed flags of `ecobpf energy`.
type energyOptions struct {
	sf         sourceFlags
	json       bool
	count      int
	freq       int
	n          int
	pid        uint32
	comm       string
	event      sampler.Event
	idleWatts  float64 // < 0: not given
	idleSource string  // where the idle watts came from, for the header
}

// runEnergy is `ecobpf energy`: every interval it reads RAPL and drains the sampler,
// splits the active energy over the sampled stacks by cycle share and prints the top
// functions in joules. Every per-function number is an estimate.
func runEnergy(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("energy", flag.ContinueOnError)
	var o energyOptions
	o.sf.register(fl) // -interval, -max-watts, -mock-watts
	fl.BoolVar(&o.json, "json", false, "print one JSON object per interval instead of a table")
	fl.IntVar(&o.count, "count", 0, "stop after this many intervals (0 = run until interrupted)")
	fl.IntVar(&o.freq, "freq", sampler.DefaultFreqHz, "samples per second per CPU")
	eventName := fl.String("event", "auto", "perf event: auto (cycles, fall back to cpu-clock), cycles or cpu-clock")
	fl.IntVar(&o.n, "n", 10, "rows to show per interval")
	pid := fl.Int("pid", 0, "only show this process (pid = TGID); 0 = all")
	fl.StringVar(&o.comm, "comm", "", "only show processes with this command name (as in /proc/<pid>/comm)")
	fl.Float64Var(&o.idleWatts, "idle-watts", -1, "idle power in watts (default: from calibration.json, see ecobpf calibrate)")
	if !parseFlags(fl, args, stderr, func() error {
		if err := o.sf.validate(); err != nil {
			return err
		}
		if o.count < 0 {
			return errors.New("-count must be >= 0")
		}
		if o.freq < 1 {
			return errors.New("-freq must be >= 1")
		}
		if o.n < 1 {
			return errors.New("-n must be >= 1")
		}
		if *pid < 0 || *pid > math.MaxUint32 {
			return fmt.Errorf("-pid %d is not a valid pid", *pid)
		}
		o.pid = uint32(*pid)
		var err error
		o.event, err = sampler.ParseEvent(*eventName)
		return err
	}) {
		return 2
	}
	warn := newWarner(stderr)
	o.idleWatts, o.idleSource = idleWatts(o.idleWatts, warn)

	s, sym, comm, err := openEnergySampler(o, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "ecobpf energy: %v\n", err)
		return 1
	}
	defer s.Close()
	m, srcName, err := openEnergyMeter(&o.sf)
	if err != nil {
		fmt.Fprintf(stderr, "ecobpf energy: %v\n", err)
		return 1
	}
	// Drain what the sampler collected before the meter's first reading, so the first
	// interval's samples and energy cover the same window.
	if _, err := s.Read(); err != nil {
		fmt.Fprintf(stderr, "ecobpf energy: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if !o.json {
		fmt.Fprintf(stdout, "# energy source %s, idle %.2f W (%s); event %s @ %d Hz on %d CPUs, interval %v\n",
			srcName, o.idleWatts, o.idleSource, s.Event(), o.freq, len(s.CPUs()), o.sf.interval)
		fmt.Fprintln(stdout, "# per-function joules are estimates (cycle share of active package energy)")
	}
	ev := s.Event().String()
	tick := time.NewTicker(o.sf.interval)
	defer tick.Stop()
	for i := 0; o.count == 0 || i < o.count; i++ {
		select {
		case <-ctx.Done():
			return 0
		case <-tick.C:
		}
		// Meter and sampler back to back, so both cover (almost) the same window.
		r, merr := m.Next()
		b, err := s.Read()
		if err != nil {
			fmt.Fprintf(stderr, "ecobpf energy: %v\n", err)
			return 1
		}
		if errors.Is(merr, rapl.ErrImplausible) {
			// The meter moved its baseline on; this interval's samples are dropped too.
			fmt.Fprintf(stderr, "warn: interval skipped: %v\n", merr)
			continue
		}
		if merr != nil {
			fmt.Fprintf(stderr, "ecobpf energy: %v\n", merr)
			return 1
		}
		sym.Refresh()
		res := energy.Compute(energy.Input{
			Start: r.At.Add(-r.Dt), End: r.At, PackageUJ: r.DeltaUJ,
			IdleWatts: o.idleWatts, Samples: b.Samples(),
		}, sym, comm, energy.Options{PID: o.pid, Comm: o.comm, N: o.n})

		h := healthOf(b)
		warn.warnHealth(h)
		if !res.InvariantOK {
			warn.warnOnce("invariant", fmt.Sprintf("invariant violated: Σ self + unattributed differs from active (%.6f J) by %.3g µJ (shown once)", res.ActiveJ, res.InvariantErrUJ))
		}
		if res.IdleExceedsPackage {
			warn.warnOnce("idle-exceeds", fmt.Sprintf("idle baseline (%.2f W) is above package power; active energy clamped to 0. Re-run ecobpf calibrate (shown once)", o.idleWatts))
		}
		iv := energyInterval{
			Time: r.At, IntervalMS: r.Dt.Milliseconds(), Event: ev, CPUs: len(s.CPUs()),
			Source: srcName, IdleWatts: o.idleWatts, health: h, Result: res,
		}
		if o.json {
			if err := json.NewEncoder(stdout).Encode(iv); err != nil {
				fmt.Fprintf(stderr, "ecobpf energy: %v\n", err)
				return 1
			}
			continue
		}
		printEnergy(stdout, iv, o)
	}
	return 0
}

// energyInterval is the -json output: one attributed interval plus sampler health.
type energyInterval struct {
	Time       time.Time `json:"time"`
	IntervalMS int64     `json:"interval_ms"` // measured length of this interval
	Event      string    `json:"event"`
	CPUs       int       `json:"cpus"`
	Source     string    `json:"source"` // energy source name (e.g. intel-rapl, mock)
	IdleWatts  float64   `json:"idle_watts"`
	health
	energy.Result
}

// idleWatts picks the idle baseline: the -idle-watts flag, else calibration.json,
// else 0 with a warning (then all package energy counts as active).
func idleWatts(flagW float64, warn warner) (float64, string) {
	if flagW >= 0 {
		return flagW, "-idle-watts"
	}
	p, err := calibrate.DefaultPath(getenv)
	if err == nil {
		c, lerr := calibrate.Load(p)
		if lerr == nil {
			return c.Watts, p
		}
		err = lerr
	}
	warn.warnOnce("idle", fmt.Sprintf("no idle baseline (%v); using 0 W, so all package energy counts as active. Run ecobpf calibrate or pass -idle-watts", err))
	return 0, "none"
}

// openEnergySampler opens the eBPF sampler and the host symbolizer. With -mock-watts
// on a system without eBPF (the Mac), it uses a built-in fake workload instead.
func openEnergySampler(o energyOptions, stderr io.Writer) (sampler.Sampler, energySymbolizer, top.CommFunc, error) {
	s, err := openSampler(sampler.Config{
		FreqHz: o.freq,
		Event:  o.event,
		Warn:   func(msg string) { fmt.Fprintf(stderr, "warn: %s\n", msg) },
	})
	if errors.Is(err, sampler.ErrUnsupported) && o.sf.mockWatts > 0 {
		fmt.Fprintln(stderr, "note: no eBPF sampler here; -mock-watts uses a built-in fake workload (made-up stacks)")
		s, sym, comm := mockWorkload()
		return s, sym, comm, nil
	}
	if err != nil {
		return nil, nil, nil, err
	}
	return s, openEnergySymbolizer(), top.ProcComm(procFS), nil
}

// printEnergy writes one interval as a table.
func printEnergy(w io.Writer, iv energyInterval, o energyOptions) {
	var filter []string
	if o.pid != 0 {
		filter = append(filter, fmt.Sprintf("pid %d", o.pid))
	}
	if o.comm != "" {
		filter = append(filter, "comm "+o.comm)
	}
	scope := ""
	if len(filter) > 0 {
		scope = fmt.Sprintf("  %s: %.3f J", strings.Join(filter, ", "), iv.ShownJ)
	}
	fmt.Fprintf(w, "\n%s  package %.3f J  idle %.3f J  active %.3f J  unattributed %.3f J%s  functions %d\n",
		iv.Time.Format("15:04:05.000"), iv.PackageJ, iv.IdleJ, iv.ActiveJ, iv.UnattributedJ, scope, iv.Functions)
	if len(iv.Rows) == 0 {
		fmt.Fprintln(w, "no samples")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "rank\t  self J\t total J\t self%\tfunction\tmodule\tpid/comm")
	for _, r := range iv.Rows {
		mod := r.Module
		if strings.HasPrefix(mod, "/") {
			mod = path.Base(mod)
		}
		if mod == "" {
			mod = "-"
		}
		fmt.Fprintf(tw, "%4d\t%8.4f\t%8.4f\t%5.1f%%\t%s\t%s\t%d/%s\n",
			r.Rank, r.SelfJ, r.TotalJ, r.SelfPct, r.Function, mod, r.PID, r.Comm)
	}
	tw.Flush()
}
