package export

import (
	"fmt"
	"math"
	"math/rand"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/service"
)

var promRow = regexp.MustCompile(`^(ecobpf_[a-z_]+_total)\{((?:[a-z_]+="(?:[^"\\\n]|\\[\\"n])*",?)+)\} (\S+)$`)

// scrape reads /metrics like Prometheus does: every row, by its name and labels.
func scrape(t *testing.T, m *Metrics) map[string]float64 {
	t.Helper()
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; version=0.0.4; charset=utf-8" {
		t.Fatalf("Content-Type %q", ct)
	}
	rows, typed := map[string]float64{}, ""
	for _, l := range strings.Split(strings.TrimSuffix(rec.Body.String(), "\n"), "\n") {
		if name, ok := strings.CutPrefix(l, "# TYPE "); ok {
			typed = strings.TrimSuffix(name, " counter")
			continue
		}
		if l == "" || strings.HasPrefix(l, "# HELP ") {
			continue
		}
		f := promRow.FindStringSubmatch(l)
		if f == nil || f[1] != typed {
			t.Fatalf("under # TYPE %s: %q", typed, l)
		}
		key := f[1] + "{" + f[2] + "}"
		if _, twice := rows[key]; twice {
			t.Fatalf("twice: %s", key)
		}
		v, err := strconv.ParseFloat(f[3], 64)
		if err != nil {
			t.Fatal(err)
		}
		rows[key] = v
	}
	return rows
}

// sum adds up the rows of a table.
func sum(rows map[string]float64, table string) (joules float64, n int) {
	for k, v := range rows {
		if strings.HasPrefix(k, "ecobpf_"+table+"_total{") {
			joules, n = joules+v, n+1
		}
	}
	return joules, n
}

var tableNames = []string{"service_joules", "program_joules", "function_self_joules", "endpoint_joules"}

// After the first interval has picked the names, the counters grow by what the API says.
func TestMetrics(t *testing.T) {
	m := NewMetrics("node1", 50)
	if rows := scrape(t, m); len(rows) != 0 {
		t.Errorf("before the first interval: %v", rows)
	}
	for seq := 1; seq <= 4; seq++ {
		if err := m.Export(resultOf(scriptedInput(seq))); err != nil {
			t.Fatal(err)
		}
	}
	rows, marks := scrape(t, m), `node="node1",source="script"`
	want := map[string]float64{
		"ecobpf_package_joules_total{" + marks + "}": 11 + 12 + 13 + 14,
		"ecobpf_idle_joules_total{" + marks + "}":    8,
		"ecobpf_active_joules_total{" + marks + "}":  42,
		"ecobpf_samples_total{" + marks + "}":        4 * 99,
	}
	last := Last(3 * time.Second) // the first interval went to [other]
	for _, s := range Services(scriptedRun(4), last, api.Filter{}, 0).Services {
		want[fmt.Sprintf(`ecobpf_service_joules_total{%s,service="%s",service_kind="%s"}`, marks, s.Name, s.Kind)] = s.EnergyJ
	}
	for _, f := range Functions(scriptedRun(4), last, api.Filter{}, nil, 0).Functions {
		want[fmt.Sprintf(`ecobpf_function_self_joules_total{%s,function="%s",comm="%s",service="%s"}`, marks, f.Function, f.Comm, f.Service.Name)] = f.SelfJ
	}
	want[`ecobpf_program_joules_total{`+marks+`,comm="webapp",service="web"}`] = want[`ecobpf_service_joules_total{`+marks+`,service="web",service_kind="container"}`]
	want[`ecobpf_endpoint_joules_total{`+marks+`,endpoint="main.handleLogin",comm="webapp",service="web"}`] = want[`ecobpf_service_joules_total{`+marks+`,service="web",service_kind="container"}`]
	want[`ecobpf_endpoint_joules_total{`+marks+`,endpoint="[no request]",comm="",service=""}`] = want[`ecobpf_service_joules_total{`+marks+`,service="busyloop.service",service_kind="systemd"}`]
	want[`ecobpf_service_joules_total{`+marks+`,service="[other]"}`] = 9
	for k, w := range want {
		if got, ok := rows[k]; !ok || !near(got, w) {
			t.Errorf("%s = %v (there: %v), want %v", k, got, ok, w)
		}
	}
	for _, table := range tableNames {
		if j, _ := sum(rows, table); !near(j, 42) {
			t.Errorf("%s adds up to %v J, want 42", table, j)
		}
	}
}

