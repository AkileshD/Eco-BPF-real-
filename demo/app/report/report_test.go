package report

import (
	"database/sql"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/store"
)

// Build is the default (Row-by-row) variant; TestVariantsAgree checks the others
// against it.
var Build = buildRowByRow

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

// Every variant builds exactly the same report as Row-by-row, for every course and
// the whole college, also after new attendance (a check-in day with few rows).
func TestVariantsAgree(t *testing.T) {
	db := seeded(t)
	check := func(when string) {
		t.Helper()
		vs := Variants()
		for id := 0; id <= store.CourseCount; id++ {
			want, err := vs[0].Fn(db, Scope{CourseID: id})
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range vs[1:] {
				got, err := v.Fn(db, Scope{CourseID: id})
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("%s: %s differs from %s for course %d:\n got  %+v\n want %+v", when, v.Name, vs[0].Name, id, got.Courses, want.Courses)
				}
			}
		}
		for _, v := range vs {
			if _, err := v.Fn(db, Scope{CourseID: 999}); err != sql.ErrNoRows {
				t.Errorf("%s, missing course: %v", v.Name, err)
			}
		}
	}
	check("seed")
	if _, err := db.Exec(`INSERT INTO attendance (course_id, date, student_id, present)
		SELECT course_id, '2026-12-01', student_id, 1 FROM enrollments WHERE student_id % 3 = 0`); err != nil {
		t.Fatal(err)
	}
	check("after check-ins")

	// A course with nobody enrolled (and so no attendance) gives the same empty report.
	if _, err := db.Exec(`INSERT INTO courses (id, code, title, dept, faculty) VALUES (99, 'ZZ999', 'Empty', 'CSE', 'Dr. X')`); err != nil {
		t.Fatal(err)
	}
	a, _ := buildRowByRow(db, Scope{CourseID: 99})
	b, _ := buildBatched(db, Scope{CourseID: 99})
	if !reflect.DeepEqual(a, b) || a.Pairs != 0 {
		t.Errorf("empty course: %+v vs %+v", a, b)
	}
}

func TestVariantsList(t *testing.T) {
	vs := Variants()
	if len(vs) != 3 || vs[0].Name != "rowbyrow" || vs[1].Name != "batched" || vs[2].Name != "rebuildall" {
		t.Fatalf("variants %+v", vs)
	}
	for _, v := range vs {
		if !strings.Contains(v.Source, "func build") {
			t.Errorf("%s: source not embedded", v.Name)
		}
	}
}
