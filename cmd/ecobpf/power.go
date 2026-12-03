package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/rapl"
)

// Interval bounds from locked decision 3 (100 ms – 5 s).
const minInterval, maxInterval = 100 * time.Millisecond, 5 * time.Second

// sourceFlags are the energy-source flags shared by power and calibrate.
type sourceFlags struct {
	interval  time.Duration
	maxWatts  float64
	mockWatts float64
}

func (s *sourceFlags) register(fl *flag.FlagSet) {
	fl.DurationVar(&s.interval, "interval", time.Second, "reading interval (100ms to 5s)")
	fl.Float64Var(&s.maxWatts, "max-watts", rapl.DefaultMaxWatts, "readings above this power are rejected as implausible")
	fl.Float64Var(&s.mockWatts, "mock-watts", 0, "use a mock source drawing this many watts instead of RAPL (dev only)")
}

func (s *sourceFlags) validate() error {
	if s.interval < minInterval || s.interval > maxInterval {
		return fmt.Errorf("-interval %v is outside %v to %v", s.interval, minInterval, maxInterval)
	}
	if s.maxWatts <= 0 {
		return errors.New("-max-watts must be > 0")
	}
	if s.mockWatts < 0 {
		return errors.New("-mock-watts must be >= 0")
	}
	return nil
}

// meter opens the energy source (mock if -mock-watts > 0, else RAPL) and a Meter on it.
func (s *sourceFlags) meter() (*rapl.Meter, string, error) {
	var src rapl.EnergySource
	var err error
	if s.mockWatts > 0 {
		src, err = rapl.NewMock(rapl.MockConfig{Watts: s.mockWatts})
	} else {
		src, err = rapl.Open()
	}
	if err != nil {
		return nil, "", err
	}
	m, err := rapl.NewMeter(src, nil, s.maxWatts)
	return m, src.Name(), err
}

// parseFlags parses args and reports flag errors (exit 2) to stderr.
func parseFlags(fl *flag.FlagSet, args []string, stderr io.Writer, validate func() error) bool {
	fl.SetOutput(stderr)
	if err := fl.Parse(args); err != nil {
		return false
	}
	if err := validate(); err != nil {
		fmt.Fprintf(stderr, "ecobpf %s: %v\n", fl.Name(), err)
		return false
	}
	return true
}

// runPower prints package power once per interval until -count readings (0 = forever).
func runPower(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("power", flag.ContinueOnError)
	var sf sourceFlags
	sf.register(fl)
	count := fl.Int("count", 0, "stop after this many readings (0 = run until interrupted)")
	if !parseFlags(fl, args, stderr, func() error {
		if *count < 0 {
			return errors.New("-count must be >= 0")
		}
		return sf.validate()
	}) {
		return 2
	}
	m, name, err := sf.meter()
	if err != nil {
		fmt.Fprintf(stderr, "ecobpf power: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "# source %s, interval %v, max %.0f W\n", name, sf.interval, sf.maxWatts)
	for i := 0; *count == 0 || i < *count; i++ {
		time.Sleep(sf.interval)
		r, err := m.Next()
		if errors.Is(err, rapl.ErrImplausible) {
			fmt.Fprintf(stderr, "warn: reading skipped: %v\n", err)
			continue
		}
		if err != nil {
			fmt.Fprintf(stderr, "ecobpf power: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "%s  %8.2f W\n", r.At.Format("15:04:05.000"), r.Watts)
	}
	return 0
}
