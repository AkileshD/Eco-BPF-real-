// Command ecobpf estimates energy (joules) per native function on Linux.
//
// Subcommands without a run function are placeholders until their PLAN.md session lands.
package main

import (
	"fmt"
	"io"
	"os"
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
	"top":       {session: "S7", note: "only -raw so far; full view in S7", run: runTop},
	"energy":    {session: "S9"},
	"serve":     {session: "S10"},
	"doctor":    {session: "S2", run: runDoctor},
}

// order fixes the order subcommands appear in the usage text.
var order = []string{"power", "calibrate", "top", "energy", "serve", "doctor"}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: ecobpf <command> [flags]")
	fmt.Fprintln(w, "\ncommands:")
	for _, name := range order {
		c := commands[name]
		switch {
		case c.run != nil && c.note != "":
			fmt.Fprintf(w, "  %-10s (%s)\n", name, c.note)
		case c.run != nil:
			fmt.Fprintf(w, "  %s\n", name)
		default:
			fmt.Fprintf(w, "  %-10s (not implemented yet, %s)\n", name, c.session)
		}
	}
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
