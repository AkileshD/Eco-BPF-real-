package export

import (
	"math"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/chance"
	"github.com/AkileshD/Eco-BPF-real-/internal/gohttp"
)

// xrayed is two seconds of webapp (43), which has two pages. Most of its samples are of the
// function that aHash stands for, and 1 weight = 1 mJ.
func xrayed() []Interval {
	const after, beside = attrib.StepAnswered, attrib.StepBeside
	sample := func(tag uint32, step attrib.Step, weight uint64, frames ...uint64) attrib.Sample {
		return attrib.Sample{TGID: 43, CgroupID: cgWeb, User: frames, Weight: weight, Count: weight / 100, Tag: tag, Step: step}
	}
	cart := gohttp.Request{TGID: 43, Tag: 10, Method: "GET", Host: "a", Path: "/cart", Count: 4}
	home := gohttp.Request{TGID: 43, Tag: 11, Method: "GET", Host: "a", Path: "/", Count: 9}
	busy := attrib.Sample{TGID: 42, CgroupID: cgBusy, User: []uint64{aHot}, Weight: 5000, Count: 50}
	other := gohttp.Request{TGID: 43, Tag: 1, Other: true, Count: 2}
	one := []attrib.Sample{busy,
		sample(10, 1, 200, aHash), sample(10, 3, 600, aHash), // before its answer: up to 0.1 ms, and 0.2 to 0.4 ms
		sample(10, 3|beside, 100, aHot),                     // meanwhile, another goroutine
		sample(10, 1|after, 100, aHash),                     // it closes up
		sample(10, 2|after|beside, 1000, aHot),              // after the answer
		sample(11, 2, 300, aHash), sample(1, 2, 700, aHash), // another page, and one of too many
	}
	cart.Count, home.Count = 4, 9
	two := []attrib.Sample{busy, sample(10, 3, 400, aHash), sample(11, 1|after|beside, 200, aHot)}
	late := cart
	late.Count = 1
	none := home // it is there because of the work beside it
	none.Count = 0
	return []Interval{
		requested(1, []gohttp.Request{cart, home, other}, one...),
		requested(2, []gohttp.Request{late, none}, two...),
	}
}

