// Package doctor reports whether this machine can run EcoBPF: OS, kernel, RAPL,
// privileges, perf_event_paranoid, BTF and CPU vendor.
//
// All file access goes through an fs.FS rooted at "/", so tests use a fake tree.
package doctor

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"

	"github.com/AkileshD/Eco-BPF-real-/internal/rapl"
)

// Status is the outcome of one check.
type Status string

const (
	OK      Status = "OK"
	Warn    Status = "WARN"
	Missing Status = "MISSING"
)

// Check is one line of the report.
type Check struct {
	Name   string
	Status Status
	Detail string
}

// Env is everything the checks read. Production uses os.DirFS("/") and the real
// GOOS/GOARCH/EUID; tests pass a fake tree.
type Env struct {
	GOOS, GOARCH string
	EUID         int
	FS           fs.FS // the filesystem root; paths below have no leading slash
}

// Minimum kernel for CO-RE, BTF and the features we rely on.
const minMajor, minMinor = 5, 15

// Paths relative to the filesystem root.
const (
	pathOSRelease = "proc/sys/kernel/osrelease"
	pathParanoid  = "proc/sys/kernel/perf_event_paranoid"
	pathBTF       = "sys/kernel/btf/vmlinux"
	pathCPUInfo   = "proc/cpuinfo"
)

// Run performs all checks in a fixed order.
func Run(env Env) []Check {
	checks := []Check{platform(env)}
	if env.GOOS != "linux" {
		const why = "(not Linux)"
		return append(checks,
			Check{"kernel", Missing, why},
			Check{"rapl", Missing, "no RAPL " + why},
			root(env),
			Check{"perf_event_paranoid", Missing, why},
			Check{"btf", Missing, why},
			Check{"cpu vendor", Missing, why},
		)
	}
	return append(checks, kernel(env), raplCheck(env), root(env), paranoid(env), btf(env), vendor(env))
}

// Write prints the checks as aligned lines.
func Write(w io.Writer, checks []Check) {
	for _, c := range checks {
		fmt.Fprintf(w, "%-8s %-20s %s\n", c.Status, c.Name, c.Detail)
	}
}

func platform(env Env) Check {
	osArch := env.GOOS + "/" + env.GOARCH
	if env.GOOS != "linux" {
		return Check{"platform", Warn, osArch + ": dev mode only, eBPF and RAPL need Linux"}
	}
	return Check{"platform", OK, osArch}
}

func kernel(env Env) Check {
	b, err := fs.ReadFile(env.FS, pathOSRelease)
	if err != nil {
		return Check{"kernel", Missing, "cannot read /" + pathOSRelease}
	}
	release := strings.TrimSpace(string(b))
	var major, minor int
	if _, err := fmt.Sscanf(release, "%d.%d", &major, &minor); err != nil {
		return Check{"kernel", Warn, release + " (unparsable version)"}
	}
	if major < minMajor || (major == minMajor && minor < minMinor) {
		return Check{"kernel", Warn, fmt.Sprintf("%s (need %d.%d+)", release, minMajor, minMinor)}
	}
	return Check{"kernel", OK, release}
}

// raplCheck uses the same zone discovery as the energy source (rapl.NewSysfs), so
// doctor reports exactly what `power`, `energy` and `serve` will find.
func raplCheck(env Env) Check {
	src, err := rapl.NewSysfs(env.FS)
	switch {
	case err == nil:
		return Check{"rapl", OK, fmt.Sprintf("%s readable (%s), max range %d uJ",
			src.Name(), "/"+strings.Join(src.Dirs(), ", /"), src.MaxRangeUJ())}
	case errors.Is(err, rapl.ErrNoPackage):
		return Check{"rapl", Missing, "no package-N zone under /" + rapl.PowercapDir}
	case errors.Is(err, fs.ErrPermission):
		return Check{"rapl", Warn, "package zone exists but energy_uj is not readable (run as root)"}
	default:
		return Check{"rapl", Warn, err.Error()}
	}
}

func root(env Env) Check {
	if env.EUID == 0 {
		return Check{"root", OK, "running as root"}
	}
	return Check{"root", Warn, fmt.Sprintf("euid %d; the agent needs root (sudo)", env.EUID)}
}

func paranoid(env Env) Check {
	b, err := fs.ReadFile(env.FS, pathParanoid)
	if err != nil {
		return Check{"perf_event_paranoid", Missing, "cannot read /" + pathParanoid}
	}
	s := strings.TrimSpace(string(b))
	v, err := strconv.Atoi(s)
	switch {
	case err != nil:
		return Check{"perf_event_paranoid", Warn, s + " (unparsable)"}
	case v <= 1:
		return Check{"perf_event_paranoid", OK, s}
	case env.EUID == 0:
		return Check{"perf_event_paranoid", OK, s + " (root bypasses it)"}
	default:
		return Check{"perf_event_paranoid", Warn, s + " (>1 blocks non-root sampling; run as root)"}
	}
}

func btf(env Env) Check {
	if _, err := fs.Stat(env.FS, pathBTF); err != nil {
		return Check{"btf", Missing, "no /" + pathBTF + " (CO-RE needs kernel BTF)"}
	}
	return Check{"btf", OK, "/" + pathBTF}
}

func vendor(env Env) Check {
	b, err := fs.ReadFile(env.FS, pathCPUInfo)
	if err != nil {
		return Check{"cpu vendor", Missing, "cannot read /" + pathCPUInfo}
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		key, val, ok := strings.Cut(sc.Text(), ":")
		if !ok || strings.TrimSpace(key) != "vendor_id" {
			continue
		}
		switch v := strings.TrimSpace(val); v {
		case "GenuineIntel":
			return Check{"cpu vendor", OK, v}
		case "AuthenticAMD":
			return Check{"cpu vendor", Warn, v + " (AMD RAPL is coarser; weaker accuracy claims)"}
		default:
			return Check{"cpu vendor", Warn, v + " (untested vendor)"}
		}
	}
	return Check{"cpu vendor", Missing, "no vendor_id in /" + pathCPUInfo}
}
