package web

import (
	"github.com/AkileshD/Eco-BPF-real-/demo/app/report"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/search"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
)

// Endpoints whose hot function has variants (the request counters Compare reads).
const (
	EndpointSearch = "search"
	EndpointReport = "report"
)

// Registry holds On Campus's swappable hot functions (the S8a seam): the search
// ranking and the report builder. Handlers read the active variant once per request,
// so a swap applies to the next request.
type Registry struct {
	Search *variant.Slot[search.RankFunc]
	Report *variant.Slot[report.BuildFunc]
}

// NewRegistry registers every compiled-in variant; the first of each is active
// (search: Naive, report: Row-by-row).
func NewRegistry() *Registry {
	return &Registry{
		Search: variant.NewSlot("search", "Search ranking", EndpointSearch, search.Variants()...),
		Report: variant.NewSlot("report", "Report builder", EndpointReport, report.Variants()...),
	}
}

// Switches lists the slots in the order the Staff Room shows them.
func (r *Registry) Switches() []variant.Switch { return []variant.Switch{r.Search, r.Report} }

// Switch returns the slot called name, or nil.
func (r *Registry) Switch(name string) variant.Switch {
	for _, s := range r.Switches() {
		if s.Name() == name {
			return s
		}
	}
	return nil
}
