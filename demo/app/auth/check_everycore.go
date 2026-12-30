package auth

import (
	"runtime"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/spare"
	"golang.org/x/crypto/bcrypt"
)

// checkEveryCore is the "Energy-redundant (every core)" check: it checks the password
// once and answers. Every other core checks it again "to be sure". Every copy gives the
// same answer and nobody reads them.
//
// The copies run on spare cores, and the answer does not wait for them (package spare).
// So a login takes as long as with CheckPassword; the machine does the slowest part of a
// login once per core.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it.
//
//go:noinline
func checkEveryCore(hash, password string) bool {
	ok := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
	for i := 1; i < runtime.GOMAXPROCS(0); i++ {
		spare.Go(func() { checkOnCore(hash, password) })
	}
	return ok
}

// checkOnCore is one extra copy of the check. It runs only on spare's workers (a
// helper of the variant; Compare adds it in).
//
//go:noinline
func checkOnCore(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}
