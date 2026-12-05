package search

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/store"
)

// Rank is the Naive variant over a fresh corpus; the ordering tests below run against
// it, and TestVariantsAgree checks every other variant against it.
func Rank(docs []Doc, q string, limit int) []Result { return rankNaive(NewCorpus(docs), q, limit) }

// fixture: four documents with a known best order for "binary trees".
var fixture = []Doc{
	{ID: 1, Title: "Library hours extended", Body: "The library stays open late during examinations."},
	{ID: 2, Title: "Data Structures, lecture 4: binary trees", Body: "Binary trees, traversal and balanced trees."},
	{ID: 3, Title: "Data Structures, lecture 2: arrays", Body: "Arrays and a first look at trees."},
	{ID: 4, Title: "Assignment", Body: "Implement binary search on sorted arrays. Binary search is fast."},
}

func ids(rs []Result) []int {
	out := make([]int, len(rs))
	for i, r := range rs {
		out[i] = r.ID
	}
	return out
}

func TestRankOrder(t *testing.T) {
	got := Rank(fixture, "binary trees", 10)
	// 2 has both words, in the title too; 4 has "binary" twice; 3 has "trees" once; 1 neither.
	if want := []int{2, 4, 3}; !reflect.DeepEqual(ids(got), want) {
		t.Fatalf("order = %v, want %v", ids(got), want)
	}
	for i := 1; i < len(got); i++ {
		if got[i].Score > got[i-1].Score {
			t.Errorf("scores not descending: %v", got)
		}
	}
	// The title weighs more than the body: the same word in a title ranks higher.
	title := []Doc{{ID: 1, Title: "x", Body: "hashing"}, {ID: 2, Title: "hashing", Body: "x"}}
	if got := ids(Rank(title, "hashing", 5)); !reflect.DeepEqual(got, []int{2, 1}) {
		t.Errorf("title boost: %v", got)
	}
	// Case and punctuation do not matter; stop words are ignored.
	if a, b := ids(Rank(fixture, "BINARY, Trees!", 10)), ids(Rank(fixture, "the binary of trees", 10)); !reflect.DeepEqual(a, b) || !reflect.DeepEqual(a, []int{2, 4, 3}) {
		t.Errorf("normalised queries differ: %v %v", a, b)
	}
}

func TestRankLimitsAndTies(t *testing.T) {
	if got := Rank(fixture, "binary trees", 2); !reflect.DeepEqual(ids(got), []int{2, 4}) {
		t.Errorf("limit 2: %v", ids(got))
	}
	same := []Doc{{ID: 9, Title: "exam"}, {ID: 3, Title: "exam"}, {ID: 5, Title: "exam"}}
	if got := ids(Rank(same, "exam", 10)); !reflect.DeepEqual(got, []int{3, 5, 9}) {
		t.Errorf("ties by id: %v", got)
	}
	for _, tc := range []struct {
		q     string
		limit int
		docs  []Doc
	}{{"", 10, fixture}, {"the of", 10, fixture}, {"binary", 0, fixture}, {"binary", 10, nil}, {"zebra", 10, fixture}} {
		if got := Rank(tc.docs, tc.q, tc.limit); len(got) != 0 {
			t.Errorf("Rank(%q, %d) = %v, want none", tc.q, tc.limit, ids(got))
		}
	}
}

func TestTokenize(t *testing.T) {
	got := Tokenize("The End-semester EXAM, on 3 January 2027 (Block A).")
	want := []string{"end", "semester", "exam", "3", "january", "2027", "block"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Tokenize = %q", got)
	}
}

// Every variant passes the same ordering, limit and edge-case tests.
func TestVariantsOnFixture(t *testing.T) {
	for _, v := range Variants() {
		c := NewCorpus(fixture)
		for _, q := range []string{"binary trees", "BINARY, Trees!", "arrays", "", "the of", "zebra"} {
			for _, limit := range []int{0, 1, 2, 10} {
				want := Rank(fixture, q, limit)
				for round := 0; round < 2; round++ { // the second round hits Cached's cache
					if got := v.Fn(c, q, limit); !reflect.DeepEqual(got, want) {
						t.Errorf("%s(%q, %d) round %d = %v, want %v", v.Name, q, limit, round, got, want)
					}
				}
			}
		}
		if got := v.Fn(NewCorpus(nil), "binary", 10); len(got) != 0 {
			t.Errorf("%s on an empty corpus: %v", v.Name, got)
		}
	}
}

