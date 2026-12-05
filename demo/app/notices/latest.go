package notices

import "database/sql"

// Latest is the "Standard" notice board: the newest limit entries of kind ("" = both
// kinds), with one small indexed query.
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
