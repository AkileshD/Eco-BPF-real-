package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math"

	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/gohttp"
	"github.com/AkileshD/Eco-BPF-real-/internal/proclog"
	"github.com/AkileshD/Eco-BPF-real-/internal/rapl"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
	"github.com/AkileshD/Eco-BPF-real-/internal/service"
	"github.com/AkileshD/Eco-BPF-real-/internal/top"
)

// pipelineFlags are the flags shared by `energy` and `serve`: the energy source
// (-interval, -max-watts, -mock-watts), the sampler (-freq, -event) and the idle
// baseline (-idle-watts).
type pipelineFlags struct {
	sf        sourceFlags
	freq      int
	event     sampler.Event
	eventName string
	idleWatts float64 // < 0: not given
	calib     string  // calibration file; "" = calibrate.DefaultPath
	workload  string  // fake workload with -mock-watts where eBPF is missing
	requests  bool    // tell the requests of web servers apart; only serve has a flag for it
	xray      bool    // and find out when their answers are out; the same
}

func (p *pipelineFlags) register(fl *flag.FlagSet) {
	p.sf.register(fl)
	fl.IntVar(&p.freq, "freq", sampler.DefaultFreqHz, "samples per second per CPU")
	fl.StringVar(&p.eventName, "event", "auto", "perf event: auto (cycles, fall back to cpu-clock), cycles or cpu-clock")
	fl.Float64Var(&p.idleWatts, "idle-watts", -1, "idle power in watts (default: from the calibration file, see ecobpf calibrate)")
	fl.StringVar(&p.workload, "mock-workload", "", "with -mock-watts: a made-up workload instead of this machine's: small, heavy or campus\n(small: the default where there is no eBPF, as on a Mac)\n(heavy: 40 processes, ~1,500 functions, 5,000 stacks, for dashboard stress tests)\n(campus: a made-up college server that fills every page of the dashboard; use it with\n-mock-watts 15.6 -idle-watts 3.6, and with -history for a made-up past of two days)")
	fl.StringVar(&p.calib, "calibration", "", "calibration file to read the idle baseline from\n(default $XDG_CONFIG_HOME or ~/.config, then ecobpf/calibration.json)")
}

func (p *pipelineFlags) validate() error {
	if err := p.sf.validate(); err != nil {
		return err
	}
	if p.freq < 1 {
		return errors.New("-freq must be >= 1")
	}
	if math.IsNaN(p.idleWatts) || math.IsInf(p.idleWatts, 0) {
		return errors.New("-idle-watts must be a number of watts")
	}
	switch w := p.workload; {
	case w != "" && w != workloadSmall && w != workloadHeavy && w != workloadCampus:
		return fmt.Errorf("-mock-workload %q: want %s, %s or %s", w, workloadSmall, workloadHeavy, workloadCampus)
	case w != "" && p.sf.mockWatts <= 0:
		return errors.New("-mock-workload needs -mock-watts: made-up work has no real joules")
	}
	var err error
	p.event, err = sampler.ParseEvent(p.eventName)
	return err
}

// pipeline is one running RAPL meter + sampler + symbolizer: the per-interval part of
// `ecobpf energy`, shared with `ecobpf serve` so both compute exactly the same thing.
type pipeline struct {
	m          *rapl.Meter
	s          sampler.Sampler
	sym        energySymbolizer
	who        processes
	source     string  // energy source name
	idleWatts  float64 // idle baseline in use
	idleSource string  // where it came from: -idle-watts, a file path, or none
	requests   bool    // the sampler tells requests apart
	warn       warner
	stderr     io.Writer
}

// processes says who a process is.
type processes struct {
	comm     top.CommFunc
	file     func(pid uint32) string // the file it runs
	services service.Namer           // of its cgroup
	log      *proclog.Log            // knows those that have ended, too
	cgroups  *service.Cgroups        // nil for a made-up workload
}

