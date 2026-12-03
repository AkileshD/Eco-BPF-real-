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
	openSymbolizer = func() topSymbolizer { return symbol.NewHost(symbol.Config{}) }
	procFS         = os.DirFS("/")
)

// topOptions are the parsed flags of `ecobpf top`.
type topOptions struct {
	raw, json, kernelDetail bool
	interval                time.Duration
	count, freq, n          int
	pid                     uint32
	comm                    string
	event                   sampler.Event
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
	if !parseFlags(fl, args, stderr, func() error {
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
		if o.raw && (o.json || o.kernelDetail || o.pid != 0 || o.comm != "") {
			return errors.New("-raw does not take -json, -kernel-detail, -pid or -comm")
		}
		var err error
		o.event, err = sampler.ParseEvent(*eventName)
		return err
	}) {
		return 2
	}

	s, err := openSampler(sampler.Config{
		FreqHz: o.freq,
		Event:  o.event,
		Warn:   func(msg string) { fmt.Fprintf(stderr, "warn: %s\n", msg) },
	})
	if err != nil {
		fmt.Fprintf(stderr, "ecobpf top: %v\n", err)
		return 1
	}
	defer s.Close()

	var v *topView
	if !o.raw {
		v = newTopView(o, s, openSymbolizer(), stdout, stderr)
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
			if o.raw {
				printRaw(stdout, now, b, o.n)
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
	event          string
	cpus           int
	sym            topSymbolizer
	comm           top.CommFunc
	stdout, stderr io.Writer
	warned         map[string]bool // warnings already printed (each is printed once)
}

func newTopView(o topOptions, s sampler.Sampler, sym topSymbolizer, stdout, stderr io.Writer) *topView {
	v := &topView{
		o: o, event: s.Event().String(), cpus: len(s.CPUs()), sym: sym,
		comm: top.ProcComm(procFS), stdout: stdout, stderr: stderr, warned: map[string]bool{},
	}
	if _, err := sym.Kernel(); err != nil {
		what := "kernel frames still count as [kernel]"
		if o.kernelDetail {
			what = "-kernel-detail will show them as [unknown]"
		}
		v.warnOnce("kallsyms", fmt.Sprintf("kernel symbols unavailable (%v); %s", err, what))
	}
	return v
}

func (v *topView) warnOnce(key, msg string) {
	if !v.warned[key] {
		v.warned[key] = true
		fmt.Fprintf(v.stderr, "warn: %s\n", msg)
	}
}

// topInterval is the -json output: the sampler's health for the interval plus the
// table. Percentages are shares of shown_weight, so they are estimates of cycle share.
type topInterval struct {
	Time          time.Time `json:"time"`
	IntervalMS    int64     `json:"interval_ms"`
	Event         string    `json:"event"`
	CPUs          int       `json:"cpus"`
	CPUSamples    uint64    `json:"cpu_samples"` // non-idle samples, all CPUs
	Idle          uint64    `json:"idle"`
	Dropped       uint64    `json:"dropped"`
	StackErrors   uint64    `json:"stack_errors"`
	MissingStacks int       `json:"missing_stacks"`
	KernelDetail  bool      `json:"kernel_detail"`
	top.Table
}

// interval symbolizes and prints one Read.
func (v *topView) interval(at time.Time, b sampler.Batch) error {
	v.sym.Refresh() // processes come and go: re-read their maps once per interval
	tb := top.Aggregate(b.Samples(), v.sym, v.comm, top.Options{
		KernelDetail: v.o.kernelDetail, PID: v.o.pid, Comm: v.o.comm, N: v.o.n,
	})
	iv := topInterval{
		Time: at, IntervalMS: v.o.interval.Milliseconds(), Event: v.event, CPUs: v.cpus,
		MissingStacks: b.MissingStacks, KernelDetail: v.o.kernelDetail, Table: tb,
	}
	for _, c := range b.CPUs {
		iv.CPUSamples += c.Samples
		iv.Idle += c.Idle
		iv.Dropped += c.Dropped
		iv.StackErrors += c.StackErrors
	}
	if iv.MissingStacks > 0 {
		v.warnOnce("missing", fmt.Sprintf("%d stacks were gone from the stack table when read; those samples count as [unknown] (shown once)", iv.MissingStacks))
	}
	if iv.StackErrors > 0 {
		v.warnOnce("stackerr", fmt.Sprintf("%d stack-table collisions (stack_errors); those samples lost a stack (shown once)", iv.StackErrors))
	}
	if iv.Dropped > 0 {
		v.warnOnce("dropped", fmt.Sprintf("%d samples dropped: the counts map was full (shown once)", iv.Dropped))
	}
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
	fmt.Fprintln(tw, "rank\t self%\ttotal%\tfunction\tmodule\tpid/comm")
	for _, r := range iv.Rows {
		mod := r.Module
		if strings.HasPrefix(mod, "/") {
			mod = path.Base(mod)
		}
		if mod == "" {
			mod = "-"
		}
		fmt.Fprintf(tw, "%4d\t%5.1f%%\t%5.1f%%\t%s\t%s\t%d/%s\n",
			r.Rank, r.SelfPct, r.TotalPct, r.Function, mod, r.PID, r.Comm)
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
