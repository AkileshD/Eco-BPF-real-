// Command ecobpf estimates energy (joules) per native function on Linux.
//
// Subcommands without a run function are placeholders until their PLAN.md session lands.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"syscall"

	"github.com/AkileshD/Eco-BPF-real-/internal/rapl"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
)

// command is one subcommand. A nil run means "not implemented yet".
type command struct {
	session string // PLAN.md session that implements it
	note    string // shown in the usage text when the command is only partly done
	run     func(args []string, stdout, stderr io.Writer) int
}

var commands = map[string]command{
	"power":     {session: "S3", run: runPower},
	"calibrate": {session: "S3", run: runCalibrate},
	"top":       {session: "S7", run: runTop},
	"energy":    {session: "S9", run: runEnergy},
	"serve":     {session: "S10", run: runServe},
	"tui":       {session: "S19", run: runTUI},
	"services":  {session: "S30", run: runServices},
	"requests":  {session: "S34", run: runRequests},
	"xray":      {session: "S35", run: runXray},
	"record":    {session: "S20", run: runRecord},
	"compare":   {session: "S20", run: runCompare},
	"history":   {session: "S28", run: runHistory},
	"odd":       {session: "S36", run: runOdd},
	"ghosts":    {session: "S22", run: runGhosts},
	"whatif":    {session: "S24", run: runWhatIf},
	"doctor":    {session: "S2", run: runDoctor},
	"install":   {session: "S17", run: runInstall},
	"uninstall": {session: "S17", run: runUninstall},
	"version":   {session: "M5", run: runVersion},
}

// summaries holds each command's one-line description for the usage texts. It is
// apart from commands so that flag parsing can read it without an initialization cycle.
var summaries = map[string]string{
	"power":     "package power from RAPL, one line per interval",
	"calibrate": "record the idle baseline: 30 s at rest, median watts",
	"top":       "functions ranked by their share of sampled CPU cycles (no energy)",
	"energy":    "estimated joules per function and process, one table per interval",
	"serve":     "JSON API (/api/v1) and the dashboard, by default on http://127.0.0.1:7070/",
	"tui":       "watts and top functions of a running agent, live in the terminal",
	"services":  "energy per container, pod and systemd service, from a running agent",
	"requests":  "energy per site and page of Go web servers, such as Caddy, from an agent with -requests",
	"xray":      "when a page uses its energy: before its answer or after it, from an agent with -xray",
	"record":    "save the next 20 s of a running agent, or a time in the past, to a file for compare",
	"compare":   "what changed between two recorded runs: a list, and flamegraphs with -svg",
	"history":   "past spikes: the minutes that used the most power, and what was behind each",
	"odd":       "new programs that use a lot of energy, such as a hidden miner",
	"ghosts":    "energy a server uses outside its requests, and its background work that may be waste",
	"whatif":    "predict the energy saved if one or more functions got cheaper",
	"doctor":    "check this machine: kernel, BTF, PMU, RAPL, permissions",
	"install":   "set the agent up as a systemd service: starts now and at every boot",
	"uninstall": "stop the service and remove everything install put on the machine",
	"version":   "print the build: git commit, commit time, Go version",
}

// arguments names what a command needs besides flags. "..." means all of them, once or more often.
var arguments = map[string]string{"xray": "PAGE", "record": "FILE", "compare": "BEFORE AFTER", "whatif": "FUNCTION PERCENT ..."}

