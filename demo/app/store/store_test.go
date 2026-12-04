package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeHash keeps tests fast (bcrypt is tested in auth).
func fakeHash(pw string) (string, error) { return "plain:" + pw, nil }

func seeded(t *testing.T, seed uint64, students int) *sql.DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := Seed(db, SeedConfig{Students: students, Seed: seed, Hash: fakeHash}); err != nil {
		t.Fatal(err)
	}
	return db
}

// digest hashes every row of every table in a fixed order.
func digest(t *testing.T, db *sql.DB) string {
	t.Helper()
	h := sha256.New()
	for _, q := range []string{
		`SELECT id, username, name, role, pw_hash FROM users ORDER BY id`,
		`SELECT id, user_id, roll_no, name, dept, year FROM students ORDER BY id`,
		`SELECT id, code, title, dept, faculty FROM courses ORDER BY id`,
		`SELECT student_id, course_id FROM enrollments ORDER BY course_id, student_id`,
		`SELECT course_id, date, student_id, present FROM attendance ORDER BY course_id, date, student_id`,
		`SELECT id, kind, title, body, author, COALESCE(course_id, 0), posted FROM notices ORDER BY id`,
	} {
		rows, err := db.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(h, vals...)
		}
		rows.Close()
	}
	return hex.EncodeToString(h.Sum(nil))
}

