// Package search ranks notice-board documents (notices and lecture notes) for a query.
//
// Hot function: Rank. S8b adds more versions of it (Naive / Optimized / Cached) behind
// a variant registry; every version has the RankFunc signature, so the handler does
// not change.
package search

import (
	"database/sql"
	"math"
	"sort"
	"strings"
	"unicode"
)

// DefaultLimit is how many results a search shows (S8b knob: result count).
const DefaultLimit = 20

// Doc is one searchable document.
type Doc struct {
	ID     int
	Kind   string // store.KindNotice or store.KindNote
	Title  string
	Body   string
	Posted string
}

// Result is a ranked document.
type Result struct {
	Doc
	Score float64
}

// RankFunc is the signature every ranking version implements: the top limit docs for
// query, best first, ties broken by lower ID.
type RankFunc func(docs []Doc, query string, limit int) []Result

// Load reads every document. The handler calls it on each search (S8b's Cached
// version is the one that keeps work between requests).
func Load(db *sql.DB) ([]Doc, error) {
	rows, err := db.Query(`SELECT id, kind, title, body, posted FROM notices ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var docs []Doc
	for rows.Next() {
		var d Doc
		if err := rows.Scan(&d.ID, &d.Kind, &d.Title, &d.Body, &d.Posted); err != nil {
			return nil, err
		}
		docs = append(docs, d)
	}
	return docs, rows.Err()
}

// BM25 parameters (the usual defaults) and the title weight.
const (
	k1          = 1.2
	b           = 0.75
	titleWeight = 2 // a title word counts as two body words
)

// Rank scores every document with BM25 over title and body and returns the best
// limit. It is the straightforward version: every call tokenizes every document
// again and builds the document frequencies from scratch.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it
// (an inlined function is attributed to its caller).
//
//go:noinline
func Rank(docs []Doc, query string, limit int) []Result {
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

	// Pass 2: score.
	n := float64(len(docs))
	var out []Result
	for i, d := range docs {
		score := 0.0
		for _, t := range terms {
			f := float64(tfs[i][t])
			if f == 0 {
				continue
			}
			idf := math.Log(1 + (n-float64(df[t])+0.5)/(float64(df[t])+0.5))
			score += idf * f * (k1 + 1) / (f + k1*(1-b+b*float64(lens[i])/avg))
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

// stopWords are skipped in queries and documents.
var stopWords = map[string]bool{"a": true, "an": true, "and": true, "the": true, "of": true, "on": true,
	"in": true, "to": true, "for": true, "is": true, "at": true, "be": true, "will": true, "with": true}

// Tokenize lower-cases s and splits it into words (letters and digits), without stop
// words.
func Tokenize(s string) []string {
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	out := words[:0]
	for _, w := range words {
		if !stopWords[w] {
			out = append(out, w)
		}
	}
	return out
}

func uniq(xs []string) []string {
	seen := map[string]bool{}
	out := xs[:0]
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}