// order fixes the order subcommands appear in the usage text.
var order = []string{"power", "calibrate", "top", "energy", "serve", "tui", "services", "requests", "xray", "record", "compare", "history", "odd", "ghosts", "whatif", "doctor", "install", "uninstall", "version"}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: ecobpf <command> [flags]")
	fmt.Fprintln(w, "\nEstimates joules per native function: eBPF samples stacks on CPU cycles and")
	fmt.Fprintln(w, "RAPL package energy is split by each stack's share of the cycles.")
	fmt.Fprintln(w, "\ncommands:")
	for _, name := range order {
		c := commands[name]
		desc := summaries[name]
		switch {
		case c.run == nil:
			desc = fmt.Sprintf("(not implemented yet, %s)", c.session)
		case c.note != "":
			desc += " (" + c.note + ")"
		}
		fmt.Fprintf(w, "  %-10s %s\n", name, desc)
	}
	fmt.Fprintln(w, "\nRun 'ecobpf <command> -h' for its flags. Start with 'sudo ecobpf doctor'.")
	fmt.Fprintln(w, "No eBPF or RAPL here (a Mac, a VM)? 'ecobpf serve -mock-watts 15' runs the")
	fmt.Fprintln(w, "dashboard on mock energy and a made-up workload.")
}

// geteuid says who runs this program. Tests replace it.
var geteuid = os.Geteuid

// hint returns advice for the errors a new user meets first, or "".
func hint(cmd string, err error) string {
	switch {
	case errors.Is(err, rapl.ErrUnsupported), errors.Is(err, rapl.ErrNoPackage):
		return "this machine has no RAPL; add -mock-watts 15 to try it on a mock source"
	case errors.Is(err, sampler.ErrUnsupported) && cmd == "top":
		return "top needs the eBPF sampler; here, try 'ecobpf energy -mock-watts 15' (made-up workload)"
	case errors.Is(err, sampler.ErrUnsupported):
		return "add -mock-watts 15 to try it on mock energy and a made-up workload"
	case errors.Is(err, os.ErrPermission) && geteuid() == 0:
		return "'ecobpf doctor' shows what works on this machine"
	case errors.Is(err, os.ErrPermission):
		return "run it as root (sudo); 'sudo ecobpf doctor' shows what is missing"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "no agent answers there; is it running? Start it with 'sudo ecobpf serve', or name another with -agent"
	case errors.Is(err, syscall.EADDRINUSE):
		return "the port is taken (another 'ecobpf serve'?); pick another with -addr 127.0.0.1:7071"
	}
	return ""
}

// fail prints "ecobpf <cmd>: <err>", plus a hint line for well-known errors, and
// returns exit code 1.
func fail(stderr io.Writer, cmd string, err error) int {
	fmt.Fprintf(stderr, "ecobpf %s: %v\n", cmd, err)
	if h := hint(cmd, err); h != "" {
		fmt.Fprintf(stderr, "  hint: %s\n", h)
	}
	return 1
}

// runVersion prints the build: the git commit and its time as go build stamped them
// (in a git checkout; "unknown" otherwise), "-dirty" for uncommitted changes, and the
// Go version and platform. Victus results name the build with it.
func runVersion(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintln(stderr, "usage: ecobpf version")
		return 2
	}
	fmt.Fprintln(stdout, versionLine())
	return 0
}

func versionLine() string {
	rev, when, dirty := "unknown", "", ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
				if len(rev) > 12 {
					rev = rev[:12]
				}
			case "vcs.time":
				when = " " + s.Value
			case "vcs.modified":
				if s.Value == "true" {
					dirty = "-dirty"
				}
			}
		}
	}
	return fmt.Sprintf("ecobpf %s%s%s %s %s/%s", rev, dirty, when, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

// run executes one CLI invocation and returns the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	name := args[0]
	switch name {
	case "-h", "--help", "help":
		usage(stdout)
		return 0
	case "-version", "--version":
		name = "version"
	}
	cmd, ok := commands[name]
	if !ok {
		fmt.Fprintf(stderr, "ecobpf: unknown command %q\n\n", name)
		usage(stderr)
		return 2
	}
	if cmd.run == nil {
		fmt.Fprintf(stderr, "ecobpf %s: not implemented yet (planned in %s)\n", name, cmd.session)
		return 1
	}
	return cmd.run(args[1:], stdout, stderr)
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
