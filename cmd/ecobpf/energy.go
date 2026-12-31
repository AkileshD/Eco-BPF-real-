package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"os/signal"
	"path"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/calibrate"
	"github.com/AkileshD/Eco-BPF-real-/internal/endpoint"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/export"
	"github.com/AkileshD/Eco-BPF-real-/internal/gohttp"
	"github.com/AkileshD/Eco-BPF-real-/internal/proclog"
	"github.com/AkileshD/Eco-BPF-real-/internal/rapl"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
	"github.com/AkileshD/Eco-BPF-real-/internal/service"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// energySymbolizer is what `energy` needs from symbol.Resolver. Only -kernel-detail needs
// the kernel's symbols (kallsyms).
type energySymbolizer interface {
	symbol.Symbolizer
	Refresh()
}

// Replaced by tests.
var (
	openEnergySymbolizer = func(l *proclog.Log) energySymbolizer { return symbol.NewHost(symbol.Config{Past: l.Code}) }
	openEnergyMeter      = func(sf *sourceFlags) (*rapl.Meter, string, error) { return sf.meter() }
	getenv               = os.Getenv
)

// energyOptions are the parsed flags of `ecobpf energy`.
type energyOptions struct {
	pipelineFlags
	json      bool
	count     int
	n         int
	pid       uint32
	comm      string
	sort      string // sortSelf or sortTotal
	by        string // byProcess or byProgram
	endpoints bool
	kernel    bool
}

