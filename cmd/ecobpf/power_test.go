package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/internal/calibrate"
)

type cliCase struct {
	name     string
	args     []string
	wantCode int
	wantOut  string // substring expected in stdout
	wantErr  string // substring expected in stderr
}

func TestPowerAndCalibrateCLI(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "calibration.json")
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []cliCase{
		{"power mock", []string{"power", "-mock-watts", "10", "-interval", "100ms", "-count", "2"}, 0, "source mock", ""},
		{"power interval too short", []string{"power", "-interval", "10ms"}, 2, "", "outside"},
		{"power interval too long", []string{"power", "-interval", "6s"}, 2, "", "outside"},
		{"power bad count", []string{"power", "-count", "-1"}, 2, "", "-count"},
		{"power bad max watts", []string{"power", "-max-watts", "0"}, 2, "", "-max-watts"},
		{"power bad mock watts", []string{"power", "-mock-watts", "-1"}, 2, "", "-mock-watts"},
		{"power bad flag", []string{"power", "-nope"}, 2, "", "not defined"},
		{"power implausible", []string{"power", "-mock-watts", "50", "-max-watts", "1", "-interval", "100ms", "-count", "1"}, 0, "", "reading skipped"},
		{"calibrate mock", []string{"calibrate", "-mock-watts", "3", "-duration", "300ms", "-interval", "100ms", "-out", out}, 0, `"watts"`, "wrote"},
		{"calibrate duration < interval", []string{"calibrate", "-duration", "100ms", "-interval", "1s"}, 2, "", "-duration"},
		{"calibrate bad interval", []string{"calibrate", "-interval", "1ms"}, 2, "", "outside"},
		{"calibrate all rejected", []string{"calibrate", "-mock-watts", "50", "-max-watts", "1", "-duration", "200ms", "-interval", "100ms", "-out", out}, 1, "", "no plausible samples"},
		{"calibrate unwritable out", []string{"calibrate", "-mock-watts", "3", "-duration", "100ms", "-interval", "100ms", "-out", filepath.Join(blocker, "c.json")}, 1, "", "ecobpf calibrate"},
	}
	if runtime.GOOS != "linux" {
		tests = append(tests,
			cliCase{"power without RAPL", []string{"power", "-count", "1"}, 1, "", "no RAPL"},
			cliCase{"calibrate without RAPL", []string{"calibrate", "-out", out}, 1, "", "no RAPL"},
		)
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if got := run(tc.args, &stdout, &stderr); got != tc.wantCode {
				t.Errorf("exit code = %d, want %d (stderr %q)", got, tc.wantCode, stderr.String())
			}
			if !strings.Contains(stdout.String(), tc.wantOut) {
				t.Errorf("stdout %q does not contain %q", stdout.String(), tc.wantOut)
			}
			if !strings.Contains(stderr.String(), tc.wantErr) {
				t.Errorf("stderr %q does not contain %q", stderr.String(), tc.wantErr)
			}
		})
	}

	// The successful calibrate run wrote a loadable file with about 3 W.
	c, err := calibrate.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	if c.Watts < 2.5 || c.Watts > 3.5 || c.Samples != 3 || c.Source != "mock" {
		t.Errorf("calibration = %+v", c)
	}
	b, _ := json.Marshal(c)
	for _, key := range []string{"watts", "samples", "timestamp", "cpu_model", "kernel"} {
		if !strings.Contains(string(b), `"`+key+`"`) {
			t.Errorf("calibration JSON has no %q: %s", key, b)
		}
	}
}
