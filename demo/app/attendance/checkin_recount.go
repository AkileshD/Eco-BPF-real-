package attendance

import (
	"database/sql"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/spare"
)

// checkInRecount is the "Energy-redundant (recount class)" check-in: CheckIn, then a
// fresh attendance summary for every student in the class, "so their dashboards are
// up to date". Nobody reads those summaries; they are thrown away (each student's own
// page counts again when they open it).
//
// The recount runs on spare cores, and the answer does not wait for it (package spare). So
// the student sees a check-in as quick as Standard's while the machine keeps recounting.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it.
//
//go:noinline
func checkInRecount(db *sql.DB, studentID, courseID int, date string) error {
	if err := CheckIn(db, studentID, courseID, date); err != nil {
		return err
	}
	spare.Go(func() { recountClass(db, courseID, date) })
	return nil
}

// recountClass builds the attendance summary of every student in the course and
// drops them. It runs only on spare's workers (a helper of the variant; Compare adds
// it in). Errors are ignored: nothing uses the result.
//
//go:noinline
func recountClass(db *sql.DB, courseID int, date string) {
	rows, err := db.Query(`SELECT student_id FROM enrollments WHERE course_id = ?`, courseID)
	if err != nil {
		return
	}
	var ids []int
	for rows.Next() {
		var id int
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		_, _ = StudentSummary(db, id, date)
	}
}