// runEnergy is `ecobpf energy`: every interval it reads RAPL and drains the sampler,
// splits the active energy over the sampled stacks by cycle share and prints the top
// functions in joules. Every per-function number is an estimate.
func runEnergy(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("energy", flag.ContinueOnError)
	var o energyOptions
	o.pipelineFlags.register(fl) // -interval, -max-watts, -mock-watts, -freq, -event, -idle-watts
	fl.BoolVar(&o.json, "json", false, "print one JSON object per interval instead of a table")
	fl.IntVar(&o.count, "count", 0, "stop after this many intervals (0 = run until interrupted)")
	fl.IntVar(&o.n, "n", 10, "rows to show per interval")
	pid := fl.Int("pid", 0, "only show this process (pid = TGID); 0 = all")
	fl.StringVar(&o.comm, "comm", "", "only show processes with this command name (as in /proc/<pid>/comm)")
	rowVars(fl, &o.sort, &o.by)
	fl.BoolVar(&o.endpoints, "endpoints", false, "instead of functions: the request handlers of Go web servers, gRPC methods and Caddy's modules")
	fl.BoolVar(&o.kernel, "kernel-detail", false, "name the kernel's functions (from /proc/kallsyms) and not only their sum, [kernel]")
	if !parseFlags(fl, args, stderr, func() error {
		if err := checkRows(o.sort, o.by); err != nil {
			return err
		}
		if o.endpoints && (o.sort != sortSelf || o.by != byProcess) {
			return errors.New("-endpoints does not take -sort or -by: a request handler counts with all that it calls, for each process")
		}
		if o.endpoints && o.kernel {
			return errors.New("-endpoints does not take -kernel-detail: it lists no functions")
		}
		if err := o.pipelineFlags.validate(); err != nil {
			return err
		}
		if o.count < 0 {
			return errors.New("-count must be >= 0")
		}
		if o.n < 1 {
			return errors.New("-n must be >= 1")
		}
		if *pid < 0 || *pid > math.MaxUint32 {
			return fmt.Errorf("-pid %d is not a valid pid", *pid)
		}
		o.pid = uint32(*pid)
		return nil
	}) {
		return 2
	}
	p, err := openPipeline(o.pipelineFlags, stderr)
	if err != nil {
		return fail(stderr, "energy", err)
	}
	defer p.Close()
	if k, ok := p.sym.(interface {
		Kernel() (*symbol.Kallsyms, error)
	}); ok && o.kernel {
		if _, err := k.Kernel(); err != nil {
			p.warn.warnOnce("kallsyms", fmt.Sprintf("no -kernel-detail: %v", err))
			o.kernel = false
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if !o.json {
		fmt.Fprintf(stdout, "# energy source %s, idle %.2f W (%s); event %s @ %d Hz on %d CPUs, interval %v\n",
			p.source, p.idleWatts, p.idleSource, p.s.Event(), o.freq, len(p.s.CPUs()), o.sf.interval)
		fmt.Fprintln(stdout, "# per-function joules are estimates (cycle share of active package energy)")
	}
	show := energy.Options{PID: o.pid, Comm: o.comm, N: o.n, ByTotal: o.sort == sortTotal, KernelDetail: o.kernel, ByProgram: o.by == byProgram}
	if !o.json {
		show.N = 0 // all: printEnergy cuts the list, and unnamed has to see the rest
	}
	if o.endpoints {
		show = energy.Options{} // handlers needs every stack, and picks by itself
	}
	hinted := false
	tick := time.NewTicker(o.sf.interval)
	defer tick.Stop()
	for i := 0; o.count == 0 || i < o.count; i++ {
		select {
		case <-ctx.Done():
			return 0
		case <-tick.C:
		}
		iv, err := p.next(show)
		if errors.Is(err, errSkipped) {
			continue // next printed the warning
		}
		if err != nil {
			fmt.Fprintf(stderr, "ecobpf energy: %v\n", err)
			return 1
		}
		var r api.EndpointsResponse
		if o.endpoints {
			r = handlers(iv, p.who.services, o)
		}
		if o.json {
			var answer any = iv
			if o.endpoints {
				answer = r
			}
			if err := json.NewEncoder(stdout).Encode(answer); err != nil {
				fmt.Fprintf(stderr, "ecobpf energy: %v\n", err)
				return 1
			}
			continue
		}
		if o.endpoints {
			printHandlers(stdout, iv, r, o)
			continue
		}
		printEnergy(stdout, iv, o)
		if hint := unnamed(iv.Rows); hint != "" && !hinted {
			fmt.Fprintln(stdout, hint)
			hinted = true
		}
	}
	return 0
}

// packaged matches files that a distribution's package installed: only those have debug
// files to get. The names end up in a command that somebody runs as root, so nothing that a
// shell acts on may be in there: in a container, anybody can have any file.
var packaged = regexp.MustCompile(`^/(usr/(s?bin|lib\w*)|s?bin|lib\w*)/[\w./+@:-]+$`)

// unnamed says how to get the function names of installed programs that came without them,
// or "" if hardly any energy is in such code.
func unnamed(rows []energy.Row) string {
	files, sum := map[string]float64{}, 0.0
	for _, r := range rows {
		if strings.HasPrefix(r.Function, attrib.UnknownFrame) && packaged.MatchString(r.Module) {
			files[r.Module] += r.SelfPct
			sum += r.SelfPct
		}
	}
	if sum < 5 {
		return ""
	}
	names := slices.SortedFunc(maps.Keys(files), func(a, b string) int { return cmp.Compare(files[b], files[a]) })
	return fmt.Sprintf("%.0f%% of this is in code without function names. For installed packages this gets them (see the README): sudo scripts/debugfiles.sh %s",
		sum, strings.Join(names[:min(3, len(names))], " "))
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

	requests []gohttp.Request // what the samples' tags mean
	clockSet time.Duration    // see rapl.Reading
}

// idleWatts picks the idle baseline: the -idle-watts flag, else the calibration file
// (-calibration, or the default path), else 0 with a warning (then all package energy
// counts as active). source is what the energy is read from; "" if that is made up.
func idleWatts(flagW float64, calib, source string, warn warner) (float64, string) {
	if flagW >= 0 {
		return flagW, "-idle-watts"
	}
	p := calib
	var err error
	if p == "" {
		p, err = calibrate.DefaultPath(getenv)
	}
	if err == nil {
		c, lerr := calibrate.Load(p)
		if lerr == nil {
			if source != "" && c.Source != source {
				warn.warnOnce("idle", fmt.Sprintf("the idle baseline in %s was taken from %s, and the energy comes from %s: run ecobpf calibrate again", p, c.Source, source))
			}
			return c.Watts, p
		}
		err = lerr
	}
	warn.warnOnce("idle", fmt.Sprintf("no idle baseline (%v); using 0 W, so all package energy counts as active. Run ecobpf calibrate or pass -idle-watts", err))
	return 0, "none"
}

// openEnergySampler opens the eBPF sampler and the host symbolizer. With -mock-workload, or
// with -mock-watts on a system without eBPF (the Mac), it uses a made-up workload instead.
func openEnergySampler(o pipelineFlags, stderr io.Writer) (sampler.Sampler, energySymbolizer, processes, error) {
	if o.workload == "" {
		s, err := openSampler(sampler.Config{
			FreqHz:   o.freq,
			Event:    o.event,
			Interval: o.sf.interval,
			Warn:     func(msg string) { fmt.Fprintf(stderr, "warn: %s\n", msg) },

			Requests: o.requests,
			Xray:     o.xray,
		})
		if err == nil {
			log := &proclog.Log{}
			startPrograms(log, s, newWarner(stderr))
			cgroups := service.New(procFS)
			return s, openEnergySymbolizer(log), processes{commOf(log), fileOf(log), cgroups.Service, log, cgroups}, nil
		}
		if !errors.Is(err, sampler.ErrUnsupported) || o.sf.mockWatts <= 0 {
			return nil, nil, processes{}, err
		}
		fmt.Fprintln(stderr, "note: no eBPF sampler here; -mock-watts uses a built-in fake workload (made-up stacks)")
	} else {
		fmt.Fprintf(stderr, "note: a fake workload (-mock-workload %s), so this says nothing about this machine\n", o.workload)
	}
	if o.workload == workloadCampus {
		d, err := newCampusDay(time.Now(), o.sf.mockWatts, o.requests, o.xray)
		if err != nil {
			return nil, nil, processes{}, err
		}
		return d, d.sym, d.who, nil
	}
	s, sym, who := mockWorkloadOf(o.workload)
	return s, sym, who, nil
}

// handlers sums up one interval by request handler. It is what /api/v1/endpoints says about it.
func handlers(iv energyInterval, services service.Namer, o energyOptions) api.EndpointsResponse {
	length := time.Duration(iv.IntervalMS) * time.Millisecond
	one := export.NewInterval(export.Meta{End: iv.Time, Dt: length, Event: iv.Event,
		Source: iv.Source, CPUs: iv.CPUs, IdleWatts: iv.IdleWatts, Services: services}, iv.Result)
	return export.Endpoints([]export.Interval{one}, export.Last(length), api.Filter{PID: o.pid, Comm: o.comm}, o.n, endpoint.Default)
}

// printHandlers writes the request handlers of one interval as a table.
func printHandlers(w io.Writer, iv energyInterval, r api.EndpointsResponse, o energyOptions) {
	iv.ShownJ = r.Window.ShownJ
	printHead(w, iv, o, "handlers", r.Count)
	if iv.ShownJ == 0 {
		fmt.Fprintln(w, "no samples")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "rank\t       J\t      ±\t     %\thandler\tpid/comm")
	rest := iv.ShownJ - r.OtherJ
	for _, e := range r.Endpoints {
		rest -= e.EnergyJ
		fmt.Fprintf(tw, "%4d\t%8.4f\t%7.4f\t%5.1f%%\t%s\t%d/%s\n", e.Rank, e.EnergyJ, e.MarginJ, e.Pct, e.Endpoint, e.PID, e.Comm)
	}
	if more := r.Count - len(r.Endpoints); more > 0 {
		fmt.Fprintf(tw, "\t%8.4f\t\t%5.1f%%\t%d more (-n %d)\t\n", max(0, rest), 100*max(0, rest)/iv.ShownJ, more, r.Count)
	}
	fmt.Fprintf(tw, "\t%8.4f\t\t%5.1f%%\tin no request handler\t\n", r.OtherJ, 100*r.OtherJ/iv.ShownJ)
	tw.Flush()
}

// printEnergy writes one interval as a table.
func printEnergy(w io.Writer, iv energyInterval, o energyOptions) {
	printHead(w, iv, o, "functions", iv.Functions)
	if len(iv.Rows) == 0 {
		fmt.Fprintln(w, "no samples")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "rank\t  self J\t      ±\t total J\t      ±\t self%\tfunction\tmodule\t"+whoseHead(o.by))
	for _, r := range iv.Rows[:min(o.n, len(iv.Rows))] {
		mod := r.Module
		if strings.HasPrefix(mod, "/") {
			mod = path.Base(mod)
		}
		if mod == "" {
			mod = "-"
		}
		fmt.Fprintf(tw, "%4d\t%8.4f\t%7.4f\t%8.4f\t%7.4f\t%5.1f%%\t%s\t%s\t%s\n",
			r.Rank, r.SelfJ, r.SelfMarginJ, r.TotalJ, r.TotalMarginJ, r.SelfPct, r.Function, mod, whose(o.by, r.PID, r.Comm, r.Processes))
	}
	tw.Flush()
}

// printHead writes the line above the table of one interval: its energy, and how many rows
// there are.
func printHead(w io.Writer, iv energyInterval, o energyOptions, what string, count int) {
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
	fmt.Fprintf(w, "\n%s  package %.3f J  idle %.3f J  active %.3f J  unattributed %.3f J%s  %s %d\n",
		iv.Time.Format("15:04:05.000"), iv.PackageJ, iv.IdleJ, iv.ActiveJ, iv.UnattributedJ, scope, what, count)
}
