package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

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
	cpu, kernel := calibrate.HostInfo(os.DirFS("/"))
	return calibrate.Calibration{
		Version:    calibrate.SchemaVersion,
		Watts:      calibrate.Median(watts),
		Samples:    len(watts),
		Rejected:   rejected,
		IntervalMS: interval.Milliseconds(),
		Timestamp:  time.Now().UTC().Truncate(time.Second),
		Source:     source,
		CPUModel:   cpu,
		Kernel:     kernel,
	}, nil
}

// runCalibrate measures idle package power (median watts) and writes calibration.json.
func runCalibrate(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("calibrate", flag.ContinueOnError)
	var sf sourceFlags
	sf.register(fl)
	duration := fl.Duration("duration", idleTime, "how long to measure; keep the machine idle")
	out := fl.String("out", "", "output file (default $XDG_CONFIG_HOME or ~/.config, then ecobpf/calibration.json)")
	if !parseFlags(fl, args, stderr, func() error {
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
	m, name, err := sf.meter()
	if err != nil {
		return fail(stderr, "calibrate", err)
	}

	c, err := measureIdle(m, name, *duration, sf.interval, stderr)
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
