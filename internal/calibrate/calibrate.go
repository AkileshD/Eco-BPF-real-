// Package calibrate measures the idle power baseline (median watts over a quiet period)
// and stores it as JSON for the attribution engine (P_idle in E_active = E_pkg − P_idle·Δt).
package calibrate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/rapl"
)

// SchemaVersion is the version of the calibration.json layout.
const SchemaVersion = 1

// Calibration is the content of calibration.json.
type Calibration struct {
	Version    int       `json:"version"`
	Watts      float64   `json:"watts"`    // idle package power: the median, or with calibrate -recorded that of the quietest minute
	Samples    int       `json:"samples"`  // the readings, or minutes, that it was taken from
	Rejected   int       `json:"rejected"` // intervals dropped as implausible
	IntervalMS int64     `json:"interval_ms"`
	Timestamp  time.Time `json:"timestamp"`
	Source     string    `json:"source"` // EnergySource name, e.g. package-0
	CPUModel   string    `json:"cpu_model"`
	Kernel     string    `json:"kernel"`
}

// ErrNoSamples means every interval failed the plausibility check.
var ErrNoSamples = errors.New("calibrate: no plausible samples")

// Measure takes n readings from m, calling sleep(interval) before each one. Intervals
// that fail rapl.CheckPlausible are counted as rejected and skipped; any other error
// stops the run. It returns the plausible watt values in order.
func Measure(m *rapl.Meter, sleep func(time.Duration), n int, interval time.Duration) (watts []float64, rejected int, err error) {
	for i := 0; i < n; i++ {
		sleep(interval)
		r, err := m.Next()
		if errors.Is(err, rapl.ErrImplausible) {
			rejected++
			continue
		}
		if err != nil {
			return watts, rejected, err
		}
		watts = append(watts, r.Watts)
	}
	if len(watts) == 0 {
		return nil, rejected, ErrNoSamples
	}
	return watts, rejected, nil
}

// Median returns the median of xs (mean of the two middle values for even lengths).
// It does not modify xs. The median of no values is 0.
func Median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	mid := len(s) / 2
	if len(s)%2 == 1 {
		return s[mid]
	}
	return (s[mid-1] + s[mid]) / 2
}

// HostInfo reads the CPU model and kernel release from fsys (rooted at "/").
// Missing values are "unknown", so this works on any OS.
func HostInfo(fsys fs.FS) (cpuModel, kernel string) {
	cpuModel, kernel = "unknown", "unknown"
	if b, err := fs.ReadFile(fsys, "proc/sys/kernel/osrelease"); err == nil {
		if s := strings.TrimSpace(string(b)); s != "" {
			kernel = s
		}
	}
	if b, err := fs.ReadFile(fsys, "proc/cpuinfo"); err == nil {
		sc := bufio.NewScanner(bytes.NewReader(b))
		for sc.Scan() {
			k, v, ok := strings.Cut(sc.Text(), ":")
			if ok && strings.TrimSpace(k) == "model name" {
				cpuModel = strings.TrimSpace(v)
				break
			}
		}
	}
	return cpuModel, kernel
}

// DefaultPath is $XDG_CONFIG_HOME/ecobpf/calibration.json, or
// $HOME/.config/ecobpf/calibration.json when XDG_CONFIG_HOME is unset.
// Under sudo, HOME is usually root's, which is also where the agent (running as root)
// looks for it.
func DefaultPath(getenv func(string) string) (string, error) {
	dir := getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home := getenv("HOME")
		if home == "" {
			return "", errors.New("calibrate: neither XDG_CONFIG_HOME nor HOME is set; pass -out")
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "ecobpf", "calibration.json"), nil
}

// Save writes c as indented JSON to path, creating the directory. It writes a temp file
// and renames it, so a crash never leaves a half-written calibration.
func Save(path string, c Calibration) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Load reads a calibration written by Save and checks its version and watts.
func Load(path string) (Calibration, error) {
	var c Calibration
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("calibrate: %s: %w", path, err)
	}
	if c.Version != SchemaVersion {
		return c, fmt.Errorf("calibrate: %s: version %d, want %d (re-run ecobpf calibrate)", path, c.Version, SchemaVersion)
	}
	if c.Watts < 0 {
		return c, fmt.Errorf("calibrate: %s: negative watts %v", path, c.Watts)
	}
	return c, nil
}
