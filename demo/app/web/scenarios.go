package web

import (
	"github.com/AkileshD/Eco-BPF-real-/demo/app/search"
	"github.com/AkileshD/Eco-BPF-real-/demo/loadgen/load"
)

// scenario is a ready-made day at the college for the Staff Room: who is online, what
// they do, and how hard. Playing one sets the built-in load and two knobs (result
// count, report size) and starts the load. It never changes which version of a
// feature runs: that is the presenter's move, so the audience sees one change at a
// time.
type scenario struct {
	Name          string   `json:"name"`
	Label         string   `json:"label"`
	About         string   `json:"about"`
	Users         int      `json:"users"`
	Rate          float64  `json:"rate"` // requests a second, 0 = as fast as they can
	Mix           load.Mix `json:"-"`
	Limit         int      `json:"limit"`
	CourseReports bool     `json:"course_reports"`
	Busiest       string   `json:"busiest"` // the feature that gets the most traffic
}

// scenarios, from calm to rush. The rates keep a laptop responsive with the
// energy-redundant versions on; "Exam results day" has no limit on purpose.
var scenarios = []scenario{
	{Name: "quiet", Label: "Quiet night", About: "A few students reading notices and searching notes.",
		Users: 2, Rate: 5, Mix: load.Mix{Notices: 3, Search: 1}, Limit: search.DefaultLimit, Busiest: EndpointNotices},
	{Name: "rollcall", Label: "Morning roll call", About: "Everyone checks in to their first class.",
		Users: 24, Rate: 150, Mix: load.Mix{Notices: 1, Login: 2, Attendance: 6}, Limit: search.DefaultLimit, Busiest: EndpointAttendance},
	{Name: "library", Label: "Library hour", About: "Students hunting for lecture notes before a test.",
		Users: 16, Rate: 120, Mix: load.Mix{Notices: 1, Search: 8}, Limit: 50, Busiest: EndpointSearch},
	{Name: "admissions", Label: "Admissions open", About: "New applicants refresh the notice board for news.",
		Users: 32, Rate: 200, Mix: load.Mix{Notices: 7, Login: 1, Search: 2}, Limit: search.DefaultLimit, Busiest: EndpointNotices},
	{Name: "review", Label: "Attendance review", About: "Teachers pull course reports to find students short of 75%.",
		Users: 8, Rate: 20, Mix: load.Mix{Notices: 1, Report: 5}, Limit: search.DefaultLimit, CourseReports: true, Busiest: EndpointReport},
	{Name: "semester", Label: "Semester start", About: "A bit of everything: logins, check-ins, searches and reports.",
		Users: 32, Rate: 200, Mix: load.Mix{Notices: 2, Login: 2, Search: 4, Attendance: 3, Report: 1}, Limit: search.DefaultLimit, Busiest: EndpointSearch},
	{Name: "results", Label: "Exam results day", About: "Everyone logs in at once to see the results notice. No rate limit.",
		Users: 48, Rate: 0, Mix: load.Mix{Notices: 4, Login: 5, Search: 1}, Limit: search.DefaultLimit, Busiest: EndpointLogin},
}

func findScenario(name string) (scenario, bool) {
	for _, sc := range scenarios {
		if sc.Name == name {
			return sc, true
		}
	}
	return scenario{}, false
}
