package main

import (
	"flag"
	"io"
	"os"
	"runtime"

	"github.com/AkileshD/Eco-BPF-real-/internal/doctor"
)

// runDoctor prints the hardware/permission report. It always exits 0 when the
// report is printed: it describes the machine, it does not gate anything.
func runDoctor(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fl.SetOutput(stderr)
	root := fl.String("root", "/", "filesystem root to inspect (tests point this at a fake tree)")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	doctor.Write(stdout, doctor.Run(doctor.Env{
		GOOS:   runtime.GOOS,
		GOARCH: runtime.GOARCH,
		EUID:   os.Geteuid(),
		FS:     os.DirFS(*root),
	}))
	return 0
}
