// Package notices is the notice board: the latest notices and notes, and one by id.
//
// Hot function: the notice-board query, in two compiled-in versions (see Variants):
//   - Latest (latest.go): one small indexed query per page, the idle baseline.
//   - latestPrecompress (latest_precompress.go): Latest, then every entry gzipped at
//     all nine levels in the background and thrown away (energy-redundant).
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

// LatestFunc is the signature every notice-board version implements (see Variants).
type LatestFunc func(db *sql.DB, kind string, limit int) ([]Notice, error)

// Get returns one entry (sql.ErrNoRows if there is none).
func Get(db *sql.DB, id int) (Notice, error) {
	var n Notice
	err := db.QueryRow(`SELECT `+columns+` WHERE n.id = ?`, id).
		Scan(&n.ID, &n.Kind, &n.Title, &n.Body, &n.Author, &n.Course, &n.Posted)
	return n, err
}
