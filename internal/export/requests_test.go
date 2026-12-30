package export

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/gohttp"
)

// requested is an interval in which webapp (43) serves two sites and busyloop is no server.
// 1 weight = 1 mJ.
func requested(seq int, requests []gohttp.Request, samples ...attrib.Sample) Interval {
	var weight uint64
	for _, s := range samples {
		weight += s.Weight
	}
	meta, res := resultOf(seq, weight*1000, 0, samples)
	meta.Requests = requests
	return NewInterval(meta, res)
}

func requestedRun() []Interval {
	page := func(tag uint32, host, path string, count uint64) gohttp.Request {
		return gohttp.Request{TGID: 43, Tag: tag, Method: "GET", Host: host, Path: path, Count: count}
	}
	web := func(tag uint32, weight uint64) attrib.Sample {
		return attrib.Sample{TGID: 43, CgroupID: cgWeb, User: []uint64{aHash}, Weight: weight, Count: weight / 100, Tag: tag}
	}
	busy := attrib.Sample{TGID: 42, CgroupID: cgBusy, User: []uint64{aHot}, Weight: 5000, Count: 50}
	other := gohttp.Request{TGID: 43, Tag: 1, Other: true}
	idle := gohttp.Request{TGID: 77, Tag: 90, Method: "GET", Host: "c", Path: "/", Count: 1} // a server without a sample
	return []Interval{
		requested(1, nil, web(0, 300), busy), // it starts: nothing is asked for yet
		requested(2, []gohttp.Request{page(10, "a", "/cart", 4), page(11, "a", "/", 9), page(12, "b", "/", 1), other},
			web(10, 1000), web(11, 200), web(12, 500), web(1, 100), web(0, 400), busy),
		requested(3, []gohttp.Request{page(10, "a", "/cart", 0), page(12, "b", "/", 2), idle}, web(10, 600), web(12, 700), web(0, 200), busy),
	}
}

func TestRequests(t *testing.T) {
	ivs := requestedRun()
	r := Requests(ivs, Last(time.Hour), api.Filter{}, 0, false)
	if len(r.Servers) != 1 {
		t.Fatalf("servers: %+v", r.Servers)
	}
	s := r.Servers[0]
	if s.PID != 43 || s.Comm != "webapp" || s.Name != "web" || s.Requests != 16 || s.Count != 3 || s.Samples != 40 {
		t.Errorf("server: %+v", s)
	}
	want := []api.PageEnergy{
		{Method: "GET", Host: "a", Path: "/cart", Requests: 4, EnergyJ: 1.6, Pct: 40, Samples: 16},
		{Method: "GET", Host: "b", Path: "/", Requests: 3, EnergyJ: 1.2, Pct: 30, Samples: 12},
		{Method: "GET", Host: "a", Path: "/", Requests: 9, EnergyJ: 0.2, Pct: 5, Samples: 2},
	}
	for i, w := range want {
		g := s.Pages[i]
		if g.MarginJ <= 0 || !near(g.EnergyJ, w.EnergyJ) || !near(g.Pct, w.Pct) {
			t.Errorf("page %d: %+v, want %+v", i, g, w)
		}
		if g.MarginJ, g.EnergyJ, g.Pct = 0, w.EnergyJ, w.Pct; g != w {
			t.Errorf("page %d: %+v, want %+v", i, g, w)
		}
	}
	if !near(s.EnergyJ, 4) || !near(s.MoreJ, 0.1) || !near(s.RestJ, 0.9) {
		t.Errorf("server %v J, more %v J, rest %v J; want 4, 0.1, 0.9", s.EnergyJ, s.MoreJ, s.RestJ)
	}

	// Whatever is asked for, the parts add up to the server.
	for name, r := range map[string]api.RequestsResponse{
		"first page": Requests(ivs, Last(time.Hour), api.Filter{Service: "web"}, 1, false),
		"by site":    Requests(ivs, Last(time.Hour), api.Filter{Comm: "webapp"}, 0, true),
		"one second": Requests(ivs, Last(time.Second), api.Filter{}, 0, false),
	} {
		s := r.Servers[0]
		sum := s.MoreJ + s.RestJ
		for _, p := range s.Pages {
			sum += p.EnergyJ
		}
		if !near(sum, s.EnergyJ) {
			t.Errorf("%s: the parts are %v J, the server %v J", name, sum, s.EnergyJ)
		}
		switch name {
		case "first page":
			if s.Count != 3 || len(s.Pages) != 1 || !near(s.MoreJ, 1.5) {
				t.Errorf("%s: %+v", name, s)
			}
		case "by site":
			if a := s.Pages[0]; s.Count != 2 || a.Host != "a" || a.Method+a.Path != "" || a.Requests != 13 || !near(a.EnergyJ, 1.8) {
				t.Errorf("%s: %+v", name, s)
			}
		case "one second":
			if s.Requests != 2 || !near(s.EnergyJ, 1.5) { // what began earlier still has energy
				t.Errorf("%s: %+v", name, s)
			}
		}
	}
	if r := Requests(ivs, Last(time.Hour), api.Filter{Comm: "busyloop"}, 0, false); len(r.Servers) != 0 {
		t.Errorf("busyloop is no server: %+v", r.Servers)
	}
}

