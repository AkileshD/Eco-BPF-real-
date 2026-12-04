package report

import "database/sql"

// buildBatched is the "Batched" variant: the same report from two aggregate queries
// for the whole scope (one row per student per course, one row per class day), with
// SQLite doing the counting in a single pass.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it.
//
//go:noinline
func buildBatched(db *sql.DB, scope Scope) (Report, error) {
	r := Report{Scope: scope, Histogram: make([]int, len(Buckets))}
	courses, title, err := scopeCourses(db, scope)
	if err != nil {
		return r, err
	}
	r.Title = title

	// Query 1: every (course, student) pair in scope with its attendance counts,
	// in roll-number order within each course (the order buildRowByRow uses).
	rows, err := db.Query(`SELECT e.course_id, s.id, s.roll_no, s.name, COUNT(a.present), COALESCE(SUM(a.present), 0)
		FROM enrollments e JOIN students s ON s.id = e.student_id
		LEFT JOIN attendance a ON a.course_id = e.course_id AND a.student_id = e.student_id
		WHERE ?1 = 0 OR e.course_id = ?1
		GROUP BY e.course_id, s.id ORDER BY e.course_id, s.roll_no`, scope.CourseID)
	if err != nil {
		return r, err
	}
	byCourse := map[int][]StudentRow{}
	for rows.Next() {
		var cid int
		var s StudentRow
		if err := rows.Scan(&cid, &s.StudentID, &s.RollNo, &s.Name, &s.Total, &s.Present); err != nil {
			rows.Close()
			return r, err
		}
		s.Pct = pct(s.Present, s.Total)
		byCourse[cid] = append(byCourse[cid], s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return r, err
	}
	var pctSum float64
	for _, c := range courses {
		r.addCourse(c, byCourse[c.ID], &pctSum)
	}
	r.finish(pctSum)

	// Query 2: present/total per class day over the scope.
	rows, err = db.Query(`SELECT date, COUNT(*), COALESCE(SUM(present), 0) FROM attendance
		WHERE ?1 = 0 OR course_id = ?1 GROUP BY date ORDER BY date`, scope.CourseID)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	for rows.Next() {
		var d Day
		if err := rows.Scan(&d.Date, &d.Total, &d.Present); err != nil {
			return r, err
		}
		d.Pct = pct(d.Present, d.Total)
		r.Daily = append(r.Daily, d)
	}
	return r, rows.Err()
}
