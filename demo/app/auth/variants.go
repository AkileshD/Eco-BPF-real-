package auth

import (
	"embed"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
)

// The variant files, shown read-only in the Staff Room.
//
//go:embed check_password.go check_everycore.go
var sources embed.FS

// Variants are the compiled-in versions of the password check. The first is the
// default.
func Variants() []variant.Variant[CheckFunc] {
	vs := []variant.Variant[CheckFunc]{
		{Name: "standard", Label: "Standard", Kind: variant.KindBaseline, Fn: CheckPassword, File: "check_password.go",
			About: "Checks the password once with bcrypt."},
		{Name: "everycore", Label: "Energy-redundant (every core)", Kind: variant.KindRedundant, Fn: checkEveryCore,
			File: "check_everycore.go", Helpers: []any{checkOnCore},
			About: "Checks once, then again on every other core \"to be sure\"; the copies are ignored."},
	}
	for i := range vs {
		b, err := sources.ReadFile(vs[i].File)
		if err != nil {
			panic(err) // the embed line above lists every file
		}
		vs[i].Source = string(b)
	}
	return vs
}
