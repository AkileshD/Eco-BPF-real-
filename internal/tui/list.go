package tui

import (
	"cmp"
	"slices"
	"strings"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

// The lists that the view can show. It has all of them all the time, so a key shows another
// one at once, also while it is paused.
const (
	functions = iota
	services
	pages
	kinds
)

// words says how a list is called: its key, what a row is, and what stands before the name.
var words = [kinds]struct{ key, one, many, before string }{
	functions: {"f", "function", "functions", "program"},
	services:  {"s", "service", "services", "kind"},
	pages:     {"p", "page", "pages", "program"},
}

// list is what uses the most energy, and why there is nothing if there is nothing.
type list struct {
	window api.Window
	rows   []row  // by energy descending
	count  int    // of all, also of those that are not in rows
	note   string // instead of rows
	rest   string // whose energy is in no row, whatever their number: "" = nobody's
}

type row struct {
	before, name     string
	energyJ, marginJ float64
}

func functionsOf(r api.FunctionsResponse) list {
	l := list{window: r.Window, count: r.Count}
	for _, f := range r.Functions {
		l.rows = append(l.rows, row{f.Comm, owner.Short(f.Function), f.SelfJ, f.SelfMarginJ})
	}
	return l
}

func servicesOf(r api.ServicesResponse) list {
	l := list{window: r.Window, count: r.Count}
	for _, s := range r.Services {
		if s.Name == "/" {
			s.Name = "/ (mostly the kernel's own threads)"
		}
		l.rows = append(l.rows, row{s.Kind, s.Name, s.EnergyJ, s.MarginJ})
	}
	return l
}

func pagesOf(r api.RequestsResponse) list {
	l := list{window: r.Window, rest: "for no page"}
	for _, s := range r.Servers {
		l.count += s.Count
		for _, p := range s.Pages {
			l.rows = append(l.rows, row{s.Comm, strings.TrimSpace(p.Method + " " + p.Host + p.Path), p.EnergyJ, p.MarginJ})
		}
	}
	slices.SortStableFunc(l.rows, func(a, b row) int { return cmp.Compare(b.energyJ, a.energyJ) })
	if len(l.rows) == 0 {
		l.note = "No request to a Go web server. Others, such as nginx, can't be told apart."
	}
	return l
}