// Names come and go for three hours, many more than fit. A table never grows, its counters
// never go back, and every interval they grow by exactly the energy of what ran.
func TestMetricsStayBounded(t *testing.T) {
	const top = 20
	rng := rand.New(rand.NewSource(31))
	m := NewMetrics("n", top)
	before, most := map[string]float64{}, 0
	for seq := 1; seq <= 1080; seq++ { // 10 s each
		var samples []attrib.Sample
		for range 60 {
			age := seq / (1 + rng.Intn(200)) // new programs all the time, and some that stay
			samples = append(samples, attrib.Sample{TGID: uint32(1000*age + rng.Intn(40)), CgroupID: uint64(age), User: []uint64{uint64(rng.Intn(1e6)) << 12}, Weight: uint64(1 + rng.Intn(1000))})
		}
		n, pkg, idle, _ := scriptedInput(10 * seq)
		meta, res := resultOf(n, pkg, idle, samples)
		meta.Services = func(id uint64) service.Service { return service.Service{Name: fmt.Sprint("s", id), Kind: "pod"} }
		if err := m.Export(meta, res); err != nil {
			t.Fatal(err)
		}
		rows := scrape(t, m)
		for _, table := range tableNames {
			grown := 0.0
			for k, v := range rows {
				if strings.HasPrefix(k, "ecobpf_"+table) {
					if v < before[k] {
						t.Fatalf("interval %d: %s went back from %v to %v", seq, k, before[k], v)
					}
					grown += v - before[k]
				}
			}
			if math.Abs(grown-res.ActiveJ) > 1e-6*res.ActiveJ {
				t.Fatalf("interval %d: %s grew by %v J, want %v", seq, table, grown, res.ActiveJ)
			}
			if _, n := sum(rows, table); n > 2*top+1 {
				t.Fatalf("interval %d: %s has %d rows", seq, table, n)
			} else {
				most = max(most, n)
			}
		}
		for k := range before { // a name that comes back starts again at 0, like after a restart
			delete(before, k)
		}
		for k, v := range rows {
			before[k] = v
		}
	}
	if most < 2*top {
		t.Errorf("the fullest table had %d rows, so this test does not reach the limit", most)
	}
}

// The names that used the most always have a row, also when the table is full of old ones.
func TestPick(t *testing.T) {
	tab := &table{top: 2, rows: map[names]*row{}, minute: map[names]float64{}}
	now := t0
	round := func(joules map[string]float64) string {
		for n, j := range joules {
			tab.add(names{n}, j)
		}
		now = now.Add(time.Minute)
		tab.pick(now)
		var have []string
		for _, n := range []string{"a", "b", "c", "d", "e", "f"} {
			if tab.rows[names{n}] != nil {
				have = append(have, n)
			}
		}
		return strings.Join(have, "")
	}
	for i, step := range []struct {
		joules map[string]float64
		want   string
	}{
		{map[string]float64{"a": 3, "b": 2, "c": 1}, "ab"},
		{map[string]float64{"c": 3, "d": 2, "a": 1}, "abcd"},
		{map[string]float64{"e": 9, "c": 5, "a": 1}, "acde"}, // full: one of the two oldest goes
		{map[string]float64{"f": 1}, "cdef"},                 // a was picked in the first round only
	} {
		if got := round(step.joules); got != step.want {
			t.Errorf("round %d: rows %q, want %q", i+1, got, step.want)
		}
	}
	if c := tab.rows[names{"c"}].joules; c != 5 {
		t.Errorf("c has %v J, want 5: the first 4 J were before it was picked", c)
	}
	now = now.Add(stay)
	if got := round(map[string]float64{"b": 1}); got != "b" {
		t.Errorf("after a long pause: %q, want only b", got)
	}
}

func TestLabels(t *testing.T) {
	if got, want := labels([]string{"a", "b"}, "x\"y\\z\n", "\xff", "unused"), `a="x\"y\\z\n",b="`+"\uFFFD"+`"`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
