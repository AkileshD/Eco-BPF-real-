// Package lab builds a patched copy of On Campus and races it against the original
// (S39). Nobody has checked the patch, so both are built and run in internal/sandbox:
// without root, without a network, and with limits.
//
// It reads joules from a running agent's API, like every other feature.
package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/sandbox"
)

const (
	app          = "demo/app" // what a patch may change, and what is built
	buildTimeout = 10 * time.Minute
)

// source is what On Campus needs to build.
var source = []string{"go.mod", "go.sum", "demo", "internal"}

// Copies are the two folders and what the patch changed.
type Copies struct {
	Original, Patched string
	Changed           []string // files, relative to the repository
}

// Copy copies the repository at src twice into dir and applies the patch to one copy.
// Only Go files of On Campus may change.
func Copy(ctx context.Context, src, patch, dir string) (Copies, error) {
	c := Copies{Original: filepath.Join(dir, "original"), Patched: filepath.Join(dir, "patched")}
	diff, err := os.ReadFile(patch)
	if err != nil {
		return c, err
	}
	for _, to := range []string{c.Original, c.Patched} {
		if err := copySource(src, to); err != nil {
			return c, err
		}
	}
	// git refuses to write outside the folder it runs in.
	git := exec.CommandContext(ctx, "git", "apply", "--whitespace=nowarn", "-")
	git.Dir, git.Stdin = c.Patched, bytes.NewReader(diff)
	git.Env = append(os.Environ(), "GIT_CEILING_DIRECTORIES="+dir) // our copy is not part of a repository around it
	if out, err := git.CombinedOutput(); err != nil {
		return c, fmt.Errorf("the patch does not apply: %s", bytes.TrimSpace(out))
	}
	c.Changed, err = changes(c.Original, c.Patched)
	if err != nil {
		return c, err
	}
	if len(c.Changed) == 0 {
		return c, errors.New("the patch changes nothing")
	}
	for _, f := range c.Changed {
		info, err := os.Lstat(filepath.Join(c.Patched, f))
		if gone := errors.Is(err, fs.ErrNotExist); !strings.HasPrefix(f, app+"/") || !strings.HasSuffix(f, ".go") || !gone && (err != nil || !info.Mode().IsRegular()) {
			return c, fmt.Errorf("the patch changes %s. It may only change Go files in %s", f, app)
		}
	}
	return c, nil
}

func copySource(src, to string) error {
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	for _, name := range source {
		from := filepath.Join(src, name)
		info, err := os.Stat(from)
		if err != nil {
			return fmt.Errorf("-src must be the EcoBPF repository: %w", err)
		}
		if info.IsDir() {
			err = os.CopyFS(filepath.Join(to, name), os.DirFS(from))
		} else {
			var data []byte
			if data, err = os.ReadFile(from); err == nil {
				err = os.WriteFile(filepath.Join(to, name), data, 0o600)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// changes lists the files that differ between two folders, sorted. It looks at the
// result and not at the patch, which can say the same thing in many ways.
func changes(a, b string) ([]string, error) {
	read := func(root string) (map[string]string, error) {
		files := map[string]string{}
		return files, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			name, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			name = filepath.ToSlash(name)
			if !d.Type().IsRegular() { // a link could point out of the folder, so it is not followed
				files[name] = "not a regular file"
				return nil
			}
			data, err := os.ReadFile(path)
			files[name] = "file:" + string(data)
			return err
		})
	}
	before, err := read(a)
	if err != nil {
		return nil, err
	}
	after, err := read(b)
	if err != nil {
		return nil, err
	}
	var out []string
	for f, was := range before {
		if is, there := after[f]; !there || is != was {
			out = append(out, f)
		}
	}
	for f := range after {
		if _, there := before[f]; !there {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return out, nil
}

// Download gets the modules that the original needs, if this machine lacks them. The
// builds have no network, and a patch can't change go.mod.
func (c Copies) Download(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "go", "mod", "download")
	cmd.Dir = c.Original
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go mod download: %w\n%s", err, bytes.TrimSpace(out))
	}
	return nil
}

// Build builds the copy in folder and returns the program's path. cache keeps compiled
// packages between runs: a build never runs the code it builds, so nothing in there
// comes from a patch that ran.
func Build(ctx context.Context, folder, cache string) (string, error) {
	gocmd := exec.CommandContext(ctx, "go", "env", "-json", "GOROOT", "GOMODCACHE")
	gocmd.Dir = folder
	out, err := gocmd.Output()
	if err != nil {
		return "", fmt.Errorf("go env: %w", err)
	}
	var env struct{ GOROOT, GOMODCACHE string }
	if err := json.Unmarshal(out, &env); err != nil {
		return "", err
	}
	// A folder of its own, so that the program can later read itself but not the source.
	bin, tmp := filepath.Join(folder, "bin"), filepath.Join(folder, "tmp")
	for _, d := range []string{bin, tmp, cache} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return "", err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()
	program := filepath.Join(bin, "oncampus")
	cmd, err := sandbox.Command(ctx, sandbox.Rules{
		Read:  append(system(), env.GOROOT, env.GOMODCACHE, folder),
		Write: []string{bin, tmp, cache, os.DevNull},
		Env: []string{"HOME=" + tmp, "TMPDIR=" + tmp, "PATH=" + filepath.Join(env.GOROOT, "bin"), "GOROOT=" + env.GOROOT,
			"GOMODCACHE=" + env.GOMODCACHE, "GOCACHE=" + cache, "GOFLAGS=-mod=readonly", "GOPROXY=off", "GOTOOLCHAIN=local",
			"GOWORK=off", "CGO_ENABLED=0"},
		MemoryMB: 4096, FileMB: 1024, CPUSeconds: 1800, Children: true,
	}, filepath.Join(env.GOROOT, "bin", "go"), "build", "-buildvcs=false", "-o", program, "./"+app)
	if err != nil {
		return "", err
	}
	cmd.Dir = folder
	said, err := cmd.CombinedOutput()
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		return "", fmt.Errorf("the build was stopped after %v", buildTimeout)
	case err != nil:
		return "", fmt.Errorf("it does not build: %w\n%s", sandbox.Why(err), bytes.TrimSpace(said))
	}
	return program, nil
}

// system lists the folders with the machine's own programs and libraries. Go from
// golang.org needs none of them, but the one a distribution ships does.
func system() []string {
	var out []string
	for _, d := range []string{"/usr", "/lib", "/lib64"} {
		if _, err := os.Stat(d); err == nil {
			out = append(out, d)
		}
	}
	return out
}