// openPipeline opens the sampler and the meter, and drains what the sampler collected
// before the meter's first reading, so the first interval's samples and energy cover
// the same window. Close it when done.
func openPipeline(f pipelineFlags, stderr io.Writer) (*pipeline, error) {
	p := &pipeline{warn: newWarner(stderr), stderr: stderr, requests: f.requests}
	var err error
	p.s, p.sym, p.who, err = openEnergySampler(f, stderr)
	if err != nil {
		return nil, err
	}
	if d, ok := p.s.(*campusDay); ok { // its power follows its load
		p.source = d.power.Name()
		p.m, err = rapl.NewMeter(d.power, nil, f.sf.maxWatts)
	} else {
		p.m, p.source, err = openEnergyMeter(&f.sf)
	}
	if err == nil {
		_, err = p.s.Read()
	}
	if err != nil {
		p.Close()
		return nil, err
	}
	source := p.source
	if f.sf.mockWatts > 0 {
		source = ""
	}
	p.idleWatts, p.idleSource = idleWatts(f.idleWatts, f.calib, source, p.warn)
	return p, nil
}

// Close stops the sampler.
func (p *pipeline) Close() error {
	p.who.log.Close()
	return p.s.Close()
}

// errSkipped means that one interval has no result, because its energy or its samples are not
// right. The next one can be fine.
var errSkipped = errors.New("interval skipped")

func (p *pipeline) skip(why error) (energyInterval, error) {
	err := fmt.Errorf("%w: %w", errSkipped, why)
	fmt.Fprintf(p.stderr, "warn: %v\n", err)
	return energyInterval{}, err
}

// next reads one interval (meter and sampler back to back, so both cover almost the
// same window) and attributes it with energy.Compute. An error that wraps errSkipped
// means the interval was skipped (the energy counter was reset, or the computer slept): the
// meter moved its baseline on, the interval's samples are dropped too, and a warning
// was printed; the caller goes on. Any other error is fatal. Warnings about sampler
// health, the invariant and the idle baseline are printed once each.
func (p *pipeline) next(opt energy.Options) (energyInterval, error) {
	r, merr := p.m.Next()
	b, err := p.s.Read()
	if err != nil {
		return energyInterval{}, err
	}
	if b.Gap != "" {
		startPrograms(p.who.log, p.s, p.warn)
		return p.skip(errors.New(b.Gap))
	}
	readPrograms(p.who.log, p.warn)
	if errors.Is(merr, rapl.ErrImplausible) {
		return p.skip(merr)
	}
	if merr != nil {
		return energyInterval{}, merr
	}
	p.sym.Refresh()
	samples := b.Samples()
	if p.who.cgroups != nil {
		p.who.cgroups.Fill(samples)
	}
	res := energy.Compute(energy.Input{
		Start: r.At.Add(-r.Dt), End: r.At, PackageUJ: r.DeltaUJ,
		IdleWatts: p.idleWatts, Samples: samples,
	}, p.sym, p.who.comm, opt)

	h := healthOf(b)
	p.warn.warnHealth(h)
	if !res.InvariantOK {
		p.warn.warnOnce("invariant", fmt.Sprintf("invariant violated: Σ self + unattributed differs from active (%.6f J) by %.3g µJ (shown once)", res.ActiveJ, res.InvariantErrUJ))
	}
	if res.IdleExceedsPackage {
		p.warn.warnOnce("idle-exceeds", fmt.Sprintf("idle baseline (%.2f W) is above package power; active energy clamped to 0. Re-run ecobpf calibrate (shown once)", p.idleWatts))
	}
	if p.requests && b.Requests == nil { // a made-up workload without any
		b.Requests = []gohttp.Request{}
	}
	return energyInterval{
		Time: r.At, IntervalMS: r.Dt.Milliseconds(), Event: p.s.Event().String(), CPUs: len(p.s.CPUs()),
		Source: p.source, IdleWatts: p.idleWatts, health: h, Result: res, requests: b.Requests, clockSet: r.ClockSet,
	}, nil
}
