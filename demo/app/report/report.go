// Package report builds attendance reports for one class or the whole college.
//
// Hot function: Build (heavy: many queries plus aggregation). S8b adds a Batched
// version behind a variant registry; every version has the BuildFunc signature.
package report

import (
	"database/sql"
	"sort"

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

// Build is the row-by-row builder: one query per student and one per class day, for
// every course in scope. It is the straightforward version, and the heavy one.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it
// (an inlined function is attributed to its caller).
//
//go:noinline
func Build(db *sql.DB, scope Scope) (Report, error) {
	r := Report{Scope: scope, Histogram: make([]int, len(Buckets))}
	var courses []attendance.Course
	if scope.CourseID == 0 {
		all, err := attendance.Courses(db)
		if err != nil {
			return r, err
		}
		courses = all
		r.Title = "College attendance report"
	} else {
		c, err := attendance.GetCourse(db, scope.CourseID)
		if err != nil {
			return r, err
		}
		courses = []attendance.Course{c}
		r.Title = c.Code + " " + c.Title + ": attendance report"
	}

	daily := map[string]*Day{}
	var pctSum float64
	for _, c := range courses {
		students, err := studentRows(db, c.ID)
		if err != nil {
			return r, err
		}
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
		pctSum += sum
		r.Pairs += len(students)
		r.Shortage += row.Shortage
		r.Courses = append(r.Courses, row)
		if scope.CourseID != 0 {
			r.Students = students
		}

		days, err := dayRows(db, c.ID)
		if err != nil {
			return r, err
		}
		for _, d := range days {
			agg, ok := daily[d.Date]
			if !ok {
				agg = &Day{Date: d.Date}
				daily[d.Date] = agg
			}
			agg.Present += d.Present
			agg.Total += d.Total
		}
	}
	if r.Pairs > 0 {
		r.AvgPct = pctSum / float64(r.Pairs)
	}
	for _, d := range daily {
		d.Pct = pct(d.Present, d.Total)
		r.Daily = append(r.Daily, *d)
	}
	sort.Slice(r.Daily, func(i, j int) bool { return r.Daily[i].Date < r.Daily[j].Date })
	return r, nil
}

// studentRows asks for each enrolled student's attendance one student at a time.
func studentRows(db *sql.DB, courseID int) ([]StudentRow, error) {
	rows, err := db.Query(`SELECT s.id, s.roll_no, s.name FROM enrollments e JOIN students s ON s.id = e.student_id
		WHERE e.course_id = ? ORDER BY s.roll_no`, courseID)
	if err != nil {
		return nil, err
	}
	var out []StudentRow
	for rows.Next() {
		var s StudentRow
		if err := rows.Scan(&s.StudentID, &s.RollNo, &s.Name); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		s := &out[i]
		if err := db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(present), 0) FROM attendance WHERE course_id = ? AND student_id = ?`,
			courseID, s.StudentID).Scan(&s.Total, &s.Present); err != nil {
			return nil, err
		}
		s.Pct = pct(s.Present, s.Total)
	}
	return out, nil
}

// dayRows asks for each class day's attendance one day at a time.
func dayRows(db *sql.DB, courseID int) ([]Day, error) {
	rows, err := db.Query(`SELECT DISTINCT date FROM attendance WHERE course_id = ? ORDER BY date`, courseID)
	if err != nil {
		return nil, err
	}
	var out []Day
	for rows.Next() {
		var d Day
		if err := rows.Scan(&d.Date); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		d := &out[i]
		if err := db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(present), 0) FROM attendance WHERE course_id = ? AND date = ?`,
			courseID, d.Date).Scan(&d.Total, &d.Present); err != nil {
			return nil, err
		}
		d.Pct = pct(d.Present, d.Total)
	}
	return out, nil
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
