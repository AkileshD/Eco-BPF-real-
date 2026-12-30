package tui

import (
	"errors"
	"math"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

var start = time.Date(2026, 12, 26, 20, 0, 0, 0, time.Local)

// example is a view with 90 seconds behind it: 10 W above idle, 14 W for the last 20 s.
func example() view {
	v := view{o: Options{Agent: "http://127.0.0.1:7070", Window: 10 * time.Second}}
	n := news{at: start, health: api.HealthResponse{Node: "demo", Source: "mock", IntervalMS: 1000, IdleWatts: 3.6}}
	for s := range 90 {
		i := api.Interval{Time: start.Add(time.Duration(s-89) * time.Second), IntervalMS: 1000, IdleWatts: 3.6, ActiveJ: 10}
		if s >= 70 {
			i.ActiveJ = 14
		}
		i.PackageJ = i.ActiveJ + 3.6
		n.intervals = append(n.intervals, i)
	}
	window := api.Window{From: start.Add(-10 * time.Second), To: start, ShownJ: 140}
	n.lists[functions] = functionsOf(api.FunctionsResponse{
		Window: window,
		Count:  12,
		Functions: []api.Function{
			{SelfJ: 70, SelfPct: 50, SelfMarginJ: 5, Comm: "oncampus", Function: "github.com/AkileshD/Eco-BPF-real-/demo/app/web.(*Server).collegeReport"},
			{SelfJ: 35, SelfPct: 25, SelfMarginJ: 3, Comm: "caddy", Function: "[kernel]"},
			{SelfJ: 7, SelfPct: 5, Comm: "a-name-of-15-ch", Function: "slices.insertionSortCmpFunc[go.shape.struct { github.com/a/b.T }]"},
			{SelfJ: 0.04, Comm: "caddy", Function: "runtime.goexit"},
		},
	})
	n.lists[services] = servicesOf(api.ServicesResponse{Window: window, Count: 3, Services: []api.ServiceEnergy{
		{Service: api.Service{Name: "oncampus.service", Kind: "systemd"}, EnergyJ: 98, MarginJ: 6},
		{Service: api.Service{Name: "shop", Kind: "container"}, EnergyJ: 28},
		{Service: api.Service{Name: "/", Kind: "cgroup"}, EnergyJ: 14},
	}})
	n.lists[pages] = pagesOf(api.RequestsResponse{Window: window, Servers: []api.ServerEnergy{
		{Comm: "oncampus", Count: 4, Pages: []api.PageEnergy{
			{Method: "GET", Host: "campus.example", Path: "/search", EnergyJ: 56, MarginJ: 4}, {Method: "GET", Host: "campus.example", Path: "/", EnergyJ: 7}}},
		{Comm: "caddy", Count: 1, Pages: []api.PageEnergy{{Method: "POST", Host: "campus.example", Path: "/login", EnergyJ: 21}}},
	}})
	v.take(n)
	return v
}

var (
	codes = regexp.MustCompile("\x1b\\[[?0-9;]*[A-Za-z]")
	color = regexp.MustCompile("\x1b\\[[0-9;]*3[0-9]m")
)

// lines is what a person sees of a frame.
func lines(frame string) []string { return strings.Split(codes.ReplaceAllString(frame, ""), "\r\n") }

func TestFrame(t *testing.T) {
	v := example()
	want := ` EcoBPF  demo                                              MOCK watts, not real
 14.0 W above idle now   17.6 W in all, idle is 3.6 W

   15 W                                                    ▆▆▆▆▆▆▆▆▆▆▆▆▆▆▆▆▆▆▆▆
         ▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅▅████████████████████
         ██████████████████████████████████████████████████████████████████████
    0 W  ██████████████████████████████████████████████████████████████████████
         70 s before                                                        now

 ESTIMATED watts per function, last 10 s                                 14.0 W
     W         share            program         function
  7.00 ± 0.50  50.0%  ████████  oncampus        web.(*Server).collegeReport
  3.50 ± 0.30  25.0%  ████      caddy           [kernel]
  0.70          5.0%  ▊         a-name-of-15-ch slices.insertionSortCmpFunc[go…
  2.80                                          9 more functions








 q quits   space pauses   s services   p pages                         20:00:00`
	got := lines(v.frame(80, 24))
	compare(t, got, want)
	if len(got) != 24 {
		t.Errorf("%d lines", len(got))
	}
}

func compare(t *testing.T, got []string, want string) {
	t.Helper()
	for i, w := range strings.Split(want, "\n") {
		if i >= len(got) || strings.TrimRight(got[i], " ") != w {
			t.Errorf("line %d:\n%q, want\n%q", i+1, strings.Join(got[i:min(i+1, len(got))], ""), w)
		}
	}
}

func TestLists(t *testing.T) {
	v := example()
	v.press("s")
	compare(t, lines(v.frame(80, 10))[3:], ` ESTIMATED watts per service, last 10 s                                  14.0 W
     W         share            kind            service
  9.80 ± 0.60  70.0%  ████████  systemd         oncampus.service
  2.80         20.0%  ██▎       container       shop
  1.40         10.0%  █▏        cgroup          / (mostly the kernel's own thr…

 q quits   space pauses   f functions   p pages                        20:00:00`)
	v.press("P")
	compare(t, lines(v.frame(80, 10))[3:], ` ESTIMATED watts per page, last 10 s                                     14.0 W
     W         share            program         page
  5.60 ± 0.40  40.0%  ████████  oncampus        GET campus.example/search
  2.10         15.0%  ███       caddy           POST campus.example/login
  0.70          5.0%  █         oncampus        GET campus.example/
  5.60                                          2 more pages, and for no page
 q quits   space pauses   f functions   s services                     20:00:00`)
	for count, want := range map[int]string{3: "for no page", 4: "1 more page, and for no page"} {
		v.last.lists[pages].count = count
		if got := lines(v.frame(80, 12))[8]; strings.TrimRight(got, " ") != "  5.60                                          "+want {
			t.Errorf("%d pages: %q", count, got)
		}
	}

	// Why there is nothing: broken into lines, and nothing in it acts on the terminal.
	v.last.lists[pages] = list{note: "This agent can't tell \x1b[2Jpages apart. Start it with: ecobpf serve -requests"}
	compare(t, lines(v.frame(44, 12))[3:], ` ESTIMATED watts per page

 This agent can't tell ?[2Jpages apart.
 Start it with: ecobpf serve -requests


`)
	v.press("x") // any other key
	v.press("f")
	if got := lines(v.frame(80, 24))[9]; !strings.HasPrefix(got, " ESTIMATED watts per function, last 10 s") {
		t.Errorf("f: %q", got)
	}
	if got := pagesOf(api.RequestsResponse{}); !strings.HasPrefix(got.note, "No request to a Go web server") {
		t.Errorf("nobody asked for a page: %+v", got)
	}
}

// Whatever the size of the window, nothing is wider than it, and the two things that must
// not be missed are there.
func TestFrameSizes(t *testing.T) {
	for kind, o := range []Options{{}, {ASCII: true, Plain: true}, {Comm: "a-name-of-15-ch"}} {
		for _, width := range []int{1, 20, minWidth - 1, minWidth, 60, 71, 72, 80, 81, 130, 259, 400} {
			for _, height := range []int{1, minHeight - 1, minHeight, 9, 12, 17, 18, 24, 50, 80} {
				v := example()
				v.o, v.kind = o, kind
				frame := v.frame(width, height)
				got := lines(frame)
				if len(got) > height {
					t.Fatalf("%dx%d: %d lines", width, height, len(got))
				}
				for _, l := range got {
					if n := utf8.RuneCountInString(l); n > width {
						t.Fatalf("%dx%d: a line with %d characters: %q", width, height, n, l)
					}
				}
				if width < minWidth || height < minHeight {
					continue
				}
				if !strings.Contains(frame, "ESTIMATED") || !strings.Contains(frame, "MOCK") || !strings.Contains(frame, "q quits") {
					t.Fatalf("%dx%d:\n%s", width, height, strings.Join(got, "\n"))
				}
				for _, r := range frame {
					if o.ASCII && r > 126 {
						t.Fatalf("%dx%d: %q is not ASCII", width, height, r)
					}
				}
				if o.Plain && color.MatchString(frame) {
					t.Fatalf("%dx%d: a color", width, height)
				}
			}
		}
	}
}

func TestFrameTrouble(t *testing.T) {
	for name, c := range map[string]struct {
		change func(v *view)
		want   []string
		never  string
	}{
		"no answer": {func(v *view) { v.take(news{at: start.Add(3 * time.Second), err: errors.New("refused")}) },
			[]string{"THE AGENT DOES NOT ANSWER since 20:00:00", "14.0 W above idle at 20:00:00", "collegeReport"}, "idle now"},
		"nothing new": {func(v *view) { v.last.at = start.Add(9 * time.Second) },
			[]string{"NOTHING NEW since 20:00:00", "14.0 W above idle at 20:00:00"}, "idle now"},
		"paused": {func(v *view) { v.paused = true },
			[]string{"paused", "14.0 W above idle at 20:00:00"}, "idle now"},
		"just started": {func(v *view) { *v = view{o: v.o}; v.take(news{at: start, health: v.last.health}) },
			[]string{"has just started"}, "NOTHING NEW"},
		"started again": {func(v *view) {
			v.take(news{at: start, again: true, intervals: []api.Interval{{Time: start, IntervalMS: 1000, IdleWatts: 3.6, ActiveJ: 2, PackageJ: 5.6}}, health: v.last.health, lists: v.last.lists})
		}, []string{"2.0 W above idle now", "    2 W  "}, "15 W"},
		"idle not known": {func(v *view) { v.past[len(v.past)-1].IdleWatts = 0 },
			[]string{"17.6 W now", "ecobpf calibrate"}, "above idle now"},
		"real": {func(v *view) { v.last.health.Source = "package-0" },
			[]string{"watts from RAPL, package-0"}, "MOCK"},
	} {
		v := example()
		c.change(&v)
		got := strings.Join(lines(v.frame(80, 24)), "\n")
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: no %q in\n%s", name, w, got)
			}
		}
		if strings.Contains(got, c.never) {
			t.Errorf("%s: %q in\n%s", name, c.never, got)
		}
	}
}

