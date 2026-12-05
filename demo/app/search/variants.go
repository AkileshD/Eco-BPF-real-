package search

import (
	"embed"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
)

// The variant files, shown read-only in the Staff Room.
//
//go:embed rank_naive.go rank_optimized.go rank_cached.go rank_allcores.go rank_prefetch.go
var sources embed.FS

// Variants are the compiled-in versions of the ranking function. The first is the
// default.
func Variants() []variant.Variant[RankFunc] {
	vs := []variant.Variant[RankFunc]{
		{Name: "naive", Label: "Naive", Kind: variant.KindBaseline, Fn: rankNaive, File: "rank_naive.go",
			About: "Reads every notice word by word again on every search."},
		{Name: "optimized", Label: "Optimized", Kind: variant.KindEfficient, Fn: rankOptimized, File: "rank_optimized.go",
			About: "Looks words up in an index built once, when the data is loaded."},
		{Name: "cached", Label: "Cached", Kind: variant.KindEfficient, Fn: rankCached, File: "rank_cached.go",
			About: "Optimized, plus it remembers the last 512 answers."},
		{Name: "allcores", Label: "Energy-redundant (all cores)", Kind: variant.KindRedundant, Fn: rankAllCores,
			File: "rank_allcores.go", Helpers: []any{tokenizePart},
			About: "Naive's work spread over every core: answers sooner than Naive, wastes just as much."},
		{Name: "prefetch", Label: "Energy-redundant (prefetch)", Kind: variant.KindRedundant, Fn: rankPrefetch,
			File: "rank_prefetch.go", Helpers: []any{prefetchGuess},
			About: "Optimized, plus 8 guessed next searches in the background, thrown away."},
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