func TestXray(t *testing.T) {
	ivs := xrayed()
	r := Xray(ivs, Last(time.Hour), api.Filter{}, page{path: "/cart"}, 0)
	if r.Count != 1 || len(r.Pages) != 1 {
		t.Fatalf("pages: %+v", r.Pages)
	}
	x := r.Pages[0]
	if x.PID != 43 || x.Comm != "webapp" || x.Name != "web" || x.Method != "GET" || x.Host != "a" || x.Requests != 5 {
		t.Errorf("page: %+v", x)
	}
	if !near(x.Before.EnergyJ, 1.3) || x.Before.Samples != 13 || !near(x.After.EnergyJ, 1.1) || x.After.Samples != 11 {
		t.Errorf("before %v J (%d samples), after %v J (%d)", x.Before.EnergyJ, x.Before.Samples, x.After.EnergyJ, x.After.Samples)
	}
	round := func(steps []api.XrayStep) []api.XrayStep {
		for i := range steps {
			steps[i].RequestJ, steps[i].BesideJ = math.Round(steps[i].RequestJ*1e6)/1e6, math.Round(steps[i].BesideJ*1e6)/1e6
		}
		return steps
	}
	if want := []api.XrayStep{{ToMS: 0.1, RequestJ: 0.2, Samples: 2}, {FromMS: 0.1, ToMS: 0.2}, {FromMS: 0.2, ToMS: 0.4, RequestJ: 1, BesideJ: 0.1, Samples: 11}}; !reflect.DeepEqual(round(x.Before.Steps), want) {
		t.Errorf("steps before %+v\nwant %+v", x.Before.Steps, want)
	}
	if want := []api.XrayStep{{ToMS: 0.1, RequestJ: 0.1, Samples: 1}, {FromMS: 0.1, ToMS: 0.2, BesideJ: 1, Samples: 10}}; !reflect.DeepEqual(round(x.After.Steps), want) {
		t.Errorf("steps after %+v\nwant %+v", x.After.Steps, want)
	}
	for name, ph := range map[string]api.XrayPhase{"before": x.Before, "after": x.After} {
		steps, work, samples := 0.0, 0.0, uint64(0)
		for _, s := range ph.Steps {
			steps += s.RequestJ + s.BesideJ
		}
		for _, w := range ph.Work {
			work += w.EnergyJ
			samples += w.Samples
			if w.MarginJ <= 0 {
				t.Errorf("%s: no ± for %+v", name, w)
			}
		}
		if !near(steps, ph.EnergyJ) || !near(work, ph.EnergyJ) || samples != ph.Samples || ph.MarginJ <= 0 || len(ph.Work) != 2 {
			t.Errorf("%s: %v J, the steps %v J, the work %v J in %+v", name, ph.EnergyJ, steps, work, ph.Work)
		}
	}
	// What ran on the request's own goroutine is what /requests has, and nothing beside it.
	own := func(x api.Xray) (j float64) {
		for _, w := range append(x.Before.Work, x.After.Work...) {
			if w.Kind == workRequest {
				j += w.EnergyJ
			}
		}
		return j
	}
	pages := Requests(ivs, Last(time.Hour), api.Filter{}, 0, false).Servers[0]
	if p := pages.Pages[0]; p.Path != "/cart" || !near(p.EnergyJ, own(x)) || !near(p.EnergyJ, 1.3) || p.Requests != 5 {
		t.Errorf("/requests has %+v, the X-ray %v J", p, own(x))
	}
	if !near(pages.RestJ, 1.3) || len(pages.Pages) != 2 {
		t.Errorf("/requests: %+v; want 1.3 J for no page", pages)
	}

	all := Xray(ivs, Last(time.Hour), api.Filter{Comm: "webapp"}, page{}, 0)
	if len(all.Pages) != 2 || all.Pages[0].Path != "/cart" || all.Pages[1].Path != "/" || all.Pages[1].Requests != 9 {
		t.Errorf("all pages: %+v", all.Pages)
	}
	if cut := Xray(ivs, Last(time.Hour), api.Filter{}, page{host: "a"}, 1); cut.Count != 2 || len(cut.Pages) != 1 || cut.Pages[0].Path != "/cart" {
		t.Errorf("n = 1: %+v", cut)
	}
	for name, r := range map[string]api.XrayResponse{
		"another program": Xray(ivs, Last(time.Hour), api.Filter{Comm: "busyloop"}, page{}, 0),
		"another host":    Xray(ivs, Last(time.Hour), api.Filter{}, page{host: "b", path: "/cart"}, 0),
		"another method":  Xray(ivs, Last(time.Hour), api.Filter{}, page{method: "POST"}, 0),
		"no request yet":  Xray(ivs, Last(time.Second), api.Filter{}, page{path: "/"}, 0), // only work beside it
		"no interval":     Xray(nil, Last(time.Hour), api.Filter{}, page{}, 0),
	} {
		if len(r.Pages) != 0 || r.Pages == nil {
			t.Errorf("%s: %+v", name, r.Pages)
		}
	}
}

