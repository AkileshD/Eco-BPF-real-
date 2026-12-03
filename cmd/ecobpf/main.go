// Command ecobpf estimates energy (joules) per native function on Linux.
//
// Every subcommand is a placeholder until its session in PLAN.md lands.
package main

import (
	"fmt"
	"io"
	"os"
)

// commands maps each subcommand to the PLAN.md session that implements it.
var commands = map[string]string{
	"power":     "S3",
	"calibrate": "S3",
	"doctor":    "S2",
	"top":       "S7",
	"energy":    "S9",
	"serve":     "S10",
}

// order fixes the order subcommands appear in the usage text.
var order = []string{"power", "calibrate", "top", "energy", "serve", "doctor"}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: ecobpf <command> [flags]")
	fmt.Fprintln(w, "\ncommands:")
	for _, name := range order {
		fmt.Fprintf(w, "  %-10s (not implemented yet, %s)\n", name, commands[name])
	}
}

// run executes one CLI invocation and returns the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch name := args[0]; name {
	case "-h", "--help", "help":
		usage(stdout)
		return 0
	default:
		session, ok := commands[name]
		if !ok {
			fmt.Fprintf(stderr, "ecobpf: unknown command %q\n\n", name)
			usage(stderr)
			return 2
		}
		fmt.Fprintf(stderr, "ecobpf %s: not implemented yet (planned in %s)\n", name, session)
		return 1
	}
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