// A program can call itself anything, and the terminal must not act on that.
func TestNamesAreHarmless(t *testing.T) {
	v := example()
	evil := "\x1b]0;x\x07\x1b[2J\r\n\u009b2J漢"
	v.last.health.Node, v.o.Comm = evil, evil
	v.last.lists[functions].rows[0].before, v.last.lists[functions].rows[0].name = evil, evil
	rest := strings.ReplaceAll(codes.ReplaceAllString(v.frame(80, 24), ""), "\r\n", "")
	if i := strings.IndexFunc(rest, func(r rune) bool { return r < ' ' || r >= 0x7f && r < 0xa0 || r == '漢' }); i >= 0 {
		t.Errorf("%q is still there", rest[i:min(len(rest), i+10)])
	}
}

// The graph has a column per second, whatever the agent's interval is, and shows every joule.
func TestWatts(t *testing.T) {
	for _, length := range []time.Duration{100 * time.Millisecond, 300 * time.Millisecond, time.Second, 1500 * time.Millisecond, 5 * time.Second} {
		var v view
		joules := 0.0
		for i := range int(30 * time.Second / length) {
			j := float64(i%7) * length.Seconds()
			joules += j
			v.past = append(v.past, api.Interval{Time: start.Add(time.Duration(i+1) * length), IntervalMS: length.Milliseconds(), ActiveJ: j})
		}
		shown := 0.0
		for ago := 1; ago <= 30; ago++ {
			shown += v.watts(ago)
		}
		if math.Abs(shown-joules) > 1e-9*joules {
			t.Errorf("intervals of %v: the graph shows %.3f J of %.3f J", length, shown, joules)
		}
		if w := v.watts(32); w != 0 {
			t.Errorf("%.1f W before the first interval", w)
		}
	}
}

func TestScale(t *testing.T) {
	for w, want := range map[float64]float64{0: 1, 0.7: 0.8, 1: 1, 1.2: 1.5, 9: 10, 10: 10, 10.79: 15, 99: 100, 230: 300} {
		if got := scale(w); math.Abs(got-want) > 1e-9 {
			t.Errorf("scale(%v) = %v, want %v", w, got, want)
		}
	}
	if got := string([]rune{block(-1), block(0), block(0.5), block(1), block(9)}) + bar(0.5, 3) + bar(2, 3); got != "  ▄██"+"█▌"+"███" {
		t.Errorf("%q", got)
	}
}