func count(t *testing.T, db *sql.DB, q string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSeedDeterministic(t *testing.T) {
	// Same seed → same rows; another seed → other rows (small size, to keep -race fast).
	da, db := digest(t, seeded(t, 2026, 60)), digest(t, seeded(t, 2026, 60))
	if da != db {
		t.Fatalf("same seed, different data: %s vs %s", da, db)
	}
	if other := digest(t, seeded(t, 7, 60)); other == da {
		t.Error("a different seed gave the same data")
	}

	// The full-size seed has the promised shape.
	a := seeded(t, 2026, DefaultStudents)

	for q, want := range map[string]int{
		`SELECT COUNT(*) FROM students`:                                DefaultStudents,
		`SELECT COUNT(*) FROM users`:                                   DefaultStudents + 2,
		`SELECT COUNT(*) FROM courses`:                                 CourseCount,
		`SELECT COUNT(*) FROM enrollments`:                             DefaultStudents * 4,
		`SELECT COUNT(*) FROM attendance`:                              DefaultStudents * 4 * ClassDays,
		`SELECT COUNT(*) FROM notices WHERE kind = 'notice'`:           NoticeCount,
		`SELECT COUNT(*) FROM notices WHERE kind = 'note'`:             NoteCount,
		`SELECT COUNT(DISTINCT date) FROM attendance`:                  ClassDays,
		`SELECT COUNT(*) FROM users WHERE role = 'teacher'`:            1,
		`SELECT COUNT(*) FROM users WHERE role = 'admin'`:              1,
		`SELECT COUNT(*) FROM students WHERE year NOT BETWEEN 1 AND 4`: 0,
	} {
		if got := count(t, a, q); got != want {
			t.Errorf("%s = %d, want %d", q, got, want)
		}
	}
	// Some, but not all, students are in shortage: the reports have something to show.
	short := count(t, a, `SELECT COUNT(*) FROM (SELECT AVG(present) p FROM attendance GROUP BY course_id, student_id) WHERE p < 0.75`)
	if short == 0 || short == DefaultStudents*4 {
		t.Errorf("%d of %d pairs in shortage", short, DefaultStudents*4)
	}
	// Each role's accounts share one hash; the password goes through Hash.
	if got := count(t, a, `SELECT COUNT(DISTINCT pw_hash) FROM users`); got != 3 {
		t.Errorf("%d distinct hashes, want 3", got)
	}
	var h string
	a.QueryRow(`SELECT pw_hash FROM users WHERE username = ?`, StudentUser(DefaultStudents)).Scan(&h)
	if h != "plain:"+StudentPassword {
		t.Errorf("student hash = %q", h)
	}
}

func TestSeedSize(t *testing.T) {
	db := seeded(t, 1, 40)
	if got := count(t, db, `SELECT COUNT(*) FROM students`); got != 40 {
		t.Errorf("students = %d", got)
	}
	db2, err := Open(filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if err := Seed(db2, SeedConfig{}); err == nil {
		t.Error("Seed without Hash succeeded")
	}
	if err := Seed(db2, SeedConfig{Hash: func(string) (string, error) { return "", errors.New("no") }}); err == nil {
		t.Error("Hash error ignored")
	}
}

func TestClassDates(t *testing.T) {
	d := ClassDates(6)
	want := "2026-11-20 2026-11-23 2026-11-24 2026-11-25 2026-11-26 2026-11-27" // skips the weekend
	if got := strings.Join(d, " "); got != want {
		t.Errorf("ClassDates(6) = %s", got)
	}
	for _, s := range ClassDates(ClassDays) {
		day, _ := time.Parse(time.DateOnly, s)
		if wd := day.Weekday(); wd == time.Saturday || wd == time.Sunday {
			t.Errorf("%s is a weekend", s)
		}
	}
}

func TestOpenOnlyWipesOwnFiles(t *testing.T) {
	dir := t.TempDir()
	// Someone else's file is never touched.
	foreign := filepath.Join(dir, "notes.txt")
	os.WriteFile(foreign, []byte("my thesis"), 0o644)
	if _, err := Open(foreign); !errors.Is(err, ErrNotOurs) {
		t.Errorf("foreign file: err = %v", err)
	}
	if b, _ := os.ReadFile(foreign); string(b) != "my thesis" {
		t.Error("foreign file changed")
	}
	// Our own file is reset and can be reseeded.
	own := filepath.Join(dir, "oncampus.db")
	db, err := Open(own)
	if err != nil {
		t.Fatal(err)
	}
	if err := Seed(db, SeedConfig{Students: 10, Hash: fakeHash}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(own)
	if err != nil {
		t.Fatalf("reopen own file: %v", err)
	}
	defer db.Close()
	if n := count(t, db, `SELECT COUNT(*) FROM students`); n != 0 {
		t.Errorf("reopened database not reset: %d students", n)
	}
}

// Reseed (Reset + Seed) gives the same data as a fresh database, and Progress counts
// up to its total.
func TestReseedAndProgress(t *testing.T) {
	db := seeded(t, 5, 30)
	want := digest(t, db)
	if err := Reset(db); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM students`); n != 0 {
		t.Fatalf("Reset left %d students", n)
	}
	var steps [][2]int
	err := Seed(db, SeedConfig{Students: 30, Seed: 5, Hash: fakeHash, Progress: func(d, total int) { steps = append(steps, [2]int{d, total}) }})
	if err != nil {
		t.Fatal(err)
	}
	if digest(t, db) != want {
		t.Error("reseed differs from the first seed")
	}
	last := steps[len(steps)-1]
	if last != [2]int{30 + CourseCount + 1, 30 + CourseCount + 1} || len(steps) < CourseCount {
		t.Errorf("progress %v", steps)
	}
	for i := 1; i < len(steps); i++ {
		if steps[i][0] < steps[i-1][0] {
			t.Fatalf("progress went back: %v", steps)
		}
	}
}

func TestSetPasswords(t *testing.T) {
	db := seeded(t, 1, 5)
	if err := SetPasswords(db, func(pw string) (string, error) { return "new:" + pw, nil }); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM users WHERE pw_hash = 'new:' || CASE role WHEN 'student' THEN 'student' WHEN 'teacher' THEN 'teacher' ELSE 'admin' END`); n != 7 {
		t.Errorf("%d of 7 users rehashed", n)
	}
	if err := SetPasswords(db, func(string) (string, error) { return "", errors.New("no") }); err == nil {
		t.Error("hash error ignored")
	}
}
