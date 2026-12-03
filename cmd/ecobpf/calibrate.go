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
)

// runCalibrate measures idle package power (median watts) and writes calibration.json.
func runCalibrate(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("calibrate", flag.ContinueOnError)
	var sf sourceFlags
	sf.register(fl)
	duration := fl.Duration("duration", 30*time.Second, "how long to measure; keep the machine idle")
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
		fmt.Fprintf(stderr, "ecobpf calibrate: %v\n", err)
		return 1
	}

	n := int(*duration / sf.interval)
	fmt.Fprintf(stderr, "measuring idle power from %s for %v (%d readings); keep the machine idle...\n", name, *duration, n)
	watts, rejected, err := calibrate.Measure(m, time.Sleep, n, sf.interval)
	if err != nil {
		fmt.Fprintf(stderr, "ecobpf calibrate: %v (%d rejected)\n", err, rejected)
		return 1
	}
	cpu, kernel := calibrate.HostInfo(os.DirFS("/"))
	c := calibrate.Calibration{
		Version:    calibrate.SchemaVersion,
		Watts:      calibrate.Median(watts),
		Samples:    len(watts),
		Rejected:   rejected,
		IntervalMS: sf.interval.Milliseconds(),
		Timestamp:  time.Now().UTC().Truncate(time.Second),
		Source:     name,
		CPUModel:   cpu,
		Kernel:     kernel,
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
