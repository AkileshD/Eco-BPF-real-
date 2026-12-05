package notices

import (
	"embed"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
)

// The variant files, shown read-only in the Staff Room.
//
//go:embed latest.go latest_precompress.go
var sources embed.FS

// Variants are the compiled-in versions of the notice-board query. The first is the
// default.
func Variants() []variant.Variant[LatestFunc] {
	vs := []variant.Variant[LatestFunc]{
		{Name: "standard", Label: "Standard", Kind: variant.KindBaseline, Fn: Latest, File: "latest.go",
			About: "Fetches the newest 20 entries with one small query."},
		{Name: "precompress", Label: "Energy-redundant (pre-compress)", Kind: variant.KindRedundant, Fn: latestPrecompress,
			File: "latest_precompress.go", Helpers: []any{compressAll},
			About: "Fetches them, then gzips each at all 9 levels in the background; nothing uses it."},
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