func TestRequestsEndpoint(t *testing.T) {
	ring := NewRing[Interval](10)
	for _, iv := range requestedRun() {
		ring.Push(iv)
	}
	info := testInfo
	info.Requests = true
	srv := httptest.NewServer(NewServer(ring, nil, info, nil))
	defer srv.Close()
	var r api.RequestsResponse
	get(t, srv, api.PathRequests+"?window=all&n=2&comm=webapp", 200, &r)
	if len(r.Servers) != 1 || len(r.Servers[0].Pages) != 2 || r.Servers[0].Pages[0].Path != "/cart" || r.Window.Node != "node1" {
		t.Errorf("%+v", r)
	}
	r = api.RequestsResponse{}
	get(t, srv, api.PathRequests+"?window=all&by=site", 200, &r)
	if len(r.Servers) != 1 || len(r.Servers[0].Pages) != 2 || r.Servers[0].Pages[0].Host != "a" {
		t.Errorf("by site: %+v", r)
	}
	get(t, srv, api.PathRequests+"?by=color", 400, nil)
	get(t, srv, api.PathRequests+"?window=nope", 400, nil)
	var h api.HealthResponse
	if get(t, srv, api.PathHealth, 200, &h); !h.Requests {
		t.Error("/health does not say that requests are told apart")
	}

	// The saved minutes hold no requests. So a time that is only in them is unknown, and not a
	// time when nobody asked for a page.
	dir := t.TempDir()
	saved := openHistory(t, dir, 1<<20)
	for seq := 1; seq <= 5; seq++ {
		if err := saved.Export(resultOf(scriptedInput(seq))); err != nil {
			t.Fatal(err)
		}
	}
	saved.Close()
	info.Xray = true
	later := httptest.NewServer(NewServer(NewRing[Interval](10), openHistory(t, dir, 1<<20), info, nil))
	defer later.Close()
	past := "?from=" + url.QueryEscape(at(0).Format(time.RFC3339Nano)) + "&to=" + url.QueryEscape(at(5).Format(time.RFC3339Nano))
	var f api.FunctionsResponse
	if get(t, later, api.PathFunctions+past, 200, &f); f.Window.Intervals != 5 {
		t.Errorf("the history has %d intervals, want 5", f.Window.Intervals)
	}
	for _, path := range []string{api.PathRequests, api.PathXray} {
		var r struct{ Window api.Window }
		if get(t, later, path+past, 200, &r); r.Window.Intervals != 0 {
			t.Errorf("%s knows about %d saved intervals", path, r.Window.Intervals)
		}
	}

	plain, _ := newTestServer(t, 10, 2)
	if body := get(t, plain, api.PathRequests, 404, nil).(map[string]any); !strings.Contains(body["error"].(string), "-requests") {
		t.Errorf("without -requests: %v", body)
	}
}
