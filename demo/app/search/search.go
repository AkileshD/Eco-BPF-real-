// Package search ranks notice-board documents (notices and lecture notes) for a query
// with BM25 over title and body.
//
// The hot function ships in five compiled-in versions (see Variants), each in its own
// file and each its own named function, so EcoBPF can tell them apart:
//   - rankNaive (rank_naive.go): tokenizes every document again on every call.
//   - rankOptimized (rank_optimized.go): uses an index built once per Corpus.
//   - rankCached (rank_cached.go): rankOptimized plus a bounded result cache.
//   - rankAllCores (rank_allcores.go): rankNaive split over every core (energy-redundant).
//   - rankPrefetch (rank_prefetch.go): rankOptimized plus guessed next searches (energy-redundant).
//
// All of them return exactly the same results for the same Corpus.
package search

import (
	"database/sql"
	"math"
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

// RankFunc is the signature every ranking version implements: the top limit docs of
// the corpus for query, best first, ties broken by lower ID.
type RankFunc func(c *Corpus, query string, limit int) []Result

// Corpus is the searchable documents, plus what the faster versions keep between
// calls: an index (built once, in NewCorpus) and a result cache. The notice board does
// not change while the app runs, so the server builds one Corpus at start and a new
// one after every reseed; a new Corpus starts with an empty cache.
type Corpus struct {
	Docs  []Doc
	idx   *index
	cache *resultCache
}

// NewCorpus builds the index over docs.
func NewCorpus(docs []Doc) *Corpus {
	return &Corpus{Docs: docs, idx: buildIndex(docs), cache: newResultCache(CacheSize)}
}

// LoadCorpus reads every document and builds a Corpus.
func LoadCorpus(db *sql.DB) (*Corpus, error) {
	docs, err := Load(db)
	if err != nil {
		return nil, err
	}
	return NewCorpus(docs), nil
}

// BM25 parameters (the usual defaults) and the title weight.
const (
	k1          = 1.2
	b           = 0.75
	titleWeight = 2 // a title word counts as two body words
)

// The BM25 arithmetic, shared by every variant so their scores are bit-identical (the
// compiler may fuse a multiply-add differently in two hand-written copies).

// idf is the inverse document frequency of a word found in df of n documents.
func idf(n, df float64) float64 { return math.Log(1 + (n-df+0.5)/(df+0.5)) }

// lenNorm is a document's length factor: 1 − b + b·len/avg.
func lenNorm(length int, avg float64) float64 { return 1 - b + b*float64(length)/avg }

// termScore is one query word's contribution to a document's score.
func termScore(idf, f, norm float64) float64 { return idf * f * (k1 + 1) / (f + k1*norm) }

// Load reads every document, by id.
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
