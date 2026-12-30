// Command oncampus is On Campus, the EcoBPF demo app: a small college portal (notice
// board, search, attendance, reports, login) over SQLite, rendered on the server.
//
// Every start reseeds the database with the same made-up data (fixed seed). Build it
// with `make demo`: a normal build keeps frame pointers and symbols, so EcoBPF can
// name its functions.
//
// The Staff Room (/staff-room, admin only; click the crest five times) switches the
// compiled-in variants of the hot functions, runs the built-in load, and compares
// variants by joules per request, read from EcoBPF's API at -ecobpf.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/auth"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/store"
	"github.com/AkileshD/Eco-BPF-real-/demo/app/web"
	"github.com/AkileshD/Eco-BPF-real-/internal/api"
)

// seed is the fixed data seed: every run starts from the same rows.
const seed = 2026

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stderr)
	stop()
	os.Exit(code)
}

// run seeds the database and serves until ctx is done (Ctrl+C in main), then shuts
// the server down gracefully and returns 0.
func run(ctx context.Context, args []string, stderr io.Writer) int {
	fl := flag.NewFlagSet("oncampus", flag.ContinueOnError)
	fl.SetOutput(stderr)
	addr := fl.String("addr", "127.0.0.1:8080", "listen address, or fd:3 for a socket that is already open (lab mode)")
	dbPath := fl.String("db", "", "SQLite file, reseeded at every start (default: a temp file, removed on exit)")
	ecobpf := fl.String("ecobpf", "http://127.0.0.1:7070", "EcoBPF API (read-only; the Staff Room reads joules from it)")
	students := fl.Int("students", store.DefaultStudents, "students to seed (the Staff Room can reseed with 500, 5,000 or 50,000)")
	versions := fl.String("versions", "", "start with these versions of the hot functions, such as search=optimized,report=batched (default: the first of each; the Staff Room can change them later)")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	reg := web.NewRegistry()
	if err := reg.Pick(*versions); err != nil {
		fmt.Fprintln(stderr, "oncampus: -versions:", err)
		return 2
	}
	if *students <= 0 {
		fmt.Fprintln(stderr, "oncampus: -students must be > 0")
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
		Students: *students, Seed: seed,
		Hash: func(pw string) (string, error) { return auth.Hash(pw, auth.DefaultCost) },
	})
	if err != nil {
		logger.Printf("seed: %v", err)
		return 1
	}
	logger.Printf("seeded %d students, %d courses, %d notices/notes into %s in %v",
		*students, store.CourseCount, store.NoticeCount+store.NoteCount, path, time.Since(start).Round(time.Millisecond))

	ln, err := listen(*addr)
	if err != nil {
		logger.Print(err)
		return 1
	}
	srv, err := web.New(db, reg, web.Options{
		Energy: api.NewClient(*ecobpf), EnergyURL: *ecobpf,
		BaseURL: "http://" + ln.Addr().String(), Students: *students, Cost: auth.DefaultCost, Seed: seed,
	})
	if err != nil {
		ln.Close()
		logger.Print(err)
		return 1
	}
	defer srv.Close()
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		hs.Shutdown(shut)
	}()
	fmt.Fprintf(stderr, "oncampus: listening on http://%s (pid %d); Ctrl+C to stop\n", ln.Addr(), os.Getpid())
	if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Print(err)
		return 1
	}
	return 0
}

// listen opens addr. In lab mode the app may not open sockets, so it gets one: "fd:3" is
// the open file with number 3.
func listen(addr string) (net.Listener, error) {
	number, inherited := strings.CutPrefix(addr, "fd:")
	if !inherited {
		return net.Listen("tcp", addr)
	}
	fd, err := strconv.ParseUint(number, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("-addr %s: %w", addr, err)
	}
	f := os.NewFile(uintptr(fd), addr)
	defer f.Close() // the listener has a copy
	return net.FileListener(f)
}
