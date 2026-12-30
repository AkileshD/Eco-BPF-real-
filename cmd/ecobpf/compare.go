package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/compare"
)

// agentURL is where record finds a running agent.
const agentURL = "http://" + defaultServeAddr

// recordParts is in how many parts record cuts the time, for compare to see how much each
// function's energy differs from one part to the next.
const recordParts = 10

// pollEvery is how often record asks the agent whether the run is complete.
var pollEvery = 200 * time.Millisecond

// runRecord is `ecobpf record FILE`: it saves the next seconds of a running agent
// (ecobpf serve, or the service), or past ones with -from, to a file for `ecobpf
// compare`. It only reads the API, so it needs no root.
func runRecord(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("record", flag.ContinueOnError)
	agent := fl.String("agent", agentURL, "the running agent's address")
	length := fl.Duration("for", 20*time.Second, "how long to record")
	since := fl.String("from", "", "record the past instead, from this time on, such as 07:34 (see ecobpf history)")
	var from time.Time
	if !parseFlags(fl, args, stderr, func() (err error) {
		if *length < time.Second {
			return errors.New("-for must be at least 1s")
		}
		if *since != "" {
			from, err = parsePast(*since, time.Now())
		}
		return err
	}) {
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	c := api.NewClient(strings.TrimSuffix(*agent, "/"))
	var run compare.Run
	var err error
	if from.IsZero() {
		fmt.Fprintf(stdout, "Recording %v. Keep the load running.\n", *length)
		run, err = record(ctx, c, *length)
	} else {
		run, err = recordPast(ctx, c, from, *length)
	}
	if err == nil {
		err = run.Save(fl.Arg(0))
	}
	if err != nil {
		return fail(stderr, "record", err)
	}
	fmt.Fprintf(stdout, "Saved %.0f s to %s: %.1f J above idle, %d different stacks.\n",
		run.Seconds(), fl.Arg(0), run.Flame.Window.ActiveJ, run.Flame.Count)
	return 0
}

// record waits until the agent has seen the whole run, then reads it in one window.
// All times are the agent's, so its clock may differ from ours.
func record(ctx context.Context, c *api.Client, length time.Duration) (compare.Run, error) {
	run := compare.Run{Version: compare.RunVersion}
	var done time.Time // the end of an interval that started after the run did
	for {
		h, err := c.Health(ctx)
		if err != nil {
			return run, err
		}
		interval := time.Duration(h.IntervalMS) * time.Millisecond
		if need := int(length/interval) + 1; h.Keep < need {
			return run, fmt.Errorf("the agent keeps only the last %d intervals of %v; record less, or start it with -keep %d", h.Keep, interval, need)
		}
		if h.LastInterval != nil {
			if done.IsZero() {
				done = h.LastInterval.Add(interval + length)
			}
			if !h.LastInterval.Before(done) {
				run.Agent = h
				run.Flame, err = c.Flame(ctx, api.Query{Window: length, Points: recordParts})
				return run, err
			}
		}
		select {
		case <-ctx.Done():
			return run, errors.New("stopped before the end; nothing saved")
		case <-time.After(pollEvery):
		}
	}
}

// recordPast reads a time that is over, from the agent's memory or its history.
func recordPast(ctx context.Context, c *api.Client, from time.Time, length time.Duration) (compare.Run, error) {
	run := compare.Run{Version: compare.RunVersion}
	var err error
	if run.Agent, err = c.Health(ctx); err != nil {
		return run, err
	}
	run.Flame, err = c.Flame(ctx, api.Query{From: from, To: from.Add(length), Points: recordParts})
	if err == nil && run.Flame.Window.Intervals == 0 {
		err = fmt.Errorf("the agent has nothing of the %v from %s on", length, from.Format(pastTime))
	}
	return run, err
}

// runCompare is `ecobpf compare BEFORE AFTER`: what changed between two recorded runs.
func runCompare(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("compare", flag.ContinueOnError)
	var opt compare.Options
	fl.StringVar(&opt.Comm, "comm", "", "only this program (its command name)")
	n := fl.Int("n", 10, "the most functions to list")
	svg := fl.String("svg", "", "also draw both runs as flamegraphs into this SVG file")
	asJSON := fl.Bool("json", false, "print JSON, with every function")
	fl.Func("rps", "requests per second in each run, `before,after`: compares energy per request", func(s string) (err error) {
		opt.RateBefore, opt.RateAfter, err = parseRates(s)
		return err
	})
	if !parseFlags(fl, args, stderr, func() error {
		if *n < 1 {
			return errors.New("-n must be >= 1")
		}
		return nil
	}) {
		return 2
	}
	var runs [2]compare.Run
	for i := range runs {
		var err error
		if runs[i], err = compare.Load(fl.Arg(i)); err != nil {
			return fail(stderr, "compare", err)
		}
	}
	d := compare.Compare(runs[0], runs[1], opt)
	if len(d.Rows) == 0 {
		return fail(stderr, "compare", fmt.Errorf("no program is called %q in either run", opt.Comm))
	}
	about := stdout // what is said beside the comparison itself
	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(d); err != nil {
			return fail(stderr, "compare", err)
		}
		about = stderr
	} else {
		compare.WriteList(stdout, d, *n)
	}
	for _, w := range compare.Warnings(runs[0], runs[1], opt) {
		fmt.Fprintf(about, "Note: %s.\n", w)
	}
	if *svg != "" {
		if err := writeSVG(*svg, d, fl.Arg(0), fl.Arg(1)); err != nil {
			return fail(stderr, "compare", err)
		}
		fmt.Fprintf(about, "Flamegraphs: %s (open it in a browser)\n", *svg)
	}
	return 0
}

func writeSVG(path string, d compare.Diff, before, after string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	err = compare.WriteSVG(f, d, filepath.Base(before), filepath.Base(after))
	return errors.Join(err, f.Close())
}

// parseRates reads -rps: two numbers above zero with a comma between them.
func parseRates(s string) (before, after float64, err error) {
	b, a, ok := strings.Cut(s, ",")
	if ok {
		before, err = strconv.ParseFloat(strings.TrimSpace(b), 64)
	}
	if ok && err == nil {
		after, err = strconv.ParseFloat(strings.TrimSpace(a), 64)
	}
	if !ok || err != nil || !(before > 0 && after > 0) {
		return 0, 0, errors.New("want two numbers above 0, such as 52,410")
	}
	return before, after, nil
}
