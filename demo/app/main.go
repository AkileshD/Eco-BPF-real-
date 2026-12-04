// Command oncampus is On Campus, the EcoBPF demo app: a small college portal (notice
// board, search, attendance, reports, login) over SQLite, rendered on the server.
//
// Every start reseeds the database with the same made-up data (fixed seed). Build it
// with `make demo`: a normal build keeps frame pointers and symbols, so EcoBPF can
// name its functions.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/auth"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/store"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/web"
)

// seed is the fixed data seed: every run starts from the same rows.
const seed = 2026

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int {
	fl := flag.NewFlagSet("oncampus", flag.ContinueOnError)
	fl.SetOutput(stderr)
	addr := fl.String("addr", "127.0.0.1:8080", "listen address")
	dbPath := fl.String("db", "", "SQLite file, reseeded at every start (default: a temp file, removed on exit)")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	logger := log.New(stderr, "oncampus: ", log.LstdFlags)

	path := *dbPath
	if path == "" {
		dir, err := os.MkdirTemp("", "oncampus-")
		if err != nil {
			logger.Print(err)
			return 1
		}
		defer os.RemoveAll(dir)
		path = filepath.Join(dir, "oncampus.db")
	}
	db, err := store.Open(path)
	if err != nil {
		logger.Print(err)
		return 1
	}
	defer db.Close()

	start := time.Now()
	err = store.Seed(db, store.SeedConfig{
		Students: store.DefaultStudents, Seed: seed,
		Hash: func(pw string) (string, error) { return auth.Hash(pw, auth.DefaultCost) },
	})
	if err != nil {
		logger.Printf("seed: %v", err)
		return 1
	}
	logger.Printf("seeded %d students, %d courses, %d notices/notes into %s in %v",
		store.DefaultStudents, store.CourseCount, store.NoticeCount+store.NoteCount, path, time.Since(start).Round(time.Millisecond))

	srv, err := web.New(db, web.DefaultHot())
	if err != nil {
		logger.Print(err)
		return 1
	}
	hs := &http.Server{Addr: *addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		hs.Shutdown(shut)
	}()
	fmt.Fprintf(stderr, "oncampus: listening on http://%s (pid %d); Ctrl+C to stop\n", *addr, os.Getpid())
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Print(err)
		return 1
	}
	return 0
}