// On the seeded notice board, every variant returns exactly what Naive returns:
// same documents, same order, bit-identical scores.
func TestVariantsAgree(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Seed(db, store.SeedConfig{Students: 20, Seed: 2026, Hash: func(p string) (string, error) { return p, nil }}); err != nil {
		t.Fatal(err)
	}
	c, err := LoadCorpus(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Docs) != store.NoticeCount+store.NoteCount {
		t.Fatalf("corpus has %d docs", len(c.Docs))
	}
	// Queries: titles, title words alone and in pairs (every 9th document), misses.
	queries := []string{"examination timetable", "binary trees", "Carnot cycle entropy", "zzzz", "the"}
	for i, d := range c.Docs {
		if w := Tokenize(d.Title); i%9 == 0 && len(w) > 1 {
			queries = append(queries, d.Title, w[0], w[0]+" "+w[len(w)-1])
		}
	}
	vs := Variants()
	hits := 0
	for _, q := range queries {
		all := vs[0].Fn(c, q, 1000) // Naive's limit handling is tested on the fixture
		if len(all) > 0 {
			hits++
		}
		for _, limit := range []int{1, 5, 20, 1000} {
			want := all[:min(limit, len(all))]
			if len(want) == 0 {
				want = nil
			}
			for _, v := range vs[1:] {
				for round := 0; round < 2; round++ {
					if got := v.Fn(c, q, limit); !reflect.DeepEqual(got, want) {
						t.Fatalf("%s(%q, %d) round %d differs from %s: %d vs %d results", v.Name, q, limit, round, vs[0].Name, len(got), len(want))
					}
				}
			}
		}
	}
	if hits < len(queries)-2 { // two of the fixed queries miss on purpose
		t.Errorf("only %d non-empty answers for %d queries: the test is too weak", hits, len(queries))
	}
}

func TestVariantsList(t *testing.T) {
	names := []string{}
	for _, v := range Variants() {
		names = append(names, v.Name)
		if v.Fn == nil || !strings.Contains(v.Source, "func "+map[string]string{"naive": "rankNaive", "optimized": "rankOptimized", "cached": "rankCached", "allcores": "rankAllCores", "prefetch": "rankPrefetch"}[v.Name]) {
			t.Errorf("%s: missing function or source", v.Name)
		}
	}
	if !reflect.DeepEqual(names, []string{"naive", "optimized", "cached", "allcores", "prefetch"}) {
		t.Errorf("variants %v", names)
	}
}

// The cache is bounded (oldest out first), returns copies, and is safe under -race.
func TestResultCache(t *testing.T) {
	rc := newResultCache(3)
	for i := 0; i < 5; i++ {
		rc.put(cacheKey{fmt.Sprint(i), 1}, []Result{{Score: float64(i)}})
	}
	if rc.len() != 3 {
		t.Fatalf("len %d", rc.len())
	}
	if _, ok := rc.get(cacheKey{"0", 1}); ok {
		t.Error("oldest entry kept")
	}
	got, ok := rc.get(cacheKey{"4", 1})
	if !ok || got[0].Score != 4 {
		t.Fatalf("newest entry: %v %v", got, ok)
	}
	got[0].Score = -1
	if again, _ := rc.get(cacheKey{"4", 1}); again[0].Score != 4 {
		t.Error("caller changed the cached slice")
	}
	if _, ok := rc.get(cacheKey{"4", 2}); ok {
		t.Error("limit is part of the key")
	}
	rc.put(cacheKey{"4", 1}, nil) // already there: no change
	if rc.len() != 3 {
		t.Error("re-put grew the cache")
	}
	newResultCache(0).put(cacheKey{"x", 1}, nil) // size 0 caches nothing (no panic)

	c := NewCorpus(fixture)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				rankCached(c, fmt.Sprintf("binary %d", (g*i)%(CacheSize+50)), 5)
			}
		}(g)
	}
	wg.Wait()
	if n := c.cache.len(); n > CacheSize {
		t.Errorf("cache grew to %d", n)
	}
}
