package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/export"
	"github.com/AkileshD/Eco-BPF-real-/internal/service"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// server runs the real /api/v1 handler over 5 scripted 1 s intervals.
func server(t *testing.T) *httptest.Server {
	t.Helper()
	sym := symbol.NewStatic([]symbol.StaticSym{
		{Addr: 0x1000, Size: 0x100, Name: "main.hot", Module: "/bin/app"},
		{Addr: 0x2000, Size: 0x100, Name: "main.main", Module: "/bin/app"},
		{Addr: 0x3000, Size: 0x100, Name: "main.other", Module: "/bin/other"},
	})
	comm := func(pid uint32) string { return map[uint32]string{1: "app", 2: "other"}[pid] }
	ring := export.NewRing[export.Interval](10)
	history, err := export.OpenHistory(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	for seq := 1; seq <= 5; seq++ {
		end := t0.Add(time.Duration(seq) * time.Second)
		res := energy.Compute(energy.Input{
			Start: end.Add(-time.Second), End: end, PackageUJ: 4_000_000,
			Samples: []attrib.Sample{
				{TGID: 1, User: []uint64{0x1010, 0x2020}, Weight: 3},
				{TGID: 2, CgroupID: 1, User: []uint64{0x3010}, Weight: 1},
			},
		}, sym, comm, energy.Options{})
		meta := export.Meta{Seq: uint64(seq), End: end, Dt: time.Second, Event: "cycles", Source: "mock",
			Services: func(id uint64) service.Service { return []service.Service{{Name: "app.service"}, {Name: "db"}}[id] }}
		ring.Push(export.NewInterval(meta, res))
		history.Export(meta, res)
	}
	history.Close()
	srv := httptest.NewServer(export.NewServer(ring, history, export.Info{Event: "cycles", Source: "mock", Interval: time.Second}, nil))
	t.Cleanup(srv.Close)
	return srv
}

func TestClient(t *testing.T) {
	srv := server(t)
	c := api.NewClient(srv.URL)
	ctx := context.Background()

	iv, err := c.Intervals(ctx, 0)
	if err != nil || iv.LatestSeq != 5 || len(iv.Intervals) != 5 || iv.Intervals[0].PackageJ != 4 {
		t.Fatalf("Intervals(0) = %+v, %v", iv, err)
	}
	if iv, err = c.Intervals(ctx, 3); err != nil || len(iv.Intervals) != 2 || iv.Intervals[0].Seq != 4 {
		t.Errorf("Intervals(3) = %+v, %v", iv, err)
	}

	fr, err := c.Functions(ctx, api.Query{Window: 2 * time.Second, PID: 1, N: 1})
	if one, err := c.Functions(ctx, api.Query{Window: 2 * time.Second, Functions: []string{fr.Functions[0].Function, "no such function"}, Points: 10}); err != nil || len(one.Functions) == 0 || one.Functions[0].Function != fr.Functions[0].Function || one.Window.Curve == nil {
		t.Errorf("one function with a curve: %+v, %v", one, err)
	}
	if err != nil || fr.Window.Intervals != 2 || fr.Count != 2 || len(fr.Functions) != 1 ||
		fr.Functions[0].Function != "main.hot" || fr.Functions[0].SelfJ != 6 || fr.Window.Filter.PID != 1 {
		t.Errorf("Functions = %+v, %v", fr, err)
	}
	if fr, err = c.Functions(ctx, api.Query{}); err != nil || fr.Window.Seconds != api.DefaultWindow.Seconds() || fr.Count != 3 {
		t.Errorf("Functions defaults = %+v, %v", fr.Window, err)
	}

	from := time.Date(2026, 12, 4, 0, 0, 1, 0, time.UTC)
	if fr, err = c.Functions(ctx, api.Query{From: from, To: from.Add(2 * time.Second)}); err != nil || fr.Window.FirstSeq != 2 || fr.Window.LastSeq != 3 {
		t.Errorf("Functions from and to = %+v, %v", fr.Window, err)
	}
	hr, err := c.History(ctx, api.Query{From: from, To: from.Add(time.Hour)})
	if err != nil || len(hr.Minutes) != 1 || hr.Minutes[0].Seconds != 5 || hr.Minutes[0].Functions[0].Function != "main.hot" {
		t.Errorf("History = %+v, %v", hr, err)
	}

	pr, err := c.Processes(ctx, api.Query{Comm: "other"})
	if err != nil || pr.Count != 1 || pr.Processes[0].EnergyJ != 5 || pr.Processes[0].Pct != 100 {
		t.Errorf("Processes = %+v, %v", pr, err)
	}

	sr, err := c.Services(ctx, api.Query{Service: "db"})
	if err != nil || sr.Count != 1 || sr.Services[0].Name != "db" || sr.Services[0].EnergyJ != 5 {
		t.Errorf("Services = %+v, %v", sr, err)
	}

	fl, err := c.Flame(ctx, api.Query{Window: time.Second, N: 7}) // N is dropped for /flame
	if err != nil || fl.Count != 2 || strings.Join(fl.Stacks[0].Frames, ";") != "main.main;main.hot" || fl.Stacks[0].EnergyJ != 3 {
		t.Errorf("Flame = %+v, %v", fl, err)
	}

	ep, err := c.Endpoints(ctx, api.Query{Window: time.Hour, PID: 43, N: 5})
	if err != nil || ep.Endpoints == nil || ep.Note == "" {
		t.Errorf("Endpoints = %+v, %v", ep, err)
	}

	h, err := c.Health(ctx)
	if err != nil || h.Status != "ok" || h.LastSeq != 5 || h.Keep != 10 || h.Source != "mock" {
		t.Errorf("Health = %+v, %v", h, err)
	}
}

func TestClientErrors(t *testing.T) {
	ctx := context.Background()

	// The server's JSON error text is passed on.
	srv := server(t)
	c := &api.Client{BaseURL: srv.URL} // nil HTTP: http.DefaultClient
	if _, err := c.Functions(ctx, api.Query{Window: -time.Second}); err != nil {
		t.Errorf("negative window is left to the server default: %v", err)
	}
	bad := &api.Client{BaseURL: srv.URL + "/nope"}
	if _, err := bad.Health(ctx); err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "no such endpoint") {
		t.Errorf("404: %v", err)
	}

	// Non-JSON error and non-JSON success bodies.
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == api.PathHealth {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.Write([]byte("not json"))
	}))
	defer plain.Close()
	pc := api.NewClient(plain.URL)
	if _, err := pc.Health(ctx); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("500: %v", err)
	}
	if _, err := pc.Endpoints(ctx, api.Query{}); err == nil || !strings.Contains(err.Error(), api.PathEndpoints) {
		t.Errorf("bad JSON: %v", err)
	}

	// Transport and request errors.
	if _, err := api.NewClient("http://127.0.0.1:1").Health(ctx); err == nil {
		t.Error("connection refused: no error")
	}
	if _, err := api.NewClient("http://bad host").Health(ctx); err == nil {
		t.Error("bad URL: no error")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := api.NewClient(srv.URL).Intervals(cancelled, 0); err == nil {
		t.Error("cancelled context: no error")
	}
}
