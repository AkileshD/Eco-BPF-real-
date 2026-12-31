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
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/proclog"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
	"github.com/AkileshD/Eco-BPF-real-/internal/top"
)

// topSymbolizer is what `top` needs from symbol.Resolver; tests pass a fake.
type topSymbolizer interface {
	symbol.Symbolizer
	Refresh()
	Kernel() (*symbol.Kallsyms, error)
}

// Replaced by tests: the sampler, the symbolizer and the /proc root for comm names.
var (
	openSampler    = sampler.Open
	openSymbolizer = func(l *proclog.Log) topSymbolizer { return symbol.NewHost(symbol.Config{Past: l.Code}) }
	procFS         = os.DirFS("/")
)

// topOptions are the parsed flags of `ecobpf top`.
type topOptions struct {
	raw, json, kernelDetail bool
	sort                    string // sortSelf or sortTotal
	by                      string // byProcess or byProgram
	interval                time.Duration
	count, freq, n          int
	pid                     uint32
	comm                    string
	event                   sampler.Event
}

// The orders of the rows in `top` and `energy`, and whose functions a row adds up.
const (
	sortSelf  = "self"
	sortTotal = "total"
	byProcess = "process"
	byProgram = "program"
)

func rowVars(fl *flag.FlagSet, sort, by *string) {
	fl.StringVar(sort, "sort", sortSelf, "what comes first: self (the functions that do the work) or total (with all that they call)")
	fl.StringVar(by, "by", byProcess, "process: one row for a function of each process; program: one row for all processes with the same name")
}

func checkRows(sort, by string) error {
	if sort != sortSelf && sort != sortTotal {
		return fmt.Errorf("-sort %q: want %s or %s", sort, sortSelf, sortTotal)
	}
	if by != byProcess && by != byProgram {
		return fmt.Errorf("-by %q: want %s or %s", by, byProcess, byProgram)
	}
	return nil
}

// whose is the end of a row, and whoseHead stands above it: a process, or a program and how
// many processes it has.
func whose(by string, pid uint32, comm string, processes int) string {
	if by == byProgram {
		return fmt.Sprintf("%s\t%d", comm, processes)
	}
	return fmt.Sprintf("%d/%s", pid, comm)
}

func whoseHead(by string) string {
	if by == byProgram {
		return "program\tprocesses"
	}
	return "pid/comm"
}

