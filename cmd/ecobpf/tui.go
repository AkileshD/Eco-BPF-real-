package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/tui"
)

// runTUI is `ecobpf tui`: the watts of a machine and its top functions, live in the
// terminal. It only reads the API, so it needs no root.
func runTUI(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("tui", flag.ContinueOnError)
	agent := fl.String("agent", agentURL, "the running agent's address")
	window := fl.Duration("window", api.DefaultWindow, "the list is the average over this much time")
	comm := fl.String("comm", "", "only the functions of programs with this name, such as caddy")
	if !parseFlags(fl, args, stderr, func() error {
		if *window <= 0 {
			return errors.New("-window must be above 0")
		}
		return nil
	}) {
		return 2
	}
	ascii, plain, err := tui.Looks(os.Getenv)
	if err != nil {
		return fail(stderr, "tui", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	url := strings.TrimSuffix(*agent, "/")
	o := tui.Options{Agent: url, Window: *window, Comm: *comm, ASCII: ascii, Plain: plain}
	if err := tui.Run(ctx, api.NewClient(url), o, func() (tui.Terminal, error) {
		out, _ := stdout.(*os.File)
		if out == nil {
			return nil, tui.ErrNoTerminal
		}
		s, err := tui.Open(os.Stdin, out)
		if err != nil {
			return nil, err // not s: a nil *Screen in an interface is not nil
		}
		return s, nil
	}); err != nil {
		return fail(stderr, "tui", err)
	}
	return 0
}
