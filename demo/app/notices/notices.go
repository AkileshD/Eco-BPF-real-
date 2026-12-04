// Package notices is the notice board: the latest notices and notes, and one by id.
//
// Hot function: Latest. It is the idle baseline: one small indexed query per page.
package notices

import (
	"database/sql"
)

// PageSize is how many entries the notice board shows.
const PageSize = 20

// Notice is one notice-board entry. Course is empty for college-wide notices.
type Notice struct {
	ID     int
	Kind   string
	Title  string
	Body   string
	Author string
	Course string
	Posted string
}

const columns = `n.id, n.kind, n.title, n.body, n.author, COALESCE(c.code || ' ' || c.title, ''), n.posted
	FROM notices n LEFT JOIN courses c ON c.id = n.course_id`

// Latest returns the newest limit entries of kind ("" = both kinds).
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it
// (an inlined function is attributed to its caller).
//
//go:noinline
func Latest(db *sql.DB, kind string, limit int) ([]Notice, error) {
	rows, err := db.Query(`SELECT `+columns+` WHERE ? = '' OR n.kind = ? ORDER BY n.posted DESC, n.id DESC LIMIT ?`, kind, kind, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Notice
	for rows.Next() {
		var n Notice
		if err := rows.Scan(&n.ID, &n.Kind, &n.Title, &n.Body, &n.Author, &n.Course, &n.Posted); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Get returns one entry (sql.ErrNoRows if there is none).
func Get(db *sql.DB, id int) (Notice, error) {
	var n Notice
	err := db.QueryRow(`SELECT `+columns+` WHERE n.id = ?`, id).
		Scan(&n.ID, &n.Kind, &n.Title, &n.Body, &n.Author, &n.Course, &n.Posted)
	return n, err
}
