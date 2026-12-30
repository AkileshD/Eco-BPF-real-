package export

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/endpoint"
	"github.com/AkileshD/Eco-BPF-real-/internal/energy"
)

// Metrics is the Exporter for Prometheus (S31). It serves counters of joules in the text
// format that Prometheus reads. How fast a counter grows is watts.
//
// Prometheus keeps a time series for every name it ever sees, so there must not be one for
// every function of the machine. Once a minute, each table picks the names that used the
// most, and only those get a counter. Everything else counts in the row [other], so the rows
// of a table always grow by exactly the energy of what ran.
type Metrics struct {
	mu      sync.Mutex
	marks   string // the labels on every row: node="victus",source="package-0"
	node    string
	totals  [6]float64 // in the order of totalMetrics
	tables  [5]*table  // in the order of tableMetrics
	paged   bool       // the agent tells requests apart, so there is a table of pages
	servers map[uint32]names
	picked  time.Time
}

// totalMetrics are the counters without names.
var totalMetrics = [6][2]string{
	{"package_joules", "Energy of the CPU package, from RAPL."},
	{"idle_joules", "The part of the package energy that the machine uses at rest: calibrated idle power x time."},
	{"active_joules", "The package energy above idle. It is what the tables below split up."},
	{"unattributed_joules", "Active energy of intervals without samples, so it is in no table."},
	{"samples", "Stacks sampled while a CPU was not idle."},
	{"samples_dropped", "Samples lost because the eBPF map was full."},
}

// tableMetrics are the counters with names. The pages come last, and have a second counter.
var tableMetrics = [5]struct {
	name, help string
	labels     []string
}{
	{"service_joules", "Estimated energy per container, pod and systemd service.", []string{"service", "service_kind"}},
	{"program_joules", "Estimated energy per program.", []string{"comm", "service"}},
	{"function_self_joules", "Estimated energy per function, without what it calls.", []string{"function", "comm", "service"}},
	{"endpoint_joules", "Estimated energy per request handler. [no request] is all work outside of them.", []string{"endpoint", "comm", "service"}},
	{"page_joules", "Estimated energy per page of the Go web servers. [no page] is all other work.", []string{"site", "method", "path", "comm", "service"}},
}

// pageRequests is the second counter of a page. The first divided by it is the energy of one
// request.
var pageRequests = [2]string{"page_requests", "Requests per page of the Go web servers."}

// NewMetrics returns the Exporter of the machine called node. Its tables pick the top names
// that use the most, and never have more than twice as many rows, plus [other].
func NewMetrics(node string, top int) *Metrics {
	m := &Metrics{node: node, servers: map[uint32]names{}}
	for i := range m.tables {
		m.tables[i] = &table{top: top, rows: map[names]*row{}, minute: map[names]float64{}}
	}
	return m
}

// Name implements Exporter.
func (m *Metrics) Name() string { return "metrics" }

// Export implements Exporter.
func (m *Metrics) Export(meta Meta, res energy.Result) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.tables[0].minute) > 0 && meta.End.Sub(m.picked) >= time.Minute { // at first, right after the first interval
		m.picked = meta.End
		for _, t := range m.tables {
			t.pick(meta.End)
		}
	}
	m.marks = labels([]string{"node", "source"}, m.node, meta.Source)
	for i, v := range [6]float64{res.PackageJ, res.IdleJ, res.ActiveJ, res.UnattributedJ, float64(meta.Health.CPUSamples), float64(meta.Health.Dropped)} {
		m.totals[i] += v
	}

	services, programs, functions, endpoints, pages := m.tables[0], m.tables[1], m.tables[2], m.tables[3], m.tables[4]
	program := make(map[uint32]names, len(res.Processes)) // comm and service
	for _, p := range res.Processes {
		s := meta.Services.Of(p.CgroupID)
		program[p.PID] = names{p.Comm, s.Name}
		services.add(names{s.Name, s.Kind}, p.EnergyJ, 0)
		programs.add(program[p.PID], p.EnergyJ, 0)
	}
	for _, r := range res.Rows {
		functions.add(names{r.Function, program[r.PID][0], program[r.PID][1]}, r.SelfJ, 0)
	}
	for _, s := range res.Report.Stacks {
		name := names{"[no request]"}
		if handler, ok := endpoint.Default.Handler(s.Frames); ok {
			name = names{endpoint.Label(handler), program[s.TGID][0], program[s.TGID][1]}
		}
		endpoints.add(name, s.EnergyUJ/1e6, 0)
	}
	if meta.Requests == nil {
		return nil
	}
	m.paged = true
	if len(m.servers) > 10_000 { // months of a server that starts again and again
		clear(m.servers)
	}
	rest := res.ActiveJ - res.UnattributedJ
	for _, r := range requestsOf(meta.Requests, res.Report) {
		rest -= r.EnergyJ
		if by, ok := program[r.TGID]; ok {
			m.servers[r.TGID] = by
		}
		// A server can answer without getting a sample. Its name is then the one it had before.
		if by, ok := m.servers[r.TGID]; r.Other || !ok {
			pages.other.add(r.EnergyJ, r.Count)
		} else {
			pages.add(names{r.Host, r.Method, r.Path, by[0], by[1]}, r.EnergyJ, r.Count)
		}
	}
	pages.add(names{"[no page]"}, max(0, rest), 0) // not -1e-17
	return nil
}

