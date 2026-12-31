// Package scripts holds the repo's shell and Python tools; it has no Go code. This
// test runs their checks from `go test ./...`, so `make check` and CI cover them: the
// Python unit tests of the Victus runner's pass/fail checks, of the energy git blame, of the
// check for pull requests and of the demo's rehearsal, what the hardware report says about power
// limits, and a syntax check of every shell script.
package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// readScripts opens every script. `go test` repeats a passed test only when a file that
// the test itself opened has changed; it can't see what python3 or bash read.
func readScripts(t *testing.T) {
	t.Helper()
	files, _ := filepath.Glob("*.*")
	for _, f := range files {
		if _, err := os.ReadFile(f); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVictusCheckPy(t *testing.T) { runPython(t, "victus_check_test.py") }

func TestBlamePy(t *testing.T) { runPython(t, "blame_test.py") }

func TestPRCheckPy(t *testing.T) { runPython(t, "prcheck_test.py") }

func TestDemoPy(t *testing.T) { runPython(t, "demo_test.py") }

func runPython(t *testing.T, file string) {
	t.Helper()
	readScripts(t)
	py, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("ECOBPF_REQUIRE_PYTHON") != "" {
			t.Fatal("python3 not found and ECOBPF_REQUIRE_PYTHON is set")
		}
		t.Skip("python3 not found")
	}
	cmd := exec.Command(py, "-B", file)
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", file, err, out)
	}
}

// The report about what holds the CPU's watts down, with files as an i5-12450H could have them.
func TestDoctorLimits(t *testing.T) {
	readScripts(t)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not found")
	}
	sys := t.TempDir()
	for name, value := range map[string]string{
		"devices/system/cpu/cpufreq/policy0/scaling_cur_freq":             "1400000",
		"devices/system/cpu/cpufreq/policy0/scaling_max_freq":             "4400000",
		"devices/system/cpu/cpufreq/policy0/cpuinfo_max_freq":             "4400000",
		"devices/system/cpu/cpufreq/policy0/scaling_driver":               "intel_pstate",
		"devices/system/cpu/intel_pstate/no_turbo":                        "0",
		"devices/system/cpu/cpu0/thermal_throttle/package_throttle_count": "3",
		"devices/system/cpu/cpu1/thermal_throttle/package_throttle_count": "4",
		"class/powercap/intel-rapl-mmio:0/name":                           "package-0",
		"class/powercap/intel-rapl-mmio:0/enabled":                        "1",
		"class/powercap/intel-rapl-mmio:0/constraint_0_name":              "long_term",
		"class/powercap/intel-rapl-mmio:0/constraint_0_power_limit_uw":    "11000000",
		"class/powercap/intel-rapl-mmio:0/constraint_0_time_window_us":    "27983872",
		"class/powercap/intel-rapl-mmio:0/constraint_0_max_power_uw":      "45000000",
		"class/thermal/thermal_zone0/type":                                "x86_pkg_temp",
		"class/thermal/thermal_zone0/temp":                                "58000",
		"class/thermal/cooling_device0/type":                              "Processor",
		"class/thermal/cooling_device0/cur_state":                         "0",
		"class/power_supply/AC0/type":                                     "Mains",
		"class/power_supply/AC0/online":                                   "1",
	} {
		file := filepath.Join(sys, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(value+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(sh, "doctor.sh", "limits")
	cmd.Env = append(os.Environ(), "SYS="+sys)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{
		"cpu0: 1400000 - 4400000 4400000 intel_pstate - -\n",
		"no_turbo: 0\n",
		"power limit intel-rapl-mmio:0 (package-0) long_term: 11.00 W over 27.98 s, rated 45.00 W, enabled 1\n",
		"throttled (core): - times, - ms\nthrottled (package): 7 times, - ms\n",
		"temperature x86_pkg_temp: 58 °C\n",
		"power supply AC0: type=Mains online=1\n",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the report has no %q:\n%s", want, out)
		}
	}
	if strings.Contains(string(out), "cooling") {
		t.Errorf("a cooling device that does nothing is in the report:\n%s", out)
	}
}

func TestShellSyntax(t *testing.T) {
	readScripts(t)
	for _, s := range []struct{ shell, file string }{{"bash", "victus.sh"}, {"sh", "doctor.sh"}} {
		sh, err := exec.LookPath(s.shell)
		if err != nil {
			t.Logf("%s not found; %s not checked", s.shell, s.file)
			continue
		}
		if out, err := exec.Command(sh, "-n", s.file).CombinedOutput(); err != nil {
			t.Errorf("%s -n %s: %v\n%s", s.shell, s.file, err, out)
		}
	}
}
