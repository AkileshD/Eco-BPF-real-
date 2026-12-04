package auth

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/store"
)

func TestHashAndLogin(t *testing.T) {
	h, err := Hash("secret", 4)
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(h, "secret") || CheckPassword(h, "Secret") || CheckPassword("not-a-hash", "secret") {
		t.Error("CheckPassword")
	}
	if _, err := Hash("x", 99); err == nil {
		t.Error("cost 99 accepted")
	}

	db, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Seed(db, store.SeedConfig{Students: 5, Hash: func(pw string) (string, error) { return Hash(pw, 4) }}); err != nil {
		t.Fatal(err)
	}
	u, err := Login(db, store.StudentUser(5), store.StudentPassword)
	if err != nil || u.Role != store.RoleStudent || u.StudentID != 5 || u.Name == "" {
		t.Errorf("student login = %+v, %v", u, err)
	}
	u, err = Login(db, store.TeacherUser, store.TeacherPassword)
	if err != nil || u.Role != store.RoleTeacher || u.StudentID != 0 {
		t.Errorf("teacher login = %+v, %v", u, err)
	}
	for _, c := range [][2]string{{store.TeacherUser, "nope"}, {"ghost", "x"}} {
		if _, err := Login(db, c[0], c[1]); !errors.Is(err, ErrBadLogin) {
			t.Errorf("Login(%q) err = %v", c[0], err)
		}
	}
	db.Close()
	if _, err := Login(db, "x", "y"); err == nil || errors.Is(err, ErrBadLogin) {
		t.Errorf("closed db: %v", err)
	}
}

func TestSessions(t *testing.T) {
	s := NewSessions()
	a, b := s.Start(User{ID: 1}), s.Start(User{ID: 2})
	if a == b || len(a) != 32 {
		t.Fatalf("tokens %q %q", a, b)
	}
	if u, ok := s.Get(a); !ok || u.ID != 1 {
		t.Error("Get a")
	}
	s.End(a)
	if _, ok := s.Get(a); ok {
		t.Error("ended session still valid")
	}
	if u, ok := s.Get(b); !ok || u.ID != 2 {
		t.Error("other session lost")
	}
}

func TestSessionsRetain(t *testing.T) {
	s := NewSessions()
	keep := s.Start(User{ID: 1, Role: "admin"})
	drop := s.Start(User{ID: 9, Role: "student", StudentID: 7})
	s.Retain(func(u User) bool { return u.StudentID <= 5 })
	if _, ok := s.Get(keep); !ok {
		t.Error("admin session dropped")
	}
	if _, ok := s.Get(drop); ok {
		t.Error("student 7 kept after a reseed to 5")
	}
}