// stay is how long a name keeps its row after it was picked for the last time, so that a
// graph has no holes.
const stay = 10 * time.Minute

// names are the label values of a row. The ones that a table does not need are "".
type names [5]string

// table is a set of counters that stays small.
type table struct {
	top    int
	rows   map[names]*row
	other  row               // all names without a row
	minute map[names]float64 // joules of every name since the last pick
}

type row struct {
	joules   float64
	requests uint64 // only of a page
	until    time.Time
}

func (r *row) add(joules float64, requests uint64) {
	r.joules += joules
	r.requests += requests
}

func (t *table) add(n names, joules float64, requests uint64) {
	t.minute[n] += joules
	r := t.rows[n]
	if r == nil {
		r = &t.other
	}
	r.add(joules, requests)
}

// pick gives the names that used the most since the last pick a row, and takes the rows
// away that have not been picked for a while. A row starts at 0: what its name used before
// is in [other].
func (t *table) pick(now time.Time) {
	most := slices.SortedFunc(maps.Keys(t.minute), func(a, b names) int {
		return cmp.Or(cmp.Compare(t.minute[b], t.minute[a]), slices.Compare(a[:], b[:]))
	})
	for _, n := range most[:min(t.top, len(most))] {
		if t.rows[n] == nil {
			t.rows[n] = &row{}
		}
		t.rows[n].until = now.Add(stay)
	}
	newest := slices.SortedFunc(maps.Keys(t.rows), func(a, b names) int {
		return cmp.Or(t.rows[b].until.Compare(t.rows[a].until), slices.Compare(a[:], b[:]))
	})
	for i, n := range newest {
		if i >= 2*t.top || t.rows[n].until.Before(now) {
			delete(t.rows, n)
		}
	}
	clear(t.minute)
}

// ServeHTTP answers Prometheus.
func (m *Metrics) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Write(m.text()) // an error means that the client went away
}

// text is the answer: https://prometheus.io/docs/instrumenting/exposition_formats/
func (m *Metrics) text() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	var b bytes.Buffer
	if m.marks == "" {
		return nil // no interval yet
	}
	line := func(metric, extra string, v float64) {
		fmt.Fprintf(&b, "ecobpf_%s_total{%s%s} %s\n", metric, m.marks, extra, strconv.FormatFloat(v, 'g', -1, 64))
	}
	head := func(metric, help string) {
		fmt.Fprintf(&b, "# HELP ecobpf_%s_total %s\n# TYPE ecobpf_%s_total counter\n", metric, help, metric)
	}
	for i, metric := range totalMetrics {
		head(metric[0], metric[1])
		line(metric[0], "", m.totals[i])
	}
	rows := func(t *table, metric, help string, keys []string, value func(r *row) float64) {
		head(metric, help)
		for _, n := range slices.SortedFunc(maps.Keys(t.rows), func(a, b names) int { return slices.Compare(a[:], b[:]) }) {
			line(metric, ","+labels(keys, n[:]...), value(t.rows[n]))
		}
		line(metric, ","+labels(keys[:1], "[other]"), value(&t.other))
	}
	joules := func(r *row) float64 { return r.joules }
	for i, metric := range tableMetrics[:4] {
		rows(m.tables[i], metric.name, metric.help, metric.labels, joules)
	}
	if pages := tableMetrics[4]; m.paged {
		rows(m.tables[4], pages.name, pages.help, pages.labels, joules)
		rows(m.tables[4], pageRequests[0], pageRequests[1], pages.labels, func(r *row) float64 { return float64(r.requests) })
	}
	return b.Bytes()
}

// labels writes name="value" pairs.
func labels(keys []string, values ...string) string {
	var pairs []string
	for i, k := range keys {
		v := strings.ToValidUTF8(values[i], "\uFFFD")
		pairs = append(pairs, k+`="`+strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(v)+`"`)
	}
	return strings.Join(pairs, ",")
}
