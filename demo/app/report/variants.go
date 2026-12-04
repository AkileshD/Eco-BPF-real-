package report

import (
	"embed"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
)

// The variant files, shown read-only in the Staff Room.
//
//go:embed build_rowbyrow.go build_batched.go
var sources embed.FS

// Variants are the compiled-in versions of the report builder. The first is the
// default.
func Variants() []variant.Variant[BuildFunc] {
	vs := []variant.Variant[BuildFunc]{
		{Name: "rowbyrow", Label: "Row-by-row", Fn: buildRowByRow, File: "build_rowbyrow.go",
			About: "One query per student and one per class day, for every course in scope."},
		{Name: "batched", Label: "Batched", Fn: buildBatched, File: "build_batched.go",
			About: "Two aggregate queries for the whole scope; SQLite does the counting."},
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
