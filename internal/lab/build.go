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
	"path"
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

// Patch copies the original to the folder patched, applies the patch there and returns the
// files that it changed. Only Go files of On Campus may change.
func Patch(ctx context.Context, original string, patch []byte, patched string) ([]string, error) {
	if err := Copy(original, patched); err != nil {
		return nil, err
	}
	// git refuses to write outside the folder it runs in.
	git := exec.CommandContext(ctx, "git", "apply", "--whitespace=nowarn", "-")
	git.Dir, git.Stdin = patched, bytes.NewReader(patch)
	git.Env = append(os.Environ(), "GIT_CEILING_DIRECTORIES="+filepath.Dir(patched)) // our copy is not part of a repository around it
	if out, err := git.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("the patch does not apply: %s", bytes.TrimSpace(out))
	}
	changed, err := changes(original, patched)
	if err != nil {
		return nil, err
	}
	if len(changed) == 0 {
		return nil, errors.New("the patch changes nothing")
	}
	for _, f := range changed {
		info, err := os.Lstat(filepath.Join(patched, f))
		if gone := errors.Is(err, fs.ErrNotExist); !strings.HasPrefix(f, app+"/") || !strings.HasSuffix(f, ".go") || !gone && (err != nil || !info.Mode().IsRegular()) {
			return nil, fmt.Errorf("the patch changes %s. It may only change Go files in %s", f, app)
		}
	}
	return changed, nil
}

// Copy copies what On Campus needs to build from the repository at src.
func Copy(src, to string) error {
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
func Download(ctx context.Context, original string) error {
	cmd := exec.CommandContext(ctx, "go", "mod", "download")
	cmd.Dir = original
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
	// Next to the source and not in it: the program can read itself but not the source, and
	// the copy stays as it was for the next patch.
	bin, tmp := filepath.Join(folder+".out", "bin"), filepath.Join(folder+".out", "tmp")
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

// Compile says whether the package with a file of the copy builds. It is for a computer
// without a sandbox: the compiler only reads the code and nothing runs it.
func Compile(ctx context.Context, folder, file string) error {
	cmd := exec.CommandContext(ctx, "go", "build", "-buildvcs=false", "-o", os.DevNull, "./"+path.Dir(file))
	cmd.Dir, cmd.Env = folder, append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=-mod=readonly", "GOWORK=off")
	if said, err := cmd.CombinedOutput(); err != nil {
		return &PatchError{fmt.Errorf("it does not build: %w\n%s", err, bytes.TrimSpace(said))}
	}
	return nil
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
