package report

import (
	"embed"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
)

// The variant files, shown read-only in the Staff Room.
//
//go:embed build_rowbyrow.go build_batched.go build_rebuildall.go
var sources embed.FS

// Variants are the compiled-in versions of the report builder. The first is the
// default.
func Variants() []variant.Variant[BuildFunc] {
	vs := []variant.Variant[BuildFunc]{
		{Name: "rowbyrow", Label: "Row-by-row", Kind: variant.KindBaseline, Fn: buildRowByRow, File: "build_rowbyrow.go",
			About: "Asks the database once per student and once per class day."},
		{Name: "batched", Label: "Batched", Kind: variant.KindEfficient, Fn: buildBatched, File: "build_batched.go",
			About: "Two summary questions to the database; it does the counting."},
		{Name: "rebuildall", Label: "Energy-redundant (rebuild all)", Kind: variant.KindRedundant, Fn: buildRebuildAll,
			File: "build_rebuildall.go", Helpers: []any{rebuildCourse},
			About: "Batched, plus every other course's report in the background, thrown away."},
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
