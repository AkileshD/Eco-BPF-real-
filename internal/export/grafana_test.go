package export

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The Grafana page (deploy/grafana.json) asks Prometheus for names that Metrics writes. If a
// metric or a label is renamed here, the page would only show empty panels.
func TestGrafanaPage(t *testing.T) {
	file, err := os.ReadFile("../../deploy/grafana.json")
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Panels []struct {
			Title, Description string
			Targets            []struct{ Expr string }
		}
	}
	if err := json.Unmarshal(file, &page); err != nil {
		t.Fatal(err)
	}
	labels := map[string][]string{} // of each metric
	for _, m := range totalMetrics {
		labels["ecobpf_"+m[0]+"_total"] = []string{"node", "source"}
	}
	for _, m := range tableMetrics {
		labels["ecobpf_"+m.name+"_total"] = append([]string{"node", "source"}, m.labels...)
	}
	var (
		metric   = regexp.MustCompile(`(\w+)\{([^}]*)\}`)
		selector = regexp.MustCompile(`(\w+)(=~|!~|!=|=)"`)
		groups   = regexp.MustCompile(`by \(([^)]*)\)`)
	)
	if len(page.Panels) < 4 {
		t.Fatalf("%d panels", len(page.Panels))
	}
	for _, p := range page.Panels {
		if p.Description == "" {
			t.Errorf("%s: no description", p.Title)
		}
		for _, q := range p.Targets {
			used := metric.FindAllStringSubmatch(q.Expr, -1)
			if len(used) == 0 {
				t.Errorf("%s: no metric in %s", p.Title, q.Expr)
			}
			for _, m := range used {
				has, ok := labels[m[1]]
				if !ok {
					t.Errorf("%s: there is no metric %s", p.Title, m[1])
					continue
				}
				wants := strings.Split(groups.FindStringSubmatch(q.Expr)[1], ", ")
				for _, s := range selector.FindAllStringSubmatch(m[2], -1) {
					wants = append(wants, s[1])
				}
				if !slices.Contains(wants, "node") {
					t.Errorf("%s does not say which machine it is about", p.Title)
				}
				for _, w := range wants {
					if made := strings.Contains(q.Expr, `label_replace(`) && w == "watts"; !made && !slices.Contains(has, w) {
						t.Errorf("%s: %s has no label %s", p.Title, m[1], w)
					}
				}
				if len(has) > 2 && !strings.Contains(p.Title, "Estimated") {
					t.Errorf("%q does not say that this is an estimate", p.Title)
				}
			}
		}
	}
}
