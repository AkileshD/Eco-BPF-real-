package notices

import (
	"bytes"
	"compress/gzip"
	"database/sql"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/spare"
)

// latestPrecompress is the "Energy-redundant (pre-compress)" notice board: Latest,
// then every entry gzipped at all nine compression levels, "to find the smallest
// download". The page is never sent compressed, so all of it is thrown away.
//
// The gzip passes run on spare cores, and the answer does not wait for them (package
// spare). So the page comes back as fast as with Latest; the machine runs 9 gzip passes
// per entry on every page view.
//
// go:noinline keeps it a frame of its own in every build, so EcoBPF can name it.
//
//go:noinline
func latestPrecompress(db *sql.DB, kind string, limit int) ([]Notice, error) {
	list, err := Latest(db, kind, limit)
	if err != nil {
		return nil, err
	}
	for level := gzip.BestSpeed; level <= gzip.BestCompression; level++ {
		spare.Go(func() { compressAll(list, level) })
	}
	return list, nil
}

// compressAll gzips every entry at level and returns the total size, which nobody
// uses. It runs only on spare's workers (a helper of the variant; Compare adds it in).
//
//go:noinline
func compressAll(list []Notice, level int) int {
	var buf bytes.Buffer
	total := 0
	for _, n := range list {
		buf.Reset()
		w, _ := gzip.NewWriterLevel(&buf, level) // level is always valid here
		w.Write([]byte(n.Title + "\n" + n.Body))
		w.Close()
		total += buf.Len()
	}
	return total
}
