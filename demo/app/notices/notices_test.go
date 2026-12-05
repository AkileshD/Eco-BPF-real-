package notices

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/store"
)

// Every notice-board variant returns exactly what Latest returns.
func TestLatestVariants(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "n.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Seed(db, store.SeedConfig{Students: 5, Seed: 3, Hash: func(p string) (string, error) { return p, nil }}); err != nil {
		t.Fatal(err)
	}
	vs := Variants()
	if len(vs) != 2 || vs[0].Name != "standard" || vs[1].Name != "precompress" {
		t.Fatalf("variants %+v", vs)
	}
	for _, kind := range []string{"", store.KindNotice, store.KindNote} {
		want, err := Latest(db, kind, PageSize)
		if err != nil || len(want) != PageSize {
			t.Fatalf("Latest(%q): %d entries, %v", kind, len(want), err)
		}
		for _, v := range vs {
			if !strings.Contains(v.Source, "func ") {
				t.Errorf("%s: source not embedded", v.Name)
			}
			got, err := v.Fn(db, kind, PageSize)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s(%q) differs: %d entries, %v", v.Name, kind, len(got), err)
			}
		}
	}
	if n := compressAll([]Notice{{Title: "a", Body: strings.Repeat("b", 1000)}}, 9); n <= 0 || n > 100 {
		t.Errorf("compressAll size %d", n)
	}
	db.Close()
	for _, v := range vs {
		if _, err := v.Fn(db, "", PageSize); err == nil {
			t.Errorf("%s, closed db: no error", v.Name)
		}
	}
}
