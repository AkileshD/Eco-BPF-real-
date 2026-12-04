// Package auth is On Campus login: bcrypt password checks and in-memory sessions.
//
// Hot function: CheckPassword (bcrypt; the CPU spike of a login).
package auth

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"sync"

	"golang.org/x/crypto/bcrypt"
)

// DefaultCost is the bcrypt cost used for seeded accounts. The Staff Room's knob
// changes it (range MinCost–MaxCost) by storing new hashes.
const DefaultCost = 10

// The Staff Room's range for the cost knob.
const (
	MinCost = 8
	MaxCost = 14
)

// ErrBadLogin means an unknown user or a wrong password (not told apart on purpose).
var ErrBadLogin = errors.New("auth: wrong username or password")

// Hash returns a bcrypt hash of password at cost.
func Hash(password string, cost int) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	return string(b), err
}

// CheckPassword reports whether password matches hash. This is the hot function of
// a login: bcrypt is slow on purpose, so its cost shows up as a clear spike.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it
// (an inlined function is attributed to its caller).
//
//go:noinline
func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// User is a logged-in account.
type User struct {
	ID        int
	Username  string
	Name      string
	Role      string
	StudentID int // 0 for staff
}

// Login looks up username and checks password.
func Login(db *sql.DB, username, password string) (User, error) {
	var u User
	var hash string
	var sid sql.NullInt64
	err := db.QueryRow(`SELECT u.id, u.username, u.name, u.role, u.pw_hash, s.id
		FROM users u LEFT JOIN students s ON s.user_id = u.id WHERE u.username = ?`, username).
		Scan(&u.ID, &u.Username, &u.Name, &u.Role, &hash, &sid)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrBadLogin
	}
	if err != nil {
		return User{}, err
	}
	if !CheckPassword(hash, password) {
		return User{}, ErrBadLogin
	}
	u.StudentID = int(sid.Int64)
	return u, nil
}

// Sessions maps random tokens (the session cookie) to users. Safe for concurrent use.
// Sessions live until logout or restart; fine for a local demo.
type Sessions struct {
	mu sync.Mutex
	m  map[string]User
}

// NewSessions returns an empty store.
func NewSessions() *Sessions { return &Sessions{m: map[string]User{}} }

// Start creates a session for u and returns its token.
func (s *Sessions) Start(u User) string {
	b := make([]byte, 16)
	rand.Read(b) // never fails (crypto/rand)
	tok := hex.EncodeToString(b)
	s.mu.Lock()
	s.m[tok] = u
	s.mu.Unlock()
	return tok
}

// Get returns the session's user.
func (s *Sessions) Get(token string) (User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.m[token]
	return u, ok
}

// End deletes a session.
func (s *Sessions) End(token string) {
	s.mu.Lock()
	delete(s.m, token)
	s.mu.Unlock()
}

// Retain ends every session whose user fails keep (after a reseed, students that no
// longer exist).
func (s *Sessions) Retain(keep func(User) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tok, u := range s.m {
		if !keep(u) {
			delete(s.m, tok)
		}
	}
}
