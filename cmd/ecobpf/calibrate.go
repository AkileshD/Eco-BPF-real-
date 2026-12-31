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
	"strings"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/calibrate"
	"github.com/AkileshD/Eco-BPF-real-/internal/rapl"
)

// idleTime is how long the idle baseline is measured (locked decision 6). Tests replace it.
var idleTime = 30 * time.Second

// measureIdle reads package power for duration and returns the median as a calibration.
func measureIdle(m *rapl.Meter, source string, duration, interval time.Duration, stderr io.Writer) (calibrate.Calibration, error) {
	n := int(duration / interval)
	fmt.Fprintf(stderr, "measuring idle power from %s for %v (%d readings); keep the machine idle...\n", source, duration, n)
	watts, rejected, err := calibrate.Measure(m, time.Sleep, n, interval)
	if err != nil {
		return calibrate.Calibration{}, fmt.Errorf("%w (%d rejected)", err, rejected)
	}
	c := baseline(calibrate.Median(watts), len(watts), interval, source)
	c.Rejected = rejected
	return c, nil
}

// baseline is the calibration of this machine, taken now.
func baseline(watts float64, samples int, interval time.Duration, source string) calibrate.Calibration {
	cpu, kernel := calibrate.HostInfo(os.DirFS("/"))
	return calibrate.Calibration{
		Version:    calibrate.SchemaVersion,
		Watts:      watts,
		Samples:    samples,
		IntervalMS: interval.Milliseconds(),
		Timestamp:  time.Now().UTC().Truncate(time.Second),
		Source:     source,
		CPUModel:   cpu,
		Kernel:     kernel,
	}
}

// leastSeconds is how much of a minute must be recorded for quietest to look at it. The few
// seconds before or after a restart say little.
const leastSeconds = 30

// quietest is for a server that is never quiet, where 30 seconds of any time are too high: it
// takes the minute with the lowest power out of those that the running agent has saved.
func quietest(ctx context.Context, c *api.Client, window time.Duration, stderr io.Writer) (calibrate.Calibration, error) {
	var none calibrate.Calibration
	h, err := c.Health(ctx)
	if err != nil {
		return none, err
	}
	if h.History == nil {
		return none, errors.New("this agent saves no history; start it with -history FOLDER")
	}
	now := time.Now()
	from := now.Add(-window)
	if h.History.Oldest != nil && h.History.Oldest.After(from) {
		from = *h.History.Oldest
	}
	minutes, least, most, at := 0, math.Inf(1), 0.0, time.Time{}
	for ; from.Before(now); from = from.Add(24 * time.Hour) { // day by day, because the answer for weeks is big
		to := from.Add(24 * time.Hour)
		if to.After(now) {
			to = now
		}
		r, err := c.History(ctx, api.Query{From: from, To: to})
		if err != nil {
			return none, err
		}
		for _, m := range r.Minutes {
			if m.Seconds < leastSeconds {
				continue
			}
			watts := m.PackageJ / m.Seconds
			minutes++
			most = max(most, watts)
			if watts < least {
				least, at = watts, m.From
			}
		}
	}
	if minutes == 0 {
		return none, fmt.Errorf("the agent has saved no minute in the last %s; try again after a day", inWords(window))
	}
	fmt.Fprintf(stderr, "the quietest of %d minutes began at %s and took %.2f W, the busiest one %.2f W\n", minutes, at.Local().Format(pastTime), least, most)
	fmt.Fprintln(stderr, "if the server worked in that minute too, its real idle power is lower")
	return baseline(least, minutes, time.Minute, h.Source), nil
}

// runCalibrate measures idle package power (median watts) and writes calibration.json.
func runCalibrate(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("calibrate", flag.ContinueOnError)
	var sf sourceFlags
	sf.register(fl)
	duration := fl.Duration("duration", idleTime, "how long to measure; keep the machine idle")
	recorded := fl.Duration("recorded", 0, "for a server that is never quiet: measure nothing, and take the quietest minute that\nthe running agent has saved in this time, such as 24h")
	agent := fl.String("agent", agentURL, "with -recorded: the running agent's address")
	out := fl.String("out", "", "output file (default $XDG_CONFIG_HOME or ~/.config, then ecobpf/calibration.json)")
	if !parseFlags(fl, args, stderr, func() error {
		if *recorded < 0 {
			return errors.New("-recorded must not be below 0")
		}
		if *duration < sf.interval {
			return errors.New("-duration must be at least -interval")
		}
		return sf.validate()
	}) {
		return 2
	}
	path := *out
	if path == "" {
		p, err := calibrate.DefaultPath(os.Getenv)
		if err != nil {
			fmt.Fprintf(stderr, "ecobpf calibrate: %v\n", err)
			return 1
		}
		path = p
	}
	var c calibrate.Calibration
	var err error
	if *recorded > 0 {
		c, err = quietest(context.Background(), api.NewClient(strings.TrimSuffix(*agent, "/")), *recorded, stderr)
	} else {
		var m *rapl.Meter
		var name string
		if m, name, err = sf.meter(); err == nil {
			c, err = measureIdle(m, name, *duration, sf.interval, stderr)
		}
	}
	if err != nil {
		return fail(stderr, "calibrate", err)
	}
	if err := calibrate.Save(path, c); err != nil {
		fmt.Fprintf(stderr, "ecobpf calibrate: %v\n", err)
		return 1
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	fmt.Fprintf(stdout, "%s\n", b)
	fmt.Fprintf(stderr, "wrote %s\n", path)
	return 0
}
