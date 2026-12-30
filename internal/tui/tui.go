// Package tui is `ecobpf tui`: the watts of a machine and the functions, services or pages
// behind them, live in a terminal. Like everything outside the agent it only reads the API.
//
// It is written by hand, without a library: every second the whole picture is written again
// as text. frame.go makes the picture, list.go its three lists, terminal.go is the terminal,
// and this file asks the agent and listens to the keyboard.
package tui

import (
	"context"
	"os"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

// Source is what the view needs from the API. *api.Client has it.
type Source interface {
	Health(ctx context.Context) (api.HealthResponse, error)
	Intervals(ctx context.Context, since uint64) (api.IntervalsResponse, error)
	Functions(ctx context.Context, q api.Query) (api.FunctionsResponse, error)
	Services(ctx context.Context, q api.Query) (api.ServicesResponse, error)
	Requests(ctx context.Context, q api.Query) (api.RequestsResponse, error)
}

// Terminal is what the view needs from a terminal. Screen is a real one.
type Terminal interface {
	Size() (width, height int)
	Draw(frame string)
	Keys() <-chan string // a key at a time; closed when the terminal is gone
	Resized() <-chan os.Signal
	Close() // leaves it as it was
}

// Options say what to show.
type Options struct {
	Agent  string        // its address, for messages
	Window time.Duration // the list is the average over this much time
	Comm   string        // only programs with this name; "" = all
	ASCII  bool          // for terminals that can't show blocks and ±
	Plain  bool          // no color
	Every  time.Duration // how often to ask; 0 = every second
}

// news is what the agent said when it was asked once.
type news struct {
	at        time.Time
	err       error
	health    api.HealthResponse
	again     bool           // the agent was started again: forget the past
	intervals []api.Interval // what is new since the last time
	lists     [kinds]list
}

// asker asks the agent, and remembers how far it has got.
type asker struct {
	source Source
	query  api.Query
	since  uint64
	known  bool // since is set
}

func (a *asker) ask(ctx context.Context) (n news) {
	defer func() { n.at = time.Now() }()
	if n.health, n.err = a.source.Health(ctx); n.err != nil {
		return n
	}
	since, last := a.since, n.health.LastSeq
	if n.again = a.known && last < since; n.again || !a.known {
		since = last - min(last, keep)
	}
	var r api.IntervalsResponse
	if r, n.err = a.source.Intervals(ctx, since); n.err != nil {
		return n
	}
	var f api.FunctionsResponse
	byProgram := a.query // its rows have the name of a program, so a program has one of each
	byProgram.ByProgram = true
	if f, n.err = a.source.Functions(ctx, byProgram); n.err != nil {
		return n
	}
	n.lists[functions] = functionsOf(f)
	// The other lists may be missing, for example with an older agent.
	if s, err := a.source.Services(ctx, a.query); err != nil {
		n.lists[services].note = err.Error()
	} else {
		n.lists[services] = servicesOf(s)
	}
	if !n.health.Requests {
		n.lists[pages].note = "This agent can't tell pages apart. Start it with: ecobpf serve -requests"
	} else if p, err := a.source.Requests(ctx, a.query); err != nil {
		n.lists[pages].note = err.Error()
	} else {
		n.lists[pages] = pagesOf(p)
	}
	for i := range r.Intervals {
		r.Intervals[i].Processes = nil // the biggest part, and not needed
	}
	n.intervals, a.since, a.known = r.Intervals, max(since, r.LatestSeq), true
	return n
}

// Run shows the view until somebody quits, the terminal is gone or ctx ends. If the agent
// doesn't answer at the start, it returns the error and has drawn nothing.
func Run(ctx context.Context, source Source, o Options, open func() (Terminal, error)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if o.Every == 0 {
		o.Every = time.Second
	}
	a := asker{source: source, query: api.Query{Window: o.Window, Comm: o.Comm, N: maxRows}}
	first := a.ask(ctx)
	if first.err != nil {
		return first.err
	}
	t, err := open()
	if err != nil {
		return err
	}
	defer t.Close()
	live := view{o: o}
	live.take(first)
	shown := live // stays behind while it is paused

	// An agent that hangs must not stop the keyboard, so somebody else waits for it.
	came := make(chan news)
	go func() {
		tick := time.NewTicker(o.Every)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
			case <-ctx.Done():
				return
			}
			select {
			case came <- a.ask(ctx):
			case <-ctx.Done():
				return
			}
		}
	}()

	for {
		width, height := t.Size()
		t.Draw(shown.frame(width, height))
		select {
		case <-ctx.Done():
			return nil
		case n := <-came:
			live.take(n)
		case <-t.Resized():
		case key, ok := <-t.Keys():
			switch {
			case !ok, key == "q", key == "Q", key == "\x03", key == "\x04", key == "\x1b": // Ctrl-C, Ctrl-D, Esc
				return nil
			case key == " ":
				live.paused = !live.paused
				shown.paused = live.paused
			default:
				live.press(key)
				shown.kind = live.kind
			}
		}
		if !live.paused {
			shown = live
		}
	}
}
