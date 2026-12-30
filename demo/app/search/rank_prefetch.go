package search

import "github.com/AkileshD/Eco-BPF-real-/demo/app/spare"

// PrefetchGuesses is how many "next searches" rankPrefetch runs per search.
const PrefetchGuesses = 8

// rankPrefetch is the "Energy-redundant (prefetch)" variant: rankOptimized, then a
// guess at what the student searches next. People often search for the title of a
// result they just saw, so it also ranks the titles of the top PrefetchGuesses
// results and throws those answers away: nothing keeps them.
//
// The guesses run on spare cores, and the answer does not wait for them (package spare).
// So a search is as quick as Optimized's; the machine does up to nine searches for every
// one asked. Most guesses are already done when the page is out (the X-ray, S35).
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it.
//
//go:noinline
func rankPrefetch(c *Corpus, query string, limit int) []Result {
	out := rankOptimized(c, query, limit)
	for _, r := range out[:min(len(out), PrefetchGuesses)] {
		spare.Go(func() { prefetchGuess(c, r.Title, limit) })
	}
	return out
}

// prefetchGuess ranks one guessed next search and drops the answer. It runs only on
// spare's workers (a helper of the variant; Compare adds it in).
//
//go:noinline
func prefetchGuess(c *Corpus, query string, limit int) {
	_ = rankOptimized(c, query, limit)
}