// runTop is `ecobpf top`: every interval it drains the sampler, symbolizes every frame
// and prints the top functions by share of sampled cycles (no energy; that is
// `ecobpf energy`). -raw keeps the S5 sampler debug view.
func runTop(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("top", flag.ContinueOnError)
	var o topOptions
	fl.BoolVar(&o.raw, "raw", false, "print raw per-CPU sample counts and top stack ids (sampler debug view)")
	fl.BoolVar(&o.json, "json", false, "print one JSON object per interval instead of a table")
	fl.BoolVar(&o.kernelDetail, "kernel-detail", false, "name kernel functions (from /proc/kallsyms) instead of one [kernel] row")
	fl.DurationVar(&o.interval, "interval", time.Second, "read interval (100ms to 5s)")
	fl.IntVar(&o.count, "count", 0, "stop after this many intervals (0 = run until interrupted)")
	fl.IntVar(&o.freq, "freq", sampler.DefaultFreqHz, "samples per second per CPU")
	eventName := fl.String("event", "auto", "perf event: auto (cycles, fall back to cpu-clock), cycles or cpu-clock")
	fl.IntVar(&o.n, "n", 10, "rows to show per interval")
	pid := fl.Int("pid", 0, "only this process (pid = TGID); 0 = all")
	fl.StringVar(&o.comm, "comm", "", "only processes with this command name (as in /proc/<pid>/comm)")
	rowVars(fl, &o.sort, &o.by)
	if !parseFlags(fl, args, stderr, func() error {
		if err := checkRows(o.sort, o.by); err != nil {
			return err
		}
		if o.interval < minInterval || o.interval > maxInterval {
			return fmt.Errorf("-interval %v is outside %v to %v", o.interval, minInterval, maxInterval)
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
		if o.raw && (o.json || o.kernelDetail || o.pid != 0 || o.comm != "" || o.sort != sortSelf || o.by != byProcess) {
			return errors.New("-raw does not take -json, -kernel-detail, -pid, -comm, -sort or -by")
		}
		var err error
		o.event, err = sampler.ParseEvent(*eventName)
		return err
	}) {
		return 2
	}

	s, err := openSampler(sampler.Config{
		FreqHz:   o.freq,
		Event:    o.event,
		Interval: o.interval,
		Warn:     func(msg string) { fmt.Fprintf(stderr, "warn: %s\n", msg) },
	})
	if err != nil {
		return fail(stderr, "top", err)
	}
	defer s.Close()

	var v *topView
	if !o.raw {
		v = newTopView(o, s, stdout, stderr)
		defer v.programs.Close()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if !o.json {
		fmt.Fprintf(stdout, "# event %s @ %d Hz on %d CPUs, interval %v\n", s.Event(), o.freq, len(s.CPUs()), o.interval)
	}
	tick := time.NewTicker(o.interval)
	defer tick.Stop()
	for i := 0; o.count == 0 || i < o.count; i++ {
		select {
		case <-ctx.Done():
			return 0
		case now := <-tick.C:
			b, err := s.Read()
			if err != nil {
				fmt.Fprintf(stderr, "ecobpf top: %v\n", err)
				return 1
			}
			if b.Gap != "" {
				fmt.Fprintf(stderr, "warn: %s\n", b.Gap)
			}
			if o.raw {
				printRaw(stdout, now, b, o.n)
				continue
			}
			if b.Gap != "" {
				startPrograms(v.programs, s, v.warner)
				continue
			}
			if err := v.interval(now, b); err != nil {
				fmt.Fprintf(stderr, "ecobpf top: %v\n", err)
				return 1
			}
		}
	}
	return 0
}

// topView is the full (symbolized) view: one table or JSON object per interval.
type topView struct {
	o              topOptions
	s              sampler.Sampler
	sym            topSymbolizer
	programs       *proclog.Log
	comm           top.CommFunc
	stdout, stderr io.Writer
	warner
}

func newTopView(o topOptions, s sampler.Sampler, stdout, stderr io.Writer) *topView {
	programs := &proclog.Log{}
	v := &topView{
		o: o, s: s, sym: openSymbolizer(programs), programs: programs,
		comm: commOf(programs), stdout: stdout, stderr: stderr, warner: newWarner(stderr),
	}
	startPrograms(programs, s, v.warner)
	if _, err := v.sym.Kernel(); err != nil {
		what := "kernel frames still count as [kernel]"
		if o.kernelDetail {
			what = "-kernel-detail will show them as [unknown]"
		}
		v.warnOnce("kallsyms", fmt.Sprintf("kernel symbols unavailable (%v); %s", err, what))
	}
	return v
}

// topInterval is the -json output: the sampler's health for the interval plus the
// table. Percentages are shares of shown_weight, so they are estimates of cycle share.
type topInterval struct {
	Time       time.Time `json:"time"`
	IntervalMS int64     `json:"interval_ms"`
	Event      string    `json:"event"`
	CPUs       int       `json:"cpus"`
	health
	KernelDetail bool `json:"kernel_detail"`
	top.Table
}

// interval symbolizes and prints one Read.
func (v *topView) interval(at time.Time, b sampler.Batch) error {
	readPrograms(v.programs, v.warner)
	v.sym.Refresh() // processes come and go: re-read their maps once per interval
	tb := top.Aggregate(b.Samples(), v.sym, v.comm, top.Options{
		KernelDetail: v.o.kernelDetail, PID: v.o.pid, Comm: v.o.comm, N: v.o.n, ByTotal: v.o.sort == sortTotal,
		ByProgram: v.o.by == byProgram,
	})
	iv := topInterval{
		Time: at, IntervalMS: v.o.interval.Milliseconds(), Event: v.s.Event().String(), CPUs: len(v.s.CPUs()),
		health: healthOf(b), KernelDetail: v.o.kernelDetail, Table: tb,
	}
	v.warnHealth(iv.health)
	if v.o.json {
		return json.NewEncoder(v.stdout).Encode(iv)
	}
	printTable(v.stdout, iv, v.o)
	return nil
}

// printTable writes one interval of the full view.
func printTable(w io.Writer, iv topInterval, o topOptions) {
	shown := 0.0
	if iv.Weight > 0 {
		shown = 100 * float64(iv.ShownWeight) / float64(iv.Weight)
	}
	var filter []string
	if o.pid != 0 {
		filter = append(filter, fmt.Sprintf("pid %d", o.pid))
	}
	if o.comm != "" {
		filter = append(filter, "comm "+o.comm)
	}
	scope := "all processes"
	if len(filter) > 0 {
		scope = strings.Join(filter, ", ")
	}
	fmt.Fprintf(w, "\n%s  event %s  samples %d (idle %d)  %s: %.1f%% of weight  functions %d\n",
		iv.Time.Format("15:04:05.000"), iv.Event, iv.CPUSamples, iv.Idle, scope, shown, iv.Functions)
	if len(iv.Rows) == 0 {
		fmt.Fprintln(w, "no samples")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "rank\t self%\ttotal%\tfunction\tmodule\t"+whoseHead(o.by))
	for _, r := range iv.Rows {
		mod := r.Module
		if strings.HasPrefix(mod, "/") {
			mod = path.Base(mod)
		}
		if mod == "" {
			mod = "-"
		}
		fmt.Fprintf(tw, "%4d\t%5.1f%%\t%5.1f%%\t%s\t%s\t%s\n",
			r.Rank, r.SelfPct, r.TotalPct, r.Function, mod, whose(o.by, r.PID, r.Comm, r.Processes))
	}
	tw.Flush()
}

// stackPair groups records that share a process and a (user, kernel) stack id pair.
type stackPair struct {
	tgid       uint32
	user, kern int32
}

// printRaw writes one interval of the raw view: totals, a per-CPU table and the top n
// stack id pairs by weight.
func printRaw(w io.Writer, at time.Time, b sampler.Batch, n int) {
	var tot sampler.CPUStats
	for _, c := range b.CPUs {
		tot.Samples += c.Samples
		tot.Weight += c.Weight
		tot.Idle += c.Idle
		tot.Dropped += c.Dropped
		tot.StackErrors += c.StackErrors
	}
	fmt.Fprintf(w, "\n%s  samples %d  idle %d  dropped %d  stack-errors %d  missing-stacks %d  keys %d\n",
		at.Format("15:04:05.000"), tot.Samples, tot.Idle, tot.Dropped, tot.StackErrors, b.MissingStacks, len(b.Records))
	fmt.Fprintf(w, "%5s %9s %7s %8s %16s\n", "cpu", "samples", "idle", "dropped", "weight")
	for _, c := range b.CPUs {
		fmt.Fprintf(w, "%5d %9d %7d %8d %16d\n", c.CPU, c.Samples, c.Idle, c.Dropped, c.Weight)
	}

	type row struct {
		key            stackPair
		weight         uint64
		uDepth, kDepth int
		leaf           uint64
	}
	byPair := map[stackPair]*row{}
	var total uint64
	for _, r := range b.Records {
		k := stackPair{r.Sample.TGID, r.UserStackID, r.KernStackID}
		e := byPair[k]
		if e == nil {
			e = &row{key: k, uDepth: len(r.Sample.User), kDepth: len(r.Sample.Kernel)}
			if len(r.Sample.User) > 0 {
				e.leaf = r.Sample.User[0]
			}
			byPair[k] = e
		}
		e.weight += r.Sample.Weight
		total += r.Sample.Weight
	}
	rows := make([]*row, 0, len(byPair))
	for _, e := range byPair {
		rows = append(rows, e)
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.weight != b.weight {
			return a.weight > b.weight
		}
		if a.key.tgid != b.key.tgid {
			return a.key.tgid < b.key.tgid
		}
		if a.key.user != b.key.user {
			return a.key.user < b.key.user
		}
		return a.key.kern < b.key.kern
	})
	if len(rows) > n {
		rows = rows[:n]
	}
	fmt.Fprintf(w, "top %d stack id pairs by weight:\n", len(rows))
	fmt.Fprintf(w, "%16s %6s %8s %8s %8s %6s %18s\n", "weight", "share", "tgid", "user_id", "kern_id", "u/k", "user leaf")
	for _, e := range rows {
		share := 0.0
		if total > 0 {
			share = 100 * float64(e.weight) / float64(total)
		}
		leaf := "-"
		if e.uDepth > 0 {
			leaf = fmt.Sprintf("0x%x", e.leaf)
		}
		fmt.Fprintf(w, "%16d %5.1f%% %8d %8d %8d %6s %18s\n",
			e.weight, share, e.key.tgid, e.key.user, e.key.kern,
			fmt.Sprintf("%d/%d", e.uDepth, e.kDepth), leaf)
	}
}
