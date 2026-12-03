package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
)

// openSampler is replaced by tests with a fake sampler.
var openSampler = sampler.Open

// runTop is `ecobpf top`. S5 implements only -raw (sampler debug view); the symbolized
// top-N functions view arrives in S7.
func runTop(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("top", flag.ContinueOnError)
	raw := fl.Bool("raw", false, "print raw per-CPU sample counts and top stack ids (sampler debug view)")
	interval := fl.Duration("interval", time.Second, "read interval (100ms to 5s)")
	count := fl.Int("count", 0, "stop after this many intervals (0 = run until interrupted)")
	freq := fl.Int("freq", sampler.DefaultFreqHz, "samples per second per CPU")
	eventName := fl.String("event", "auto", "perf event: auto (cycles, fall back to cpu-clock), cycles or cpu-clock")
	topN := fl.Int("n", 10, "stack id pairs to show per interval")
	var event sampler.Event
	if !parseFlags(fl, args, stderr, func() error {
		if *interval < minInterval || *interval > maxInterval {
			return fmt.Errorf("-interval %v is outside %v to %v", *interval, minInterval, maxInterval)
		}
		if *count < 0 {
			return errors.New("-count must be >= 0")
		}
		if *freq < 1 {
			return errors.New("-freq must be >= 1")
		}
		if *topN < 1 {
			return errors.New("-n must be >= 1")
		}
		var err error
		event, err = sampler.ParseEvent(*eventName)
		return err
	}) {
		return 2
	}
	if !*raw {
		fmt.Fprintln(stderr, "ecobpf top: not implemented yet (planned in S7); use `ecobpf top -raw` for the sampler view")
		return 1
	}

	s, err := openSampler(sampler.Config{
		FreqHz: *freq,
		Event:  event,
		Warn:   func(msg string) { fmt.Fprintf(stderr, "warn: %s\n", msg) },
	})
	if err != nil {
		fmt.Fprintf(stderr, "ecobpf top: %v\n", err)
		return 1
	}
	defer s.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fmt.Fprintf(stdout, "# event %s @ %d Hz on %d CPUs, interval %v\n", s.Event(), *freq, len(s.CPUs()), *interval)
	tick := time.NewTicker(*interval)
	defer tick.Stop()
	for i := 0; *count == 0 || i < *count; i++ {
		select {
		case <-ctx.Done():
			return 0
		case now := <-tick.C:
			b, err := s.Read()
			if err != nil {
				fmt.Fprintf(stderr, "ecobpf top: %v\n", err)
				return 1
			}
			printRaw(stdout, now, b, *topN)
		}
	}
	return 0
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
