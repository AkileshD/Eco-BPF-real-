package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/config"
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
	if !(s.maxWatts > 0) { // so that NaN is wrong, too
		return errors.New("-max-watts must be > 0")
	}
	if !(s.mockWatts >= 0 && s.mockWatts <= 1e6) {
		return errors.New("-mock-watts must be between 0 and a million")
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

// parseFlags parses args, fills the flags not given there from the config file (see
// internal/config; -config FILE, default ~/.config/ecobpf/config.json when it exists),
// then runs validate. Errors go to stderr; false means exit 2.
func parseFlags(fl *flag.FlagSet, args []string, stderr io.Writer, validate func() error) bool {
	fl.SetOutput(stderr)
	fl.Usage = func() {
		fmt.Fprintf(fl.Output(), "usage: ecobpf %s\n%s\n\nflags:\n", strings.TrimSpace(fl.Name()+" [flags] "+arguments[fl.Name()]), summaries[fl.Name()])
		fl.PrintDefaults()
	}
	cfg := fl.String(config.FlagName, "", "config file, JSON with one section per command; flags given here win\n"+
		"(default $XDG_CONFIG_HOME or ~/.config, then ecobpf/config.json, if it exists)")
	if err := fl.Parse(args); err != nil {
		return false
	}
	if want := arguments[fl.Name()]; want != "" {
		once, often := strings.CutSuffix(want, " ...")
		if n := len(strings.Fields(once)); fl.NArg() != n && !(often && fl.NArg() > 0 && fl.NArg()%n == 0) {
			fmt.Fprintf(stderr, "ecobpf %s: want %s, after any flags\n", fl.Name(), want)
			return false
		}
	}
	if err := applyConfig(fl, *cfg); err != nil {
		fmt.Fprintf(stderr, "ecobpf %s: %v\n", fl.Name(), err)
		return false
	}
	if err := validate(); err != nil {
		fmt.Fprintf(stderr, "ecobpf %s: %v\n", fl.Name(), err)
		return false
	}
	return true
}

// applyConfig loads the config file and applies fl's section. An explicit path must
// exist; the default one is optional.
func applyConfig(fl *flag.FlagSet, path string) error {
	explicit := path != ""
	if !explicit {
		p, err := config.DefaultPath(getenv)
		if err != nil {
			return nil // no HOME: no default config
		}
		path = p
	}
	f, err := config.Load(path, order)
	if !explicit && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Apply(fl)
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
		return fail(stderr, "power", err)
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
