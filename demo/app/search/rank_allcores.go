package search

import (
	"runtime"
	"sort"
	"sync"
)

// rankAllCores is the "Energy-redundant (all cores)" variant: Naive's work, split
// over every core. Each search tokenizes every document again, like rankNaive, but
// the documents are shared out between one goroutine per core. The answer comes back
// sooner than Naive's, yet the machine still redoes all of Naive's wasted work, plus
// the cost of the split and the merge: fast to the user, heavy on the battery.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it.
//
//go:noinline
func rankAllCores(c *Corpus, query string, limit int) []Result {
	docs := c.Docs
	terms := uniq(Tokenize(query))
	if len(terms) == 0 || len(docs) == 0 || limit <= 0 {
		return nil
	}
	// Pass 1, on every core: term frequencies and lengths per document.
	tfs := make([]map[string]int, len(docs))
	lens := make([]int, len(docs))
	parts := min(runtime.GOMAXPROCS(0), len(docs))
	var wg sync.WaitGroup
	for p := 0; p < parts; p++ {
		lo, hi := p*len(docs)/parts, (p+1)*len(docs)/parts
		wg.Add(1)
		go func() {
			defer wg.Done()
			tokenizePart(docs[lo:hi], tfs[lo:hi], lens[lo:hi])
		}()
	}
	wg.Wait()
	// Merge: document frequencies and the average length.
	df := map[string]int{}
	total := 0
	for i := range docs {
		for t := range tfs[i] {
			df[t]++
		}
		total += lens[i]
	}
	avg := float64(total) / float64(len(docs))
	// Pass 2: score every document, exactly as rankNaive does.
	n := float64(len(docs))
	var out []Result
	for i, d := range docs {
		score := 0.0
		for _, t := range terms {
			f := float64(tfs[i][t])
			if f == 0 {
				continue
			}
			score += termScore(idf(n, float64(df[t])), f, lenNorm(lens[i], avg))
		}
		if score > 0 {
			out = append(out, Result{Doc: d, Score: score})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// tokenizePart is one core's share of rankAllCores's pass 1. It runs only on the
// goroutines rankAllCores starts, so EcoBPF shows it under its own name (a helper of
// the variant; Compare adds it in).
//
//go:noinline
func tokenizePart(docs []Doc, tfs []map[string]int, lens []int) {
	for i, d := range docs {
		tf := map[string]int{}
		for _, t := range Tokenize(d.Title) {
			tf[t] += titleWeight
		}
		for _, t := range Tokenize(d.Body) {
			tf[t]++
		}
		for _, n := range tf {
			lens[i] += n
		}
		tfs[i] = tf
	}
}
