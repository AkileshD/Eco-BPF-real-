// Package doctor reports whether this machine can run EcoBPF: OS, kernel, RAPL,
// privileges, perf_event_paranoid, BTF, CPU vendor, hardware PMU, kernel symbol
// visibility, and whether the agent's eBPF programs and the CPU-cycles event really open.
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
	// Cycles opens (and closes) a CPU-cycles sampling event on every online CPU, as
	// the sampler does (sampler.ProbeCycles). nil = not checked.
	Cycles func() error
	// Load loads the agent's eBPF programs and throws them away again (sampler.ProbeLoad),
	// with or without those behind -requests and -xray. nil = not checked.
	Load func(requests bool) error
}

// The oldest kernel that everything has run on. An older one can do, too: RHEL 8 calls its kernel
// 4.18, but it has the eBPF of newer ones. So the check "ebpf" has the last word.
const minMajor, minMinor = 5, 10

// Paths relative to the filesystem root.
const (
	pathOSRelease = "proc/sys/kernel/osrelease"
	pathParanoid  = "proc/sys/kernel/perf_event_paranoid"
	pathBTF       = "sys/kernel/btf/vmlinux"
	pathCPUInfo   = "proc/cpuinfo"
	pathPMUs      = "sys/bus/event_source/devices"
	pathMaxRate   = "proc/sys/kernel/perf_event_max_sample_rate"
	pathKptr      = "proc/sys/kernel/kptr_restrict"
	pathKallsyms  = "proc/kallsyms"
)

// kallsymsScanLines bounds how far kallsyms checks for its first text symbol (it comes
// after a few per-CPU symbols that sit at address 0 even when addresses are visible).
const kallsymsScanLines = 10000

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
			Check{"ebpf", Missing, why},
			Check{"cpu vendor", Missing, why},
			Check{"pmu", Missing, why},
			Check{"cycles", Missing, why},
			Check{"kallsyms", Missing, why},
			Check{"cgroups", Missing, why},
		)
	}
	programs := ebpf(env)
	return append(checks, kernel(env, programs.Status == OK), raplCheck(env), root(env), paranoid(env), btf(env), programs,
		vendor(env), pmu(env), cycles(env), kallsyms(env), cgroups(env))
}

// Write prints the checks as aligned lines.
func Write(w io.Writer, checks []Check) {
	for _, c := range checks {
		fmt.Fprintf(w, "%-8s %-20s %s\n", c.Status, c.Name, c.Detail)
	}
	fmt.Fprintln(w, Summary(checks))
}

