package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/export"
	"github.com/AkileshD/Eco-BPF-real-/web"
)

// Serve defaults.
const (
	defaultServeAddr = "127.0.0.1:7070"
	defaultKeep      = 300 // intervals: 5 minutes at the default 1 s interval
	defaultHistoryMB = 500
	// Prometheus keeps a series per name and machine, so few is better.
	defaultMetricsTop = 50
	shutdownTimeout   = 5 * time.Second
)

// Replaced by tests.
var (
	// serveContext is cancelled when serve should stop (SIGINT or SIGTERM).
	serveContext = func() (context.Context, context.CancelFunc) {
		return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	}
	// serveListening is called with the address once the API accepts connections.
	serveListening = func(addr string) {}
)

// serveOptions are the parsed flags of `ecobpf serve`.
type serveOptions struct {
	pipelineFlags
	addr        string
	node        string
	keep        int
	history     string // folder; "" = save nothing
	historyMB   int
	metricsAddr string // a second address, for /metrics only; "" = none
	metricsTop  int
}

func (o *serveOptions) register(fl *flag.FlagSet) {
	o.pipelineFlags.register(fl) // -interval, -max-watts, -mock-watts, -freq, -event, -idle-watts
	fl.StringVar(&o.addr, "addr", defaultServeAddr, "listen address for the JSON API")
	fl.StringVar(&o.node, "node", "", "this machine's name in the API's answers (default: its host name)")
	fl.IntVar(&o.keep, "keep", defaultKeep, "intervals kept in memory (ring buffer)")
	fl.StringVar(&o.history, "history", "", "also save every interval in this folder, to look at past spikes (see ecobpf history)")
	fl.IntVar(&o.historyMB, "history-mb", defaultHistoryMB, "the most disk space the history may take, in MB; the oldest minutes go first")
	fl.StringVar(&o.metricsAddr, "metrics-addr", "", "serve the Prometheus page /metrics at this address too, and nothing else there: for a Prometheus on another machine, such as :9464")
	fl.BoolVar(&o.requests, "requests", false, "tell the requests of Go web servers apart, such as Caddy's: energy per site and page (see ecobpf requests). It puts a probe into every running program with Go's net/http, and keeps the hosts and paths they are asked for in memory, and with -history on disk")
	fl.BoolVar(&o.xray, "xray", false, "also find out when a request uses its energy, before its answer or after it (see ecobpf xray). It switches -requests on and puts a second probe into those programs, where an answer ends")
	fl.IntVar(&o.metricsTop, "metrics-top", defaultMetricsTop, "how many services, programs, functions, endpoints and pages /metrics names each: those that used the most")
}

func (o *serveOptions) validate() error {
	if err := o.pipelineFlags.validate(); err != nil {
		return err
	}
	if o.keep < 1 {
		return errors.New("-keep must be >= 1")
	}
	if o.historyMB < 1 {
		return errors.New("-history-mb must be >= 1")
	}
	if o.metricsTop < 1 {
		return errors.New("-metrics-top must be >= 1")
	}
	o.requests = o.requests || o.xray
	return nil
}

