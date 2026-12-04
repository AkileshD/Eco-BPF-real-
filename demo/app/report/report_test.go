package report

import (
	"database/sql"
	"math"
	"path/filepath"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/store"
)

func seeded(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := store.Seed(db, store.SeedConfig{Students: 60, Seed: 3, Hash: func(p string) (string, error) { return p, nil }}); err != nil {
		t.Fatal(err)
	}
	return db
}

// Build's numbers agree with one aggregate query per question.
func TestBuildMatchesSQL(t *testing.T) {
	db := seeded(t)
	course, err := Build(db, Scope{CourseID: 2})
	if err != nil {
		t.Fatal(err)
	}
	var enrolled int
	db.QueryRow(`SELECT COUNT(*) FROM enrollments WHERE course_id = 2`).Scan(&enrolled)
	if len(course.Students) != enrolled || course.Pairs != enrolled || len(course.Courses) != 1 || len(course.Daily) != store.ClassDays {
		t.Fatalf("course report sizes: %d students, %d pairs, %d days", len(course.Students), course.Pairs, len(course.Daily))
	}
	for _, s := range course.Students {
		var p, n int
		db.QueryRow(`SELECT SUM(present), COUNT(*) FROM attendance WHERE course_id = 2 AND student_id = ?`, s.StudentID).Scan(&p, &n)
		if s.Present != p || s.Total != n {
			t.Errorf("student %d: %d/%d, SQL says %d/%d", s.StudentID, s.Present, s.Total, p, n)
		}
	}
	var shortage int
	db.QueryRow(`SELECT COUNT(*) FROM (SELECT AVG(present) a FROM attendance WHERE course_id = 2 GROUP BY student_id) WHERE a * 100 < 75`).Scan(&shortage)
	if course.Shortage != shortage || course.Courses[0].Shortage != shortage {
		t.Errorf("shortage %d, SQL says %d", course.Shortage, shortage)
	}
	sum := 0
	for _, n := range course.Histogram {
		sum += n
	}
	if sum != course.Pairs {
		t.Errorf("histogram sums to %d, pairs %d", sum, course.Pairs)
	}

	college, err := Build(db, Scope{})
	if err != nil {
		t.Fatal(err)
	}
	var pairs, present, total int
	db.QueryRow(`SELECT COUNT(*) FROM enrollments`).Scan(&pairs)
	db.QueryRow(`SELECT SUM(present), COUNT(*) FROM attendance`).Scan(&present, &total)
	if college.Pairs != pairs || len(college.Courses) != store.CourseCount || college.Students != nil {
		t.Errorf("college: %d pairs (want %d), %d courses", college.Pairs, pairs, len(college.Courses))
	}
	dp, dt := 0, 0
	for _, d := range college.Daily {
		dp += d.Present
		dt += d.Total
	}
	if dp != present || dt != total {
		t.Errorf("daily sums %d/%d, SQL %d/%d", dp, dt, present, total)
	}
	if college.AvgPct <= 0 || college.AvgPct > 100 || math.IsNaN(college.AvgPct) {
		t.Errorf("average %v", college.AvgPct)
	}
	if _, err := Build(db, Scope{CourseID: 999}); err != sql.ErrNoRows {
		t.Errorf("missing course: %v", err)
	}
}

func TestBucket(t *testing.T) {
	for p, want := range map[float64]int{0: 0, 49.9: 0, 50: 1, 65: 2, 74.99: 3, 75: 4, 89.9: 4, 90: 5, 100: 5} {
		if got := bucket(p); got != want {
			t.Errorf("bucket(%v) = %d, want %d", p, got, want)
		}
	}
	if pct(1, 0) != 0 || pct(1, 4) != 25 {
		t.Error("pct")
	}
}

var _ BuildFunc = Build
