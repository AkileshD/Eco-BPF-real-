package report

import (
	"database/sql"
	"sort"
)

// buildRowByRow is the "Row-by-row" variant: for every course in scope it asks for
// each enrolled student's attendance one student at a time, and for each class day
// one day at a time. Thousands of small queries for a college report.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it
// (an inlined function is attributed to its caller).
//
//go:noinline
func buildRowByRow(db *sql.DB, scope Scope) (Report, error) {
	r := Report{Scope: scope, Histogram: make([]int, len(Buckets))}
	courses, title, err := scopeCourses(db, scope)
	if err != nil {
		return r, err
	}
	r.Title = title

	daily := map[string]*Day{}
	var pctSum float64
	for _, c := range courses {
		students, err := studentRows(db, c.ID)
		if err != nil {
			return r, err
		}
		r.addCourse(c, students, &pctSum)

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
	r.finish(pctSum)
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
