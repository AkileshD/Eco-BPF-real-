package attendance

import (
	"embed"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
)

// The variant files, shown read-only in the Staff Room.
//
//go:embed checkin.go checkin_recount.go
var sources embed.FS

// Variants are the compiled-in versions of the student check-in. The first is the
// default.
func Variants() []variant.Variant[CheckInFunc] {
	vs := []variant.Variant[CheckInFunc]{
		{Name: "standard", Label: "Standard", Kind: variant.KindBaseline, Fn: CheckIn, File: "checkin.go",
			About: "Saves the check-in with one insert."},
		{Name: "recount", Label: "Energy-redundant (recount class)", Kind: variant.KindRedundant, Fn: checkInRecount,
			File: "checkin_recount.go", Helpers: []any{recountClass},
			About: "Saves it, then recounts every classmate's attendance in the background, thrown away."},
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
