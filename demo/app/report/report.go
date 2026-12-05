// Package report builds attendance reports for one class or the whole college.
//
// The hot function (heavy: many queries plus aggregation) ships in three compiled-in
// versions (see Variants), each in its own file and its own named function:
//   - buildRowByRow (build_rowbyrow.go): one query per student and per class day.
//   - buildBatched (build_batched.go): two aggregate queries for the whole scope.
//   - buildRebuildAll (build_rebuildall.go): buildBatched plus every course's report,
//     thrown away (energy-redundant).
//
// All of them return exactly the same Report.
package report

import (
	"database/sql"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/attendance"
)

// ShortageBelow is the attendance percentage under which a student is "in shortage"
// (barred from exams at most Indian colleges).
const ShortageBelow = 75.0

// Scope picks the report size: one course, or the whole college (CourseID 0).
type Scope struct {
	CourseID int
}

// BuildFunc is the signature every report-builder version implements.
type BuildFunc func(db *sql.DB, scope Scope) (Report, error)

// StudentRow is one student's attendance in one course.
type StudentRow struct {
	StudentID      int
	RollNo, Name   string
	Present, Total int
	Pct            float64
}

// CourseRow is one course's summary.
type CourseRow struct {
	attendance.Course
	AvgPct   float64 // mean of the students' percentages
	Shortage int     // students below ShortageBelow
}

// Day is the share of a class (or the college) present on one date.
type Day struct {
	Date           string
	Present, Total int
	Pct            float64
}

// Buckets are the histogram ranges of student percentages.
var Buckets = []string{"< 50%", "50–60%", "60–70%", "70–75%", "75–90%", "≥ 90%"}

// Report is one attendance report. Students is filled for a course report only.
type Report struct {
	Title     string
	Scope     Scope
	Courses   []CourseRow // one row (course report) or every course (college report)
	Students  []StudentRow
	Daily     []Day
	Histogram []int // len(Buckets): how many (student, course) pairs fall in each range
	AvgPct    float64
	Shortage  int
	Pairs     int // (student, course) pairs counted
}

// scopeCourses returns the courses a report covers and its title, in the order every
// builder walks them (by course code).
func scopeCourses(db *sql.DB, scope Scope) ([]attendance.Course, string, error) {
	if scope.CourseID == 0 {
		all, err := attendance.Courses(db)
		return all, "College attendance report", err
	}
	c, err := attendance.GetCourse(db, scope.CourseID)
	if err != nil {
		return nil, "", err
	}
	return []attendance.Course{c}, c.Code + " " + c.Title + ": attendance report", nil
}

// addCourse adds one course's students to r. Every builder calls it with the
// students in roll-number order, so the floating-point sums come out identical.
func (r *Report) addCourse(c attendance.Course, students []StudentRow, pctSum *float64) {
	row := CourseRow{Course: c}
	var sum float64
	for _, s := range students {
		sum += s.Pct
		r.Histogram[bucket(s.Pct)]++
		if s.Pct < ShortageBelow {
			row.Shortage++
		}
	}
	if len(students) > 0 {
		row.AvgPct = sum / float64(len(students))
	}
	*pctSum += sum
	r.Pairs += len(students)
	r.Shortage += row.Shortage
	r.Courses = append(r.Courses, row)
	if r.Scope.CourseID != 0 {
		r.Students = students
	}
}

// finish sets the overall average.
func (r *Report) finish(pctSum float64) {
	if r.Pairs > 0 {
		r.AvgPct = pctSum / float64(r.Pairs)
	}
}

func pct(n, total int) float64 {
	if total == 0 {
		return 0
	}
	return 100 * float64(n) / float64(total)
}

// bucket is the Histogram index for a percentage.
func bucket(p float64) int {
	switch {
	case p < 50:
		return 0
	case p < 60:
		return 1
	case p < 70:
		return 2
	case p < 75:
		return 3
	case p < 90:
		return 4
	}
	return 5
}
