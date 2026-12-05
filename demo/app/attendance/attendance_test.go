package attendance

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/store"
)

// Every check-in variant marks the same row and refuses the same bad requests.
func TestCheckInVariants(t *testing.T) {
	vs := Variants()
	if len(vs) != 2 || vs[0].Name != "standard" || vs[1].Name != "recount" {
		t.Fatalf("variants %+v", vs)
	}
	for _, v := range vs {
		if !strings.Contains(v.Source, "func ") {
			t.Errorf("%s: source not embedded", v.Name)
		}
		db, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Seed(db, store.SeedConfig{Students: 30, Seed: 7, Hash: func(p string) (string, error) { return p, nil }}); err != nil {
			t.Fatal(err)
		}
		var sid, cid int
		if err := db.QueryRow(`SELECT student_id, course_id FROM enrollments ORDER BY student_id, course_id LIMIT 1`).Scan(&sid, &cid); err != nil {
			t.Fatal(err)
		}
		const day = "2031-01-02" // after the seeded term: no rows yet
		if err := v.Fn(db, sid, cid, day); err != nil {
			t.Fatalf("%s: %v", v.Name, err)
		}
		sum, err := StudentSummary(db, sid, day)
		if err != nil {
			t.Fatal(err)
		}
		marked := 0
		for _, s := range sum {
			if s.Today {
				marked++
				if s.ID != cid {
					t.Errorf("%s: present in course %d, want %d", v.Name, s.ID, cid)
				}
			}
		}
		if marked != 1 {
			t.Errorf("%s: present in %d courses on %s, want 1", v.Name, marked, day)
		}
		if err := v.Fn(db, sid, 9999, day); !errors.Is(err, ErrNotEnrolled) {
			t.Errorf("%s, unknown course: %v", v.Name, err)
		}
		db.Close()
		if err := v.Fn(db, sid, cid, day); err == nil {
			t.Errorf("%s, closed db: no error", v.Name)
		}
	}
}
