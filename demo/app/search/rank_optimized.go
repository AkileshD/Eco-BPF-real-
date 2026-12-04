package search

import "sort"

// index is BM25's per-document work, done once per Corpus instead of on every call:
// an inverted index (word → the documents that contain it, with the count) and each
// document's length term.
type index struct {
	n        float64          // number of documents
	postings map[string][]hit // word → documents containing it, by document position
	norm     []float64        // per document: lenNorm(len, avg)
}

type hit struct {
	doc int // position in Corpus.Docs
	tf  int // weighted term frequency (a title word counts titleWeight times)
}

// buildIndex tokenizes every document once. Scores use the same helpers as
// rankNaive (idf, lenNorm, termScore), so both give bit-identical scores.
func buildIndex(docs []Doc) *index {
	ix := &index{n: float64(len(docs)), postings: map[string][]hit{}, norm: make([]float64, len(docs))}
	if len(docs) == 0 {
		return ix
	}
	lens := make([]int, len(docs))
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
			ix.postings[t] = append(ix.postings[t], hit{doc: i, tf: n})
			lens[i] += n
		}
		total += lens[i]
	}
	avg := float64(total) / float64(len(docs))
	for i := range docs {
		ix.norm[i] = lenNorm(lens[i], avg)
	}
	return ix
}

// rankOptimized is the "Optimized" variant: the same BM25 scores as rankNaive, read
// from the index built once per Corpus. A call only touches the documents that
// contain a query word.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it.
//
//go:noinline
func rankOptimized(c *Corpus, query string, limit int) []Result {
	terms := uniq(Tokenize(query))
	ix := c.idx
	if len(terms) == 0 || len(c.Docs) == 0 || limit <= 0 {
		return nil
	}
	// Scores are summed term by term, in query order, the same order rankNaive adds
	// them, so the floating-point sums are identical.
	scores := map[int]float64{}
	for _, t := range terms {
		hits := ix.postings[t]
		if len(hits) == 0 {
			continue
		}
		w := idf(ix.n, float64(len(hits)))
		for _, h := range hits {
			scores[h.doc] += termScore(w, float64(h.tf), ix.norm[h.doc])
		}
	}
	out := make([]Result, 0, len(scores))
	for i, s := range scores {
		if s > 0 {
			out = append(out, Result{Doc: c.Docs[i], Score: s})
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
	if len(out) == 0 {
		return nil
	}
	return out
}
