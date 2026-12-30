package main

import (
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
	"github.com/AkileshD/Eco-BPF-real-/internal/export"
	"github.com/AkileshD/Eco-BPF-real-/internal/gohttp"
	"github.com/AkileshD/Eco-BPF-real-/internal/proclog"
	"github.com/AkileshD/Eco-BPF-real-/internal/rapl"
	"github.com/AkileshD/Eco-BPF-real-/internal/sampler"
	"github.com/AkileshD/Eco-BPF-real-/internal/service"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// campusDay is a made-up college server: On Campus behind Caddy, a database, a cache, a
// backup at night and one program that nobody knows. With it (-mock-workload campus), every
// page of the dashboard has something to show where there is no eBPF. All of it is invented,
// and the energy source is called mock everywhere.
//
// It uses 15.6 W while Search runs its Naive version, which it does for 5 of every 10
// minutes, and 10 W while it runs Optimized. -mock-watts scales that.
type campusDay struct {
	began  time.Time // before that lies the made-up past
	stacks []campusStack
	power  *rapl.Mock
	watts  float64      // -mock-watts
	now    campusSecond // what runs until the next Read
	sym    *symbol.Static
	who    processes

	requests bool // serve -requests
	xray     bool // serve -xray
}

const (
	campusWatts = 15.6 // with Search on Naive
	campusIdle  = 3.6
	campusCPUs  = 8
	// campusSamples is how many samples a second these CPUs would have: they are not all busy.
	campusSamples = 74 * campusCPUs
	campusPast    = 48 * time.Hour // how much past it makes up: two nights
)

type campusStack struct {
	program int // in campusPrograms, also its cgroup
	watts   float64
	when    func(time.Time) float64 // how much of it runs then; nil = as much as the day's visitors
	user    []uint64                // leaf first
	kernel  []uint64
	pages   []campusShare
}

// campusShare is how much of a stack runs for one page, and when.
type campusShare struct {
	tag  uint32      // 0 = for no page, else 2 + its number in campusPages
	step attrib.Step // 0 without serve -xray
	part float64
}

// campusPages are the requests to its two web servers, how many there are in a second, and how
// long they work on an answer. Caddy passes those of the college's site on and has a second site
// with files.
var campusPages = []struct {
	program            int
	method, host, path string
	perSecond          uint64
	ms                 float64
	frames             *regexp.Regexp // in the stacks that run for it
}{
	{0, "GET", "campus.example", "/", 9, 4, regexp.MustCompile(`noticeBoard`)},
	{0, "GET", "campus.example", "/search", 6, 90, regexp.MustCompile(`\.search`)},
	{0, "POST", "campus.example", "/attendance/checkin", 4, 3, regexp.MustCompile(`checkIn`)},
	{0, "POST", "campus.example", "/login", 2, 60, regexp.MustCompile(`login`)},
	{0, "GET", "campus.example", "/reports/college", 1, 130, regexp.MustCompile(`collegeReport`)},
	{1, "GET", "campus.example", "/", 9, 5, regexp.MustCompile(`reverseproxy|encode`)},
	{1, "GET", "campus.example", "/search", 6, 91, regexp.MustCompile(`reverseproxy|encode`)},
	{1, "POST", "campus.example", "/attendance/checkin", 4, 4, regexp.MustCompile(`reverseproxy|encode`)},
	{1, "POST", "campus.example", "/login", 2, 61, regexp.MustCompile(`reverseproxy|encode`)},
	{1, "GET", "campus.example", "/reports/college", 1, 131, regexp.MustCompile(`reverseproxy|encode`)},
	{1, "GET", "docs.campus.example", "/timetable/{id}", 5, 2, regexp.MustCompile(`fileserver|encode`)},
	{1, "GET", "docs.campus.example", "/handbook.pdf", 2, 6, regexp.MustCompile(`fileserver`)},
}

// campusBeside is what other goroutines of the two servers do meanwhile: the page that was last,
// and for how long after it began, or after its answer.
var campusBeside = []struct {
	program int
	page    int // in campusPages
	flags   attrib.Step
	ms      float64
	frames  *regexp.Regexp
}{
	{0, 0, attrib.StepAnswered, 30, regexp.MustCompile(`compressAll`)}, // it packs the notice board for the next visitor
	{0, 1, 0, 30, regexp.MustCompile(`compressAll`)},                   // now and then, a search begins meanwhile
	{0, 1, 0, 90, regexp.MustCompile(`gcBgMarkWorker`)},                // a search leaves the most garbage
	{1, 6, 0, 91, regexp.MustCompile(`gcBgMarkWorker`)},
}

var campusPrograms = []struct {
	pid        uint32
	comm, file string
	service    service.Service
}{
	{1204, "oncampus", "/usr/local/bin/oncampus", service.Service{Name: "oncampus.service", Kind: service.Systemd, Cgroup: "/system.slice/oncampus.service"}},
	{871, "caddy", "/usr/bin/caddy", service.Service{Name: "caddy.service", Kind: service.Systemd, Cgroup: "/system.slice/caddy.service"}},
	{903, "postgres", "/usr/lib/postgresql/17/bin/postgres", service.Service{Name: "postgresql.service", Kind: service.Systemd, Cgroup: "/system.slice/postgresql.service"}},
	{1511, "redis-server", "/usr/local/bin/redis-server", service.Service{Name: "redis", Kind: service.Container, Cgroup: "/system.slice/docker-redis.scope"}},
	{36, "kworker/2:1", "", service.Service{Name: "/", Kind: service.Cgroup, Cgroup: "/"}},
	{312, "systemd-journal", "/usr/lib/systemd/systemd-journald", service.Service{Name: "systemd-journald.service", Kind: service.Systemd, Cgroup: "/system.slice/systemd-journald.service"}},
	{733, "node_exporter", "/usr/bin/node_exporter", service.Service{Name: "node_exporter.service", Kind: service.Systemd, Cgroup: "/system.slice/node_exporter.service"}},
	{640, "ecobpf", "/usr/local/bin/ecobpf", service.Service{Name: "ecobpf.service", Kind: service.Systemd, Cgroup: "/system.slice/ecobpf.service"}},
	{48211, "restic", "/usr/bin/restic", service.Service{Name: "restic-backup.service", Kind: service.Systemd, Cgroup: "/system.slice/restic-backup.service"}},
	{51990, "kworkerd", "/tmp/.cache-x/kworkerd", service.Service{Name: "/", Kind: service.Cgroup, Cgroup: "/"}},
}

// campusFrames are the stacks, root first. "@" is On Campus's own code, "web|" and "caddy|"
// stand for the net/http frames above every handler.
func campusFrames(d *campusDay) []struct {
	program int
	watts   float64
	when    func(time.Time) float64
	frames  string
} {
	const (
		naive = "web|@web.(*Server).search|@search.rankNaive"
		words = naive + "|@search.Tokenize"
		quick = "web|@web.(*Server).search|@search.rankOptimized"
		sheet = "web|@web.(*Server).collegeReport|@report.buildRowByRow"
		query = "|database/sql.(*DB).QueryContext|modernc.org/sqlite/lib._sqlite3VdbeExec"
		sql   = "main|PostmasterMain|ServerLoop|BackendMain|PostgresMain|exec_simple_query|PortalRun|standard_ExecutorRun"
	)
	return []struct {
		program int
		watts   float64
		when    func(time.Time) float64
		frames  string
	}{
		{0, 0.41, d.naive, naive},
		{0, 1.02, d.naive, words},
		{0, 0.96, d.naive, words + "|strings.FieldsFunc"},
		{0, 0.29, d.naive, words + "|strings.FieldsFunc|runtime.growslice"},
		{0, 0.74, d.naive, words + "|strings.ToLower"},
		{0, 0.38, d.naive, words + "|strings.ToLower|runtime.mallocgc"},
		{0, 0.62, d.naive, naive + "|runtime.mapassign_faststr"},
		{0, 0.21, d.naive, naive + "|runtime.mapassign_faststr|runtime.mallocgc"},
		{0, 0.47, d.naive, naive + "|runtime.mapaccess2_faststr"},
		{0, 0.22, d.naive, naive + "|@search.termScore"},
		{0, 0.18, d.naive, naive + "|math.Log"},
		{0, 0.16, d.naive, naive + "|sort.Slice"},
		{0, 0.24, d.optimized, quick},
		{0, 0.19, d.optimized, quick + "|runtime.mapaccess2_faststr"},
		{0, 0.03, nil, "web|@web.(*Server).search"},
		{0, 0.27, nil, "web|@web.(*Server).search|@web.(*Server).render|html/template.(*Template).ExecuteTemplate"},
		{0, 0.16, nil, "web|@web.(*Server).search|net/http.(*response).Write|[kernel]"},
		{0, 0.10, d.reports, sheet},
		{0, 0.40, d.reports, sheet + "|@report.studentRows" + query},
		{0, 0.09, d.reports, sheet + "|@report.studentRows" + query + "|modernc.org/sqlite/lib._sqlite3BtreeNext"},
		{0, 0.17, d.reports, sheet + "|@report.dayRows" + query},
		{0, 0.06, d.reports, "web|@web.(*Server).collegeReport|@web.courseChart"},
		{0, 0.74, nil, "web|@web.(*Server).login|@auth.LoginWith|@auth.checkPassword|golang.org/x/crypto/bcrypt.CompareHashAndPassword|golang.org/x/crypto/blowfish.encryptBlock"},
		{0, 0.15, nil, "web|@web.(*Server).noticeBoard|@notices.latestPrecompress" + query},
		{0, 0.09, nil, "web|@web.(*Server).noticeBoard|@web.(*Server).render|html/template.(*Template).ExecuteTemplate"},
		{0, 0.10, nil, "web|@web.(*Server).checkIn|@attendance.checkInStandard" + query},
		{0, 0.22, nil, "runtime.goexit|runtime.gcBgMarkWorker|runtime.gcDrain"},
		{0, 0.27, nil, "runtime.goexit|runtime.gcBgMarkWorker|runtime.gcDrain|runtime.scanobject"},
		{0, 0.29, nil, "runtime.goexit|@spare.start.func1|@notices.latestPrecompress.func1|@notices.compressAll|compress/flate.(*compressor).deflate"},
		{0, 0.21, nil, "runtime.mcall|runtime.park_m|runtime.schedule|runtime.findRunnable"},
		{0, 0.05, nil, "runtime.goexit|net/http.(*Server).Serve.gowrap3|net/http.(*conn).serve|net/http.(*conn).readRequest"},
		{1, 0.26, nil, "caddy|github.com/caddyserver/caddy/v2/modules/caddyhttp/reverseproxy.(*Handler).ServeHTTP|net/http.(*Transport).RoundTrip"},
		{1, 0.41, nil, "caddy|github.com/caddyserver/caddy/v2/modules/caddyhttp/reverseproxy.(*Handler).ServeHTTP|io.copyBuffer|[kernel]"},
		{1, 0.21, nil, "caddy|github.com/caddyserver/caddy/v2/modules/caddyhttp/encode.(*Encode).ServeHTTP|compress/flate.(*compressor).deflate"},
		{1, 0.19, nil, "caddy|github.com/caddyserver/caddy/v2/modules/caddyhttp/fileserver.(*FileServer).ServeHTTP|[kernel]"},
		{1, 0.15, nil, "runtime.goexit|runtime.gcBgMarkWorker|runtime.gcDrain"},
		{2, 0.33, nil, sql + "|ExecAgg|bpcharlen"},
		{2, 0.22, nil, sql + "|ExecAgg|LookupTupleHashEntry"},
		{2, 0.23, nil, sql + "|SeqNext|heap_getnextslot"},
		{2, 0.10, nil, "main|PostmasterMain|[kernel]"},
		{3, 0.21, nil, "main|aeMain|readQueryFromClient|[kernel]"},
		{3, 0.11, nil, "main|aeMain|writeToClient|[kernel]"},
		{4, 0.22, nil, "[kernel]"},
		{5, 0.06, nil, "[unknown] systemd-journald+0x2f310"},
		{6, 0.05, nil, "runtime.goexit|net/http.(*conn).serve|net/http.HandlerFunc.ServeHTTP|github.com/prometheus/client_golang/prometheus/promhttp.HandlerFor.func1"},
		{7, 0.05, always, "runtime.main|main.main|main.run|main.runServe|main.collect"},
		{8, 4.9, between(2, 0, 11), "runtime.main|main.main|main.backup|crypto/sha256.block"},
		{9, 4.15, d.stranger, "[unknown] kworkerd+0x41a0"},
	}
}

func always(time.Time) float64 { return 1 }

// between is a time of the day: true for that many minutes.
func between(hour, minute, length int) func(time.Time) float64 {
	return func(t time.Time) float64 {
		if m := 60*(t.Hour()-hour) + t.Minute() - minute; m >= 0 && m < length {
			return 1
		}
		return 0
	}
}

// sharesOf splits a stack among the pages it runs for, by how often they are asked for.
func (d *campusDay) sharesOf(program int, frames string) []campusShare {
	var shares []campusShare
	add := func(page int, flags attrib.Step, ms, part float64) {
		if !d.xray {
			shares = append(shares, campusShare{uint32(2 + page), 0, part})
			return
		}
		for n := 1; ; n++ { // it works evenly all the time
			from, to := attrib.StepTime(n)
			end := min(milliseconds(to), ms)
			shares = append(shares, campusShare{uint32(2 + page), flags | attrib.Step(n), part * (end - milliseconds(from)) / ms})
			if end == ms {
				return
			}
		}
	}
	for i, p := range campusPages {
		if d.requests && p.program == program && p.frames.MatchString(frames) {
			add(i, 0, p.ms, float64(p.perSecond))
		}
	}
	for _, b := range campusBeside {
		if d.xray && b.program == program && b.frames.MatchString(frames) {
			add(b.page, b.flags|attrib.StepBeside, b.ms, 1)
		}
	}
	if shares == nil {
		return []campusShare{{0, 0, 1}}
	}
	var all float64
	for _, s := range shares {
		all += s.part
	}
	for i := range shares {
		shares[i].part /= all
	}
	return shares
}

func milliseconds(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// newCampusDay starts the day. watts is -mock-watts, requests is -requests, xray is -xray.
func newCampusDay(began time.Time, watts float64, requests, xray bool) (*campusDay, error) {
	d := &campusDay{began: began, watts: watts, requests: requests, xray: xray}
	const app = "github.com/AkileshD/Eco-BPF-real-/demo/app/"
	replace := strings.NewReplacer("@", app,
		"web|", "runtime.goexit|net/http.(*Server).Serve.gowrap3|net/http.(*conn).serve|net/http.serverHandler.ServeHTTP|net/http.(*ServeMux).ServeHTTP|net/http.HandlerFunc.ServeHTTP|",
		"caddy|", "runtime.goexit|net/http.(*Server).Serve.gowrap3|net/http.(*conn).serve|net/http.serverHandler.ServeHTTP|github.com/caddyserver/caddy/v2/modules/caddyhttp.(*Server).ServeHTTP|github.com/caddyserver/caddy/v2/modules/caddyhttp.HandlerFunc.ServeHTTP|")
	type function struct {
		program int
		name    string
	}
	numbers := map[function]uint64{} // their addresses
	var syms []symbol.StaticSym
	for _, s := range campusFrames(d) {
		c := campusStack{program: s.program, watts: s.watts, when: s.when, pages: d.sharesOf(s.program, s.frames)}
		for _, f := range strings.Split(replace.Replace(s.frames), "|") {
			if f == attrib.KernelFrame {
				c.kernel = []uint64{0xffffffff81000100}
				continue
			}
			k := function{s.program, f}
			n, known := numbers[k]
			if !known {
				n = 0x10000 + 0x100*uint64(len(numbers))
				numbers[k] = n
				syms = append(syms, symbol.StaticSym{Addr: n, Size: 0x100, Name: f, Module: campusPrograms[s.program].file})
			}
			c.user = append([]uint64{n + 0x10}, c.user...)
		}
		d.stacks = append(d.stacks, c)
	}
	d.sym = symbol.NewStatic(syms)
	byPID := map[uint32]int{}
	for i, p := range campusPrograms {
		byPID[p.pid] = i
	}
	d.who = processes{
		comm:     func(pid uint32) string { return campusPrograms[byPID[pid]].comm },
		file:     func(pid uint32) string { return campusPrograms[byPID[pid]].file },
		services: func(id uint64) service.Service { return campusPrograms[id].service },
		log:      &proclog.Log{},
	}
	var err error
	d.now = d.at(began)
	d.power, err = rapl.NewMock(rapl.MockConfig{Watts: d.now.watts})
	return d, err
}

// campusSecond is what runs at one moment.
type campusSecond struct {
	watts   float64 // of the whole processor
	records []sampler.Record
}

func (d *campusDay) at(t time.Time) campusSecond {
	now := campusSecond{watts: campusIdle}
	s := float64(t.UnixMilli()) / 1000
	for i, st := range d.stacks {
		runs := d.visitors(t)
		if st.when != nil {
			runs = st.when(t)
		}
		// Nothing on a real machine is steady. Every program has its own rhythm.
		p := float64(st.program + 1)
		runs *= 1 + 0.07*math.Sin(s/(5+p)+p) + 0.05*math.Sin(s/1.7+3*p) + 0.03*math.Sin(s/2.3+float64(i))
		if w := st.watts * runs; w > 0 {
			now.watts += w
			prog := campusPrograms[st.program]
			for _, p := range st.pages {
				now.records = append(now.records, sampler.Record{Sample: attrib.Sample{TGID: prog.pid, PID: prog.pid, CgroupID: uint64(st.program),
					User: st.user, Kernel: st.kernel, Weight: uint64(w * p.part * 1e9), Tag: p.tag, Step: p.step}})
			}
		}
	}
	for i := range now.records {
		s := &now.records[i].Sample
		s.Count = 1 + uint64(float64(s.Weight)/1e9/(now.watts-campusIdle)*campusSamples)
	}
	now.watts *= d.watts / campusWatts
	return now
}

// visitors is how busy the college is: as in the table above while the agent runs, and in the
// made-up past a normal day with a morning and an afternoon.
func (d *campusDay) visitors(t time.Time) float64 {
	if !t.Before(d.began) {
		return 1
	}
	hour := float64(t.Hour()) + float64(t.Minute())/60
	return 0.1 + 0.9*math.Exp(-(hour-11.2)*(hour-11.2)/7) + 0.6*math.Exp(-(hour-15)*(hour-15)/5)
}

func (d *campusDay) naive(t time.Time) float64 {
	if t.Before(d.began) || t.Minute()%10 < 5 {
		return 0
	}
	return 1
}

func (d *campusDay) optimized(t time.Time) float64 { return d.visitors(t) * (1 - d.naive(t)) }

// reports: somebody asks for the report of the whole college, again and again, at 07:34.
func (d *campusDay) reports(t time.Time) float64 {
	return d.visitors(t) + 9*between(7, 34, 4)(t)
}

// stranger ran only in the last night of the past.
func (d *campusDay) stranger(t time.Time) float64 {
	if d.began.Sub(t) > 24*time.Hour || !t.Before(d.began) {
		return 0
	}
	return between(3, 12, 46)(t)
}

// Read implements sampler.Sampler. It says what ran since the last one, and sets what runs
// until the next one with the power for it, so that energy and samples fit together.
func (d *campusDay) Read() (sampler.Batch, error) {
	b := sampler.Batch{Records: d.now.records}
	d.now = d.at(time.Now())
	d.power.SetWatts(d.now.watts)
	for cpu := range campusCPUs {
		b.CPUs = append(b.CPUs, sampler.CPUStats{CPU: cpu, Samples: campusSamples / campusCPUs, Idle: 99 - campusSamples/campusCPUs})
	}
	b.Requests = d.asked(1)
	return b, nil
}

// asked lists what is asked for in some seconds, nil if nobody looks at requests.
func (d *campusDay) asked(seconds uint64) []gohttp.Request {
	if !d.requests {
		return nil
	}
	requests := []gohttp.Request{}
	for i, p := range campusPages {
		requests = append(requests, gohttp.Request{TGID: campusPrograms[p.program].pid, Tag: uint32(2 + i),
			Method: p.method, Host: p.host, Path: p.path, Count: p.perSecond * seconds})
	}
	return requests
}

func (d *campusDay) Event() sampler.Event { return sampler.EventCycles }

func (d *campusDay) CPUs() []int { return []int{0, 1, 2, 3, 4, 5, 6, 7} }

func (d *campusDay) Close() error { return nil }

// remember writes the made-up past from one time to another into a history.
func (d *campusDay) remember(h *export.History, from, to time.Time) error {
	h.NoSync = true
	defer func() { h.NoSync = false }()
	const step = time.Minute
	for t := from.Truncate(step); t.Before(to); t = t.Add(step) {
		now := d.at(t)
		b := sampler.Batch{Records: now.records}
		for i := range b.Records {
			b.Records[i].Sample.Count *= uint64(step / time.Second)
		}
		idle := campusIdle * d.watts / campusWatts
		res := energy.Compute(energy.Input{Start: t, End: t.Add(step), PackageUJ: uint64(now.watts * step.Seconds() * 1e6),
			IdleWatts: idle, Samples: b.Samples()}, d.sym, d.who.comm, energy.Options{})
		meta := export.Meta{Seq: 1, End: t.Add(step), Dt: step, Event: d.Event().String(), Source: d.power.Name(), CPUs: campusCPUs,
			IdleWatts: idle, Health: api.Health{CPUSamples: 5920}, Services: d.who.services, File: d.who.file, Requests: d.asked(uint64(step / time.Second))}
		if err := h.Export(meta, res); err != nil {
			return err
		}
	}
	return nil
}
