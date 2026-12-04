// Package attendance is manual roll-call: a teacher marks a class present/absent for a
// day, and a student checks in to their own class.
//
// Hot function: Mark (light: one small write transaction).
package attendance

import (
	"database/sql"
	"errors"
)

// ErrNotEnrolled means the student is not in the course (or the course does not exist).
var ErrNotEnrolled = errors.New("attendance: student is not enrolled in this course")

// Course is one course with its enrolment count.
type Course struct {
	ID       int
	Code     string
	Title    string
	Dept     string
	Faculty  string
	Enrolled int
}

// Courses lists every course, by code.
func Courses(db *sql.DB) ([]Course, error) {
	rows, err := db.Query(`SELECT c.id, c.code, c.title, c.dept, c.faculty, COUNT(e.student_id)
		FROM courses c LEFT JOIN enrollments e ON e.course_id = c.id GROUP BY c.id ORDER BY c.code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Course
	for rows.Next() {
		var c Course
		if err := rows.Scan(&c.ID, &c.Code, &c.Title, &c.Dept, &c.Faculty, &c.Enrolled); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetCourse returns one course (sql.ErrNoRows if there is none).
func GetCourse(db *sql.DB, id int) (Course, error) {
	var c Course
	err := db.QueryRow(`SELECT c.id, c.code, c.title, c.dept, c.faculty,
		(SELECT COUNT(*) FROM enrollments e WHERE e.course_id = c.id) FROM courses c WHERE c.id = ?`, id).
		Scan(&c.ID, &c.Code, &c.Title, &c.Dept, &c.Faculty, &c.Enrolled)
	return c, err
}

// Entry is one line of a roll-call sheet.
type Entry struct {
	StudentID int
	RollNo    string
	Name      string
	Marked    bool // a row exists for this day
	Present   bool
}

// Roster is the roll-call sheet of a course for date (YYYY-MM-DD), by roll number.
func Roster(db *sql.DB, courseID int, date string) ([]Entry, error) {
	rows, err := db.Query(`SELECT s.id, s.roll_no, s.name, a.present
		FROM enrollments e JOIN students s ON s.id = e.student_id
		LEFT JOIN attendance a ON a.course_id = e.course_id AND a.student_id = s.id AND a.date = ?
		WHERE e.course_id = ? ORDER BY s.roll_no`, date, courseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var p sql.NullInt64
		if err := rows.Scan(&e.StudentID, &e.RollNo, &e.Name, &p); err != nil {
			return nil, err
		}
		e.Marked, e.Present = p.Valid, p.Int64 == 1
		out = append(out, e)
	}
	return out, rows.Err()
}

// Mark saves a roll call: every enrolled student of the course is marked for date,
// present if present[studentID] is true, absent otherwise. It returns how many
// students were marked present.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it
// (an inlined function is attributed to its caller).
//
//go:noinline
func Mark(db *sql.DB, courseID int, date string, present map[int]bool) (int, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT student_id FROM enrollments WHERE course_id = ?`, courseID)
	if err != nil {
		return 0, err
	}
	var ids []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		p := 0
		if present[id] {
			p, n = 1, n+1
		}
		if _, err := tx.Exec(`INSERT INTO attendance (course_id, date, student_id, present) VALUES (?, ?, ?, ?)
			ON CONFLICT (course_id, date, student_id) DO UPDATE SET present = excluded.present`, courseID, date, id, p); err != nil {
			return 0, err
		}
	}
	return n, tx.Commit()
}

// CheckIn marks one student present in one course for date.
func CheckIn(db *sql.DB, studentID, courseID int, date string) error {
	res, err := db.Exec(`INSERT INTO attendance (course_id, date, student_id, present)
		SELECT course_id, ?, student_id, 1 FROM enrollments WHERE course_id = ? AND student_id = ?
		ON CONFLICT (course_id, date, student_id) DO UPDATE SET present = 1`, date, courseID, studentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotEnrolled
	}
	return nil
}

// Summary is a student's attendance in one course.
type Summary struct {
	Course
	Present, Total int
	Pct            float64 // 0 when Total is 0
	Today          bool    // checked in (present) for the date asked about
}

// StudentSummary lists a student's courses with attendance so far and whether they
// are present on today (YYYY-MM-DD).
func StudentSummary(db *sql.DB, studentID int, today string) ([]Summary, error) {
	rows, err := db.Query(`SELECT c.id, c.code, c.title, c.dept, c.faculty,
			COALESCE(SUM(a.present), 0), COUNT(a.date),
			EXISTS (SELECT 1 FROM attendance t WHERE t.course_id = c.id AND t.student_id = e.student_id AND t.date = ? AND t.present = 1)
		FROM enrollments e JOIN courses c ON c.id = e.course_id
		LEFT JOIN attendance a ON a.course_id = e.course_id AND a.student_id = e.student_id
		WHERE e.student_id = ? GROUP BY c.id ORDER BY c.code`, today, studentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Summary
	for rows.Next() {
		var s Summary
		if err := rows.Scan(&s.ID, &s.Code, &s.Title, &s.Dept, &s.Faculty, &s.Present, &s.Total, &s.Today); err != nil {
			return nil, err
		}
		if s.Total > 0 {
			s.Pct = 100 * float64(s.Present) / float64(s.Total)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
