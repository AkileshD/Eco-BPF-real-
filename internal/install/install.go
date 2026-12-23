// Package install sets the agent up as a systemd service, and removes it again (S17).
//
// It writes four files and nothing else: the unit that tells systemd what to start, the
// program, its settings and the idle baseline. The unit goes in first and out last, so
// a run that stopped half way can be finished by running the command again.
package install

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/AkileshD/Eco-BPF-real-/internal/config"
)

// The files of an installed agent.
const (
	Unit        = "/etc/systemd/system/ecobpf.service"
	Program     = "/usr/local/bin/ecobpf"
	Config      = "/etc/ecobpf/config.json"
	Calibration = "/etc/ecobpf/calibration.json"
)

// History is the folder systemd makes for the service, the only one it can write to.
const History = "/var/lib/ecobpf"

// Service is the unit's name for systemctl.
const Service = "ecobpf.service"

//go:embed ecobpf.service
var unit []byte

// Host is the machine to work on.
type Host struct {
	Root      string                     // goes in front of every path; "" except in tests
	Systemctl func(args ...string) error // runs systemctl
}

// Path is where file is on this host.
func (h Host) Path(file string) string { return filepath.Join(h.Root, file) }

// Installed reports whether the agent was installed here and not removed.
func (h Host) Installed() bool {
	_, err := os.Stat(h.Path(Unit))
	return err == nil
}

// Install copies program into place, saves settings (flags of `ecobpf serve`) in the
// config file and starts the service, now and at every boot. Where the agent is already
// installed, this updates it: settings not named here stay as they are.
func (h Host) Install(program string, settings map[string]string) error {
	if err := replace(h.Path(Unit), unit, 0o644); err != nil {
		return err
	}
	if !sameFile(program, h.Path(Program)) {
		data, err := os.ReadFile(program)
		if err != nil {
			return err
		}
		if err := replace(h.Path(Program), data, 0o755); err != nil {
			return err
		}
	}
	old, err := os.ReadFile(h.Path(Config))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	merged, err := config.Merge(old, "serve", settings)
	if err != nil {
		return fmt.Errorf("%s: %w", Config, err)
	}
	if err := replace(h.Path(Config), merged, 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--quiet", Service}, {"restart", Service}} {
		if err := h.Systemctl(args...); err != nil {
			return err
		}
	}
	return nil
}

// Uninstall stops the service and removes the files that Install, the calibration and
// the history wrote. It returns their names. Other files in the two folders are not touched.
func (h Host) Uninstall() (removed []string, err error) {
	if err := h.Systemctl("disable", "--quiet", "--now", Service); err != nil {
		return nil, err
	}
	h.Systemctl("reset-failed", Service) // forget a failed start; an error only says there was none
	for _, f := range []string{Program, Config, Calibration, Unit} {
		err := os.Remove(h.Path(f))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return removed, err
		}
		removed = append(removed, f)
	}
	os.Remove(h.Path(filepath.Dir(Config)))    // a folder goes only when it is empty
	os.Remove(h.Path(History + "/unfinished")) // left when the agent is killed while it writes
	saved, _ := filepath.Glob(h.Path(History + "/*.json.gz"))
	for _, f := range saved {
		if err := os.Remove(f); err != nil {
			return removed, err
		}
	}
	if os.Remove(h.Path(History)) == nil {
		removed = append(removed, fmt.Sprintf("%s (%d files)", History, len(saved)))
	}
	return removed, h.Systemctl("daemon-reload")
}

// replace writes a file next to path and renames it into place. A half-written file is
// never seen, and a program that is running can be replaced.
func replace(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil { // WriteFile's mode is cut by the umask
		return err
	}
	return os.Rename(tmp, path)
}

func sameFile(a, b string) bool {
	x, errA := os.Stat(a)
	y, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(x, y)
}
