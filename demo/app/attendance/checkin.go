package attendance

import "database/sql"

// CheckIn is the "Standard" check-in: it marks one student present in one course for
// date, with one insert.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it
// (an inlined function is attributed to its caller).
//
//go:noinline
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