// runServe is `ecobpf serve`: one collector loop runs the `energy` pipeline every
// interval and hands the result to the exporters: the last -keep intervals stay in a ring
// buffer, all of them go to disk with -history, and Prometheus gets counters. The JSON API
// under /api/v1 (see internal/api) reads from the ring and the disk. Nothing can be changed
// over the network.
func runServe(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("serve", flag.ContinueOnError)
	var o serveOptions
	o.register(fl)
	if !parseFlags(fl, args, stderr, o.validate) {
		return 2
	}

	var err error
	if o.node == "" {
		if o.node, err = os.Hostname(); err != nil {
			return fail(stderr, "serve", err)
		}
	}
	p, err := openPipeline(o.pipelineFlags, stderr)
	if err != nil {
		return fail(stderr, "serve", err)
	}
	defer p.Close()

	var history *export.History
	if o.history != "" {
		if history, err = export.OpenHistory(o.history, int64(o.historyMB)<<20); err != nil {
			return fail(stderr, "serve", fmt.Errorf("history: %w", err))
		}
		defer func() {
			if err := history.Close(); err != nil {
				fmt.Fprintf(stderr, "ecobpf serve: history: %v\n", err)
			}
		}()
		if d, ok := p.s.(*campusDay); ok && history.Health().Minutes == 0 {
			fmt.Fprintf(stdout, "# writing a made-up past of %v (mock)\n", campusPast)
			if err := d.remember(history, d.began.Add(-campusPast), d.began); err != nil {
				return fail(stderr, "serve", fmt.Errorf("history: %w", err))
			}
		}
	}

	ln, err := net.Listen("tcp", o.addr)
	if err != nil {
		return fail(stderr, "serve", err)
	}
	local := isLoopback(ln.Addr())
	if !local {
		fmt.Fprintf(stderr, "warn: the API listens on %s, not only on loopback: anyone who can reach it sees process names and stacks\n", ln.Addr())
	}
	metrics := export.NewMetrics(o.node, o.metricsTop)
	if o.metricsAddr != "" {
		mln, err := net.Listen("tcp", o.metricsAddr)
		if err != nil {
			return fail(stderr, "serve", fmt.Errorf("-metrics-addr: %w", err))
		}
		only := http.NewServeMux()
		only.Handle("GET /metrics", metrics)
		ms := webServer(only)
		go ms.Serve(mln)
		defer ms.Close()
		fmt.Fprintf(stdout, "# only the metrics: http://%s/metrics\n", mln.Addr())
	}

	ring := export.NewRing[export.Interval](o.keep)
	exporters := []export.Exporter{export.Memory{Ring: ring}, metrics}
	if history != nil {
		exporters = append(exporters, history)
	}
	var mu sync.Mutex
	var status export.Status
	handler := export.NewServer(ring, history, export.Info{
		Node: o.node, Event: p.s.Event().String(), Source: p.source, IdleWatts: p.idleWatts, IdleSource: p.idleSource,
		FreqHz: o.freq, CPUs: len(p.s.CPUs()), Interval: o.sf.interval, Requests: o.requests, Xray: o.xray,
	}, func() export.Status {
		mu.Lock()
		defer mu.Unlock()
		return status
	})
	pages := routes(handler, metrics)
	if local {
		pages = localNames(pages)
	}
	hs := webServer(pages)
	served := make(chan error, 1)
	go func() { served <- hs.Serve(ln) }()

	fmt.Fprintf(stdout, "# serving http://%s%s/ (intervals, functions, processes, services, requests, xray, flow, flame, endpoints, health, history, programs, spikes, odd)\n", ln.Addr(), api.Version)
	fmt.Fprintf(stdout, "# energy source %s, idle %.2f W (%s); event %s @ %d Hz on %d CPUs, interval %v, keep %d\n",
		p.source, p.idleWatts, p.idleSource, p.s.Event(), o.freq, len(p.s.CPUs()), o.sf.interval, o.keep)
	if history != nil {
		fmt.Fprintf(stdout, "# history in %s, at most %d MB\n", o.history, o.historyMB)
	}
	fmt.Fprintf(stdout, "# dashboard http://%s/, Prometheus metrics http://%s/metrics\n", ln.Addr(), ln.Addr())
	fmt.Fprintln(stdout, "# per-function joules are estimates (cycle share of active package energy)")
	serveListening(ln.Addr().String())

	ctx, stop := serveContext()
	defer stop()
	code := collect(ctx, p, o.sf.interval, exporters, func(err error) {
		mu.Lock()
		status.Skipped++
		status.LastError = err.Error()
		mu.Unlock()
	}, stderr)

	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := hs.Shutdown(sctx); err != nil {
		fmt.Fprintf(stderr, "ecobpf serve: shutdown: %v\n", err)
	}
	if err := <-served; err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(stderr, "ecobpf serve: %v\n", err)
		return 1
	}
	return code
}

// collect runs the pipeline once per interval until ctx is done and hands every
// attributed interval to the exporters. Skipped intervals (implausible RAPL, or some CPUs
// without samples) go to skipped. It returns the exit code: 0 when stopped, 1 on a fatal
// pipeline error.
func collect(ctx context.Context, p *pipeline, every time.Duration, exporters []export.Exporter, skipped func(error), stderr io.Writer) int {
	tick := time.NewTicker(every)
	defer tick.Stop()
	var seq uint64
	for {
		select {
		case <-ctx.Done():
			return 0
		case <-tick.C:
		}
		iv, err := p.next(energy.Options{}) // no filter, no cut: the API filters per request
		if errors.Is(err, errSkipped) {
			skipped(err)
			continue
		}
		if err != nil {
			fmt.Fprintf(stderr, "ecobpf serve: %v\n", err)
			return 1
		}
		seq++
		meta := export.Meta{
			Seq: seq, End: iv.Report.End, Dt: iv.Report.End.Sub(iv.Report.Start),
			Event: iv.Event, Source: iv.Source, CPUs: iv.CPUs, IdleWatts: iv.IdleWatts,
			Health: api.Health(iv.health), Services: p.who.services, File: p.who.file, Requests: iv.requests, ClockSet: iv.clockSet,
		}
		for _, x := range exporters {
			if err := x.Export(meta, iv.Result); err != nil { // a full disk must not stop the agent
				p.warn.warnOnce(x.Name(), fmt.Sprintf("%s: %v (shown once; /health has the newest error)", x.Name(), err))
			}
		}
	}
}

// webServer gives a client a minute for its answer. One that never reads it would keep it in the
// agent's memory for good.
func webServer(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: time.Minute, IdleTimeout: 2 * time.Minute}
}

// routes serves the JSON API under /api/v1/, Prometheus' page at /metrics and the
// dashboard (package web, embedded static files) everywhere else. The dashboard only reads
// the API from the browser.
func routes(apiHandler, metrics http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(api.Version+"/", apiHandler)
	mux.Handle("GET /metrics", metrics)
	mux.Handle("/", web.Handler())
	return mux
}

// localNames refuses requests for a host that is not this computer. Any web page can point its
// own name at 127.0.0.1, and the browser would then let it read everything the agent knows. An
// address can't be pointed anywhere, so all addresses are fine.
func localNames(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host // without a port
		}
		host = strings.ToLower(strings.Trim(host, "[]"))
		if _, err := netip.ParseAddr(host); err != nil && host != "" && host != "localhost" && !strings.HasSuffix(host, ".localhost") {
			http.Error(w, "this agent listens on this computer only, and answers to localhost and to addresses, not to other names (a proxy in front of it has to send Host: localhost)", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopback reports whether a listen address only accepts local connections.
func isLoopback(a net.Addr) bool {
	ta, ok := a.(*net.TCPAddr)
	return ok && ta.IP.IsLoopback()
}
