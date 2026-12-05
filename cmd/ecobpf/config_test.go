package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/internal/calibrate"
)

// TestMain keeps every test away from the developer's own ~/.config/ecobpf (a real
// config.json there would change flag defaults).
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ecobpf-test-config-")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_CONFIG_HOME", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// writeConfig puts a config file at the default path that energyEnv's getenv sees.
func writeConfig(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(getenv("XDG_CONFIG_HOME"), "ecobpf", "config.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// M1: settings come from flags, then the config file, then defaults.
func TestConfigFile(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	writeConfig(t, `{"energy": {"idle-watts": 1.25, "n": 1}, "serve": {"keep": 7}}`)
	out, errOut, code := runEnergyCLI("-count", "1")
	if code != 0 || !strings.Contains(out, "idle 1.25 W (-idle-watts)") {
		t.Fatalf("config not applied: exit %d\n%s\n%s", code, out, errOut)
	}
	// The flag wins.
	out, _, _ = runEnergyCLI("-count", "1", "-idle-watts", "2")
	if !strings.Contains(out, "idle 2.00 W (-idle-watts)") {
		t.Errorf("flag lost to the config:\n%s", out)
	}
	// The serve section applies to serve, not to energy.
	r := startServe(t, "-idle-watts", "0")
	if code := r.finish(t); code != 0 || !strings.Contains(r.stdout.String(), "keep 7") {
		t.Errorf("serve keep from config: exit %d\n%s", code, r.stdout.String())
	}
}

func TestConfigErrors(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	missing := filepath.Join(t.TempDir(), "none.json")
	for _, tc := range []cliCase{
		{"explicit missing", []string{"energy", "-config", missing}, 2, "", "no such file"},
		{"config values still validated", []string{"power", "-config", writeConfig(t, `{"power": {"interval": "10s"}}`)}, 2, "", "outside"},
	} {
		t.Run(tc.name, func(t *testing.T) { checkCLI(t, tc) })
	}
	// The default file: an unknown key or command fails every command, with its name.
	writeConfig(t, `{"energy": {"intervall": "1s"}}`)
	checkCLI(t, cliCase{"typo key", []string{"energy"}, 2, "", `energy.intervall: "ecobpf energy" has no -intervall flag`})
	writeConfig(t, `{"sevre": {}}`)
	checkCLI(t, cliCase{"typo command", []string{"doctor"}, 2, "", `unknown command "sevre"`})
	os.Remove(writeConfig(t, `{}`))
	// No default file is fine.
	if _, errOut, code := runEnergyCLI("-count", "1", "-idle-watts", "0"); code != 0 {
		t.Errorf("no config: exit %d %s", code, errOut)
	}
}

// -calibration points the idle baseline at another file (config key "calibration").
func TestCalibrationFlag(t *testing.T) {
	energyEnv(t, &fakeSampler{batch: busyBatch()}, steps)
	p := filepath.Join(t.TempDir(), "victus.json")
	if err := calibrate.Save(p, calibrate.Calibration{Version: calibrate.SchemaVersion, Watts: 4}); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runEnergyCLI("-count", "1", "-calibration", p)
	if code != 0 || !strings.Contains(out, "idle 4.00 W ("+p+")") {
		t.Errorf("exit %d\n%s\n%s", code, out, errOut)
	}
	writeConfig(t, `{"energy": {"calibration": "`+p+`"}}`)
	if out, _, _ := runEnergyCLI("-count", "1"); !strings.Contains(out, "idle 4.00 W") {
		t.Errorf("calibration from config:\n%s", out)
	}
}
