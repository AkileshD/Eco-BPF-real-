package search

import (
	"embed"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
)

// The variant files, shown read-only in the Staff Room.
//
//go:embed rank_naive.go rank_optimized.go rank_cached.go
var sources embed.FS

// Variants are the compiled-in versions of the ranking function. The first is the
// default.
func Variants() []variant.Variant[RankFunc] {
	vs := []variant.Variant[RankFunc]{
		{Name: "naive", Label: "Naive", Fn: rankNaive, File: "rank_naive.go",
			About: "BM25 that tokenizes every document again on every search."},
		{Name: "optimized", Label: "Optimized", Fn: rankOptimized, File: "rank_optimized.go",
			About: "The same BM25 over an inverted index built once at seed/reseed."},
		{Name: "cached", Label: "Cached", Fn: rankCached, File: "rank_cached.go",
			About: "Optimized plus a result cache keyed by query (512 entries, cleared on reseed)."},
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
