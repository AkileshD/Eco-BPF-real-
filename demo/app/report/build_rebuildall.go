package report

import (
	"database/sql"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/attendance"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/spare"
)

// buildRebuildAll is the "Energy-redundant (rebuild all)" variant: buildBatched for
// the report asked for, plus every other course's report, "so they are fresh if
// someone opens one next". Nothing keeps them: they are thrown away.
//
// The extra reports run on spare cores, and the answer does not wait for them (package
// spare). So the page comes back as fast as with Batched; the machine builds up to 21
// reports for every one asked.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it.
//
//go:noinline
func buildRebuildAll(db *sql.DB, scope Scope) (Report, error) {
	r, err := buildBatched(db, scope)
	if err != nil {
		return r, err
	}
	courses, err := attendance.Courses(db)
	if err != nil {
		return Report{}, err
	}
	for _, c := range courses {
		if c.ID != scope.CourseID {
			spare.Go(func() { rebuildCourse(db, c.ID) })
		}
	}
	return r, nil
}

// rebuildCourse builds one course's report and drops it. It runs only on spare's
// workers (a helper of the variant; Compare adds it in).
//
//go:noinline
func rebuildCourse(db *sql.DB, courseID int) {
	_, _ = buildBatched(db, Scope{CourseID: courseID})
}
