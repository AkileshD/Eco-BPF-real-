package main

import (
	"context"
	"errors"
	"flag"
	"strings"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/compare"
)

// source is where ghosts and whatif read their numbers: a running agent, or a recorded
// file. Neither needs root.
type source struct {
	agent, file string
	window      time.Duration
}

func (s *source) flags(fl *flag.FlagSet) {
	fl.StringVar(&s.agent, "agent", agentURL, "the running agent's address")
	fl.DurationVar(&s.window, "window", api.DefaultWindow, "how far back to look in a running agent")
	fl.StringVar(&s.file, "file", "", "read a file from 'ecobpf record' instead of a running agent")
}

func (s source) check() error {
	if s.window <= 0 {
		return errors.New("-window must be above 0")
	}
	return nil
}

func (s source) read() (compare.Run, error) {
	if s.file != "" {
		return compare.Load(s.file)
	}
	c, ctx := api.NewClient(strings.TrimSuffix(s.agent, "/")), context.Background()
	run := compare.Run{Version: compare.RunVersion}
	var err error
	if run.Agent, err = c.Health(ctx); err != nil {
		return run, err
	}
	run.Flame, err = c.Flame(ctx, api.Query{Window: s.window})
	return run, err
}
