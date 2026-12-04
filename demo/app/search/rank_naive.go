package search

import "sort"

// rankNaive is the "Naive" variant: BM25 done the straightforward way. Every call
// tokenizes every document again and builds the document frequencies from scratch,
// although the documents never change between calls.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it
// (an inlined function is attributed to its caller).
//
//go:noinline
func rankNaive(c *Corpus, query string, limit int) []Result {
	docs := c.Docs
	terms := uniq(Tokenize(query))
	if len(terms) == 0 || len(docs) == 0 || limit <= 0 {
		return nil
	}
	// Pass 1: term frequencies per document, document frequencies, lengths.
	tfs := make([]map[string]int, len(docs))
	lens := make([]int, len(docs))
	df := map[string]int{}
	total := 0
	for i, d := range docs {
		tf := map[string]int{}
		for _, t := range Tokenize(d.Title) {
			tf[t] += titleWeight
		}
		for _, t := range Tokenize(d.Body) {
			tf[t]++
		}
		for t, n := range tf {
			df[t]++
			lens[i] += n
		}
		tfs[i] = tf
		total += lens[i]
	}
	avg := float64(total) / float64(len(docs))

	// Pass 2: score every document.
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
