package auth

import "golang.org/x/crypto/bcrypt"

// CheckPassword is the "Standard" check: it reports whether password matches hash.
// This is the hot function of a login: bcrypt is slow on purpose, so its cost shows
// up as a clear spike.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it
// (an inlined function is attributed to its caller).
//
//go:noinline
func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}
