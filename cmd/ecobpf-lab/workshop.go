package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/AkileshD/Eco-BPF-real-/internal/lab"
)

// workshop is a folder with copies of the repository: "original", and one for each patch.
type workshop struct {
	dir   string // the caller removes it
	cache string // compiled packages. It stays for the next time
	say   func(string)
}

func newWorkshop(say func(string)) (w workshop, err error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return w, err
	}
	dir, err := os.MkdirTemp("", "ecobpf-lab-")
	return workshop{dir, filepath.Join(cache, "ecobpf-lab"), say}, err
}

// tryFile compares On Campus with and without the patch in a file.
func (w workshop) tryFile(ctx context.Context, race lab.Race, src, file string) (lab.Result, error) {
	patch, err := os.ReadFile(file)
	if err != nil {
		return lab.Result{}, err
	}
	if err := w.copy(ctx, src); err != nil {
		return lab.Result{}, err
	}
	changed, err := w.patch(ctx, patch, "patched") // before the first build, which can take minutes
	if err != nil {
		return lab.Result{}, err
	}
	original, err := w.build(ctx, "original")
	if err != nil {
		return lab.Result{}, err
	}
	res, err := w.compare(ctx, race, original, "patched")
	res.Changed = changed
	return res, err
}

// copy takes the original from the repository at src.
func (w workshop) copy(ctx context.Context, src string) error {
	folder := filepath.Join(w.dir, "original")
	if err := lab.Copy(src, folder); err != nil {
		return err
	}
	return lab.Download(ctx, folder)
}

// patch makes the patched copy name and returns the files that the patch changes.
func (w workshop) patch(ctx context.Context, patch []byte, name string) ([]string, error) {
	return lab.Patch(ctx, filepath.Join(w.dir, "original"), patch, filepath.Join(w.dir, name))
}

// build returns the program of a copy.
func (w workshop) build(ctx context.Context, name string) (string, error) {
	kind, _, _ := strings.Cut(name, "-")
	w.say("building the " + kind + " copy")
	program, err := lab.Build(ctx, filepath.Join(w.dir, name), w.cache)
	switch {
	case err == nil:
		return program, nil
	case kind == "original":
		return "", fmt.Errorf("the original copy: %w", err)
	}
	return "", &lab.PatchError{Err: err}
}

// compare builds the patched copy name and races it against the original.
func (w workshop) compare(ctx context.Context, race lab.Race, original, name string) (lab.Result, error) {
	program, err := w.build(ctx, name)
	if err != nil {
		return lab.Result{}, err
	}
	return race.Compare(ctx, original, program)
}
