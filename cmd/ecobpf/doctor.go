package main

import (
	"flag"
	"io"
	"os"
	"runtime"

	"github.com/AkileshD/Eco-BPF-real-/internal/doctor"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
)

// runDoctor prints the hardware/permission report. It always exits 0 when the
// report is printed: it describes the machine, it does not gate anything.
func runDoctor(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("doctor", flag.ContinueOnError)
	root := fl.String("root", "/", "filesystem root to inspect (tests point this at a fake tree)")
	if !parseFlags(fl, args, stderr, func() error { return nil }) {
		return 2
	}
	env := doctor.Env{
		GOOS:   runtime.GOOS,
		GOARCH: runtime.GOARCH,
		EUID:   os.Geteuid(),
		FS:     os.DirFS(*root),
	}
	if *root == "/" { // the probes ask the running kernel, so only for the real root
		env.Cycles, env.Load = sampler.ProbeCycles, sampler.ProbeLoad
	}
	doctor.Write(stdout, doctor.Run(env))
	return 0
}