// The last request before some background work is often one for another page. The names in the
// stacks say more: only one page runs the function that started it.
func TestXrayWhoStartedIt(t *testing.T) {
	const after, beside = attrib.StepAnswered, attrib.StepBeside
	of := func(step attrib.Step, j float64, frames ...string) Moment {
		return Moment{Step: step, Frames: append([]string{"runtime.goexit"}, frames...), EnergyJ: j, Basis: chance.Basis{Samples: uint64(1000 * j)}}
	}
	send := func(step attrib.Step, j float64) Moment {
		return of(step|beside, j, "main.pool.func1", "main.order.func1", "main.sendMail", "strings.Repeat")
	}
	request := func(path string, count uint64, moments ...Moment) Request {
		return Request{Request: gohttp.Request{TGID: 7, Tag: 5, Method: "GET", Host: "a", Path: path, Count: count}, Moments: moments}
	}
	other := request("", 3, of(1, 0.001, "main.logIn"), of(1|after|beside, 0.05, "main.logIn.func1", "main.greet"))
	other.Other = true
	order := request("/order", 2, of(1, 0.3, "main.order", "main.check"), send(3|after, 0.2))
	home := request("/", 9,
		of(1, 0.1, "main.home", "main.render", "strings.Repeat"), of(2, 0.04, "net/http.(*conn).serve"), of(2|after, 0.01, "net/http.(*conn).serve"),
		send(6|after, 0.4), send(2, 0.5), // started by an order, whatever the last request was
		of(1|beside, 0.06, "main.render.func1", "main.zip"),      // both pages run render
		of(1|beside, 0.07, "main.never.func1", "main.zip"),       // no page runs never
		of(1|beside, 0.08, "runtime.gcBgMarkWorker"),             // nobody started it
		of(1|after|beside, 0.09, "main.logIn.func1", "main.zip"), // for a page without a name
	)
	about := request("/about", 1, of(1, 0.1, "main.about", "main.render"))
	learn := []Stack{{PID: 7, Frames: []string{"runtime.goexit", "main.main"}, EnergyJ: 1}}
	at := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	iv := Interval{Interval: api.Interval{Time: at, Processes: []api.ProcessEnergy{{PID: 7, Comm: "shop"}}}, Start: at.Add(-time.Second),
		Stacks: learn, Requests: []Request{other, order, home, about}}
	r := Xray([]Interval{iv}, Last(time.Hour), api.Filter{}, page{}, 0)
	got := map[string]float64{}
	for _, x := range r.Pages {
		for when, ph := range map[string]api.XrayPhase{" before": x.Before, " after": x.After, " meanwhile": x.Meanwhile} {
			sum := 0.0
			for _, w := range ph.Work {
				got[strings.TrimSpace(x.Path+when+" "+w.Kind+" "+w.Name+" "+w.StartedBy)] = math.Round(1000 * w.EnergyJ)
				sum += w.EnergyJ
			}
			if !near(sum, ph.EnergyJ) {
				t.Errorf("%s%s: %v J, its work %v J", x.Path, when, ph.EnergyJ, sum)
			}
		}
		if len(x.Meanwhile.Steps) != 0 || x.Meanwhile.Steps == nil {
			t.Errorf("%s: steps for work that no request of it says the time of: %+v", x.Path, x.Meanwhile.Steps)
		}
	}
	want := map[string]float64{
		"/order before request main.check":                   300,
		"/order after function main.sendMail main.order":     200,
		"/order meanwhile function main.sendMail main.order": 900,
		"/ before request main.render":                       100,
		"/ before request HTTP handling":                     40,
		"/ after request HTTP handling":                      10,
		"/ before function main.zip main.render":             60,
		"/ before function main.zip main.never":              70,
		"/ before other Go's garbage collector":              80,
		"/about before request main.render":                  100,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if len(r.Pages) != 3 || r.Pages[0].Path != "/order" || r.Pages[0].Requests != 2 {
		t.Errorf("pages: %+v", r.Pages)
	}
	// One page alone knows the same: the work is found with every other page's requests.
	if one := Xray([]Interval{iv}, Last(time.Hour), api.Filter{}, page{path: "/order"}, 0); len(one.Pages) != 1 || !reflect.DeepEqual(one.Pages[0], r.Pages[0]) {
		t.Errorf("/order alone: %+v\nwith all: %+v", one.Pages, r.Pages[0])
	}
}

// A page that nobody asked for is not in /requests, whatever ran beside its last request.
func TestRequestsWithXray(t *testing.T) {
	ivs := xrayed()
	if s := Requests(ivs, Last(time.Second), api.Filter{}, 0, false).Servers[0]; len(s.Pages) != 1 || s.Pages[0].Path != "/cart" || !near(s.RestJ, 0.2) {
		t.Errorf("%+v", s)
	}
}

func TestXrayEndpoint(t *testing.T) {
	ring := NewRing[Interval](10)
	for _, iv := range xrayed() {
		ring.Push(iv)
	}
	info := testInfo
	info.Requests, info.Xray = true, true
	srv := httptest.NewServer(NewServer(ring, nil, info, nil))
	defer srv.Close()
	var r api.XrayResponse
	get(t, srv, api.PathXray+"?window=all&method=GET&host=a&path=/cart&comm=webapp", 200, &r)
	if len(r.Pages) != 1 || r.Pages[0].Path != "/cart" || r.Window.Node != "node1" || len(r.Pages[0].After.Steps) != 2 {
		t.Errorf("%+v", r)
	}
	r = api.XrayResponse{}
	if get(t, srv, api.PathXray+"?window=all&n=1", 200, &r); r.Count != 2 || len(r.Pages) != 1 {
		t.Errorf("n=1: %+v", r)
	}
	get(t, srv, api.PathXray+"?window=nope", 400, nil)
	var h api.HealthResponse
	if get(t, srv, api.PathHealth, 200, &h); !h.Requests || !h.Xray {
		t.Errorf("/health: %+v", h)
	}
	info.Xray = false
	plain := httptest.NewServer(NewServer(ring, nil, info, nil))
	defer plain.Close()
	if body := get(t, plain, api.PathXray, 404, nil).(map[string]any); !strings.Contains(body["error"].(string), "-xray") {
		t.Errorf("without -xray: %v", body)
	}
}