// Summary is the report's last line: what the checks add up to. It starts with
// "summary:", not a status, so parsers of the check lines skip it.
func Summary(checks []Check) string {
	missing, warn := 0, 0
	for _, c := range checks {
		switch {
		case c.Name == "platform" && c.Status != OK:
			return "summary: not Linux, so no eBPF or RAPL here; 'ecobpf serve -mock-watts 15' shows the dashboard on mock data"
		case c.Status == Missing:
			missing++
		case c.Status == Warn:
			warn++
		}
	}
	switch {
	case missing > 0:
		return fmt.Sprintf("summary: %d missing, %d %s; fix the MISSING lines first", missing, warn, plural(warn, "warning"))
	case warn > 0:
		return fmt.Sprintf("summary: no checks missing, %d %s; read the WARN lines", warn, plural(warn, "warning"))
	}
	return fmt.Sprintf("summary: all %d checks OK", len(checks))
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

func platform(env Env) Check {
	osArch := env.GOOS + "/" + env.GOARCH
	if env.GOOS != "linux" {
		return Check{"platform", Warn, osArch + ": dev mode only, eBPF and RAPL need Linux"}
	}
	return Check{"platform", OK, osArch}
}

// kernel reads the version. One that is known to work is fine, whatever its number.
func kernel(env Env, works bool) Check {
	b, err := fs.ReadFile(env.FS, pathOSRelease)
	if err != nil {
		return Check{"kernel", Missing, "cannot read /" + pathOSRelease}
	}
	release := strings.TrimSpace(string(b))
	var major, minor int
	if _, err := fmt.Sscanf(release, "%d.%d", &major, &minor); err != nil {
		return Check{"kernel", Warn, release + " (unparsable version)"}
	}
	if !works && (major < minMajor || major == minMajor && minor < minMinor) {
		return Check{"kernel", Warn, fmt.Sprintf("%s (older than %d.%d: see ebpf)", release, minMajor, minMinor)}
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

// ebpf tries what the agent does first: the kernel checks its programs and may refuse them.
func ebpf(env Env) Check {
	if env.Load == nil {
		return Check{"ebpf", Warn, "not checked"}
	}
	err := env.Load(false)
	switch {
	case errors.Is(err, fs.ErrPermission) && env.EUID != 0:
		return Check{"ebpf", Warn, "not allowed to load eBPF programs (run as root)"}
	case err != nil:
		return Check{"ebpf", Missing, "this kernel does not take the agent's program: " + err.Error()}
	}
	if err := env.Load(true); err != nil {
		return Check{"ebpf", Warn, "the agent runs, but without -requests and -xray, which this kernel is too old for: " + err.Error()}
	}
	return Check{"ebpf", OK, "this kernel takes the agent's programs, also those for -requests and -xray"}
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

// pmu reports the hardware PMUs perf can sample on: "cpu" on most machines,
// "cpu_core" + "cpu_atom" on hybrid Intel CPUs (P- and E-cores), none in most VMs.
// On a hybrid CPU a P-core cycle and an E-core cycle cost different energy, which
// cycle-share attribution does not model: a caveat for accuracy claims, like AMD.
func pmu(env Env) Check {
	has := func(name string) bool {
		_, err := fs.Stat(env.FS, pathPMUs+"/"+name)
		return err == nil
	}
	rate := ""
	if b, err := fs.ReadFile(env.FS, pathMaxRate); err == nil {
		rate = ", max sample rate " + strings.TrimSpace(string(b)) + " Hz"
	}
	switch {
	case has("cpu_core") && has("cpu_atom"):
		return Check{"pmu", Warn, "hybrid CPU (cpu_core + cpu_atom): P- and E-core cycles cost different energy, cycle shares mix them" + rate}
	case has("cpu"):
		return Check{"pmu", OK, "cpu" + rate}
	case has("cpu_core"):
		return Check{"pmu", OK, "cpu_core" + rate}
	default:
		return Check{"pmu", Warn, "no hardware PMU under /" + pathPMUs + " (a VM?): -event auto falls back to cpu-clock" + rate}
	}
}

// cycles reports whether a CPU-cycles sampling event opens on every online CPU. When
// it does not, `-event auto` falls back to cpu-clock (locked decision 2).
func cycles(env Env) Check {
	if env.Cycles == nil {
		return Check{"cycles", Warn, "not checked"}
	}
	err := env.Cycles()
	switch {
	case err == nil:
		return Check{"cycles", OK, "the CPU cycles event opens on every online CPU"}
	case errors.Is(err, fs.ErrPermission):
		return Check{"cycles", Warn, "not allowed to open the cycles event (run as root): " + err.Error()}
	default:
		return Check{"cycles", Warn, err.Error() + " (-event auto would fall back to cpu-clock)"}
	}
}

// kallsyms reports whether kernel addresses are visible to this user. Without them
// kernel frames still count (as [kernel]) but get no names (top -kernel-detail).
// Hidden addresses read as zeros; the first text symbol (t/T) decides.
func kallsyms(env Env) Check {
	kptr := ""
	if b, err := fs.ReadFile(env.FS, pathKptr); err == nil {
		kptr = "kptr_restrict " + strings.TrimSpace(string(b)) + ", "
	}
	f, err := env.FS.Open(pathKallsyms)
	if err != nil {
		return Check{"kallsyms", Missing, "cannot read /" + pathKallsyms}
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for n := 0; n < kallsymsScanLines && sc.Scan(); n++ {
		fields := strings.Fields(sc.Text())
		if len(fields) < 3 || (fields[1] != "t" && fields[1] != "T") {
			continue
		}
		addr, err := strconv.ParseUint(fields[0], 16, 64)
		switch {
		case err != nil:
			return Check{"kallsyms", Warn, fmt.Sprintf("unparsable line %q", sc.Text())}
		case addr == 0:
			return Check{"kallsyms", Warn, fmt.Sprintf("kernel addresses hidden (%seuid %d): kernel frames get no names; run as root", kptr, env.EUID)}
		default:
			return Check{"kallsyms", OK, kptr + "kernel addresses visible"}
		}
	}
	return Check{"kallsyms", Warn, "no text symbol in the first lines of /" + pathKallsyms}
}

// cgroups reports whether services and containers can have names. They are found by the number
// of their cgroup (internal/service), and only version 2 tells the sampler that number.
func cgroups(env Env) Check {
	for _, dir := range []string{"sys/fs/cgroup", "sys/fs/cgroup/unified"} {
		if _, err := fs.Stat(env.FS, dir+"/cgroup.controllers"); err == nil {
			return Check{"cgroups", OK, "version 2 in /" + dir}
		}
	}
	return Check{"cgroups", Warn, "no version 2 in /sys/fs/cgroup, so services and containers have no names here"}
}
