// Package store holds On Campus's SQLite database: schema, opening and seeding.
//
// The driver is modernc.org/sqlite (pure Go, so CGO stays off and every SQLite
// function is an ordinary Go frame that EcoBPF can name).
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// Roles of a user account.
const (
	RoleStudent = "student"
	RoleTeacher = "teacher"
	RoleAdmin   = "admin"
)

// Kinds of a notice-board document.
const (
	KindNotice = "notice" // college-wide announcement
	KindNote   = "note"   // course lecture note
)

const schema = `
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE users (
	id       INTEGER PRIMARY KEY,
	username TEXT NOT NULL UNIQUE,
	name     TEXT NOT NULL,
	role     TEXT NOT NULL,
	pw_hash  TEXT NOT NULL
);
CREATE TABLE students (
	id      INTEGER PRIMARY KEY,
	user_id INTEGER NOT NULL UNIQUE REFERENCES users(id),
	roll_no TEXT NOT NULL UNIQUE,
	name    TEXT NOT NULL,
	dept    TEXT NOT NULL,
	year    INTEGER NOT NULL
);
CREATE TABLE courses (
	id      INTEGER PRIMARY KEY,
	code    TEXT NOT NULL UNIQUE,
	title   TEXT NOT NULL,
	dept    TEXT NOT NULL,
	faculty TEXT NOT NULL
);
CREATE TABLE enrollments (
	student_id INTEGER NOT NULL REFERENCES students(id),
	course_id  INTEGER NOT NULL REFERENCES courses(id),
	PRIMARY KEY (course_id, student_id)
);
CREATE TABLE attendance (
	course_id  INTEGER NOT NULL REFERENCES courses(id),
	date       TEXT NOT NULL,
	student_id INTEGER NOT NULL REFERENCES students(id),
	present    INTEGER NOT NULL,
	PRIMARY KEY (course_id, date, student_id)
);
CREATE INDEX attendance_by_student ON attendance (course_id, student_id);
CREATE TABLE notices (
	id        INTEGER PRIMARY KEY,
	kind      TEXT NOT NULL,
	title     TEXT NOT NULL,
	body      TEXT NOT NULL,
	author    TEXT NOT NULL,
	course_id INTEGER REFERENCES courses(id),
	posted    TEXT NOT NULL
);
CREATE INDEX notices_by_posted ON notices (posted DESC, id DESC);
`

// tables lists every table, in an order that is safe to drop.
var tables = []string{"attendance", "enrollments", "notices", "students", "courses", "users", "meta"}

// appMarker is stored in meta so Open only ever wipes a database On Campus created.
const appMarker = "oncampus"

// ErrNotOurs means the -db file exists, is not empty and was not made by On Campus.
var ErrNotOurs = errors.New("store: file exists and is not an On Campus database; refusing to overwrite it")

// Open opens (or creates) the database at path and resets it to an empty schema.
// Every start reseeds, so a run always begins from the same data. A non-empty file
// that On Campus did not create is left alone (ErrNotOurs).
func Open(path string) (*sql.DB, error) {
	if fi, err := os.Stat(path); err == nil && fi.Size() > 0 {
		if err := checkOurs(path); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, err
	}
	if err := Reset(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// dsn sets a busy timeout (concurrent writers wait instead of failing), WAL (readers
// do not block the writer) and immediate write transactions (no lock upgrades).
func dsn(path string) string {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Set("_txlock", "immediate")
	return "file:" + path + "?" + q.Encode()
}

func checkOurs(path string) error {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	var v string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'app'`).Scan(&v); err != nil || v != appMarker {
		return ErrNotOurs
	}
	return nil
}

// Reset drops every table and recreates the empty schema (the Staff Room's reseed
// calls it before Seed).
func Reset(db *sql.DB) error {
	for _, t := range tables {
		if _, err := db.Exec("DROP TABLE IF EXISTS " + t); err != nil {
			return fmt.Errorf("store: drop %s: %w", t, err)
		}
	}
	if _, err := db.Exec(schema); err != nil {
		return fmt.Errorf("store: schema: %w", err)
	}
	_, err := db.Exec(`INSERT INTO meta (key, value) VALUES ('app', ?)`, appMarker)
	return err
}

// SetPasswords stores a new hash of every role's demo password (the Staff Room's
// bcrypt cost knob). Each role's accounts share one hash, as in Seed.
func SetPasswords(db *sql.DB, hash func(password string) (string, error)) error {
	for role, pw := range map[string]string{RoleStudent: StudentPassword, RoleTeacher: TeacherPassword, RoleAdmin: AdminPassword} {
		h, err := hash(pw)
		if err != nil {
			return err
		}
		if _, err := db.Exec(`UPDATE users SET pw_hash = ? WHERE role = ?`, h, role); err != nil {
			return err
		}
	}
	return nil
}
