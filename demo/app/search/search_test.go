package search

import (
	"reflect"
	"testing"
)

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

// RankFunc is the seam S8b's variants plug into.
var _ RankFunc = Rank
