package symbol

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Only regular files are opened, whatever a program has put at a path.
func TestHostFiles(t *testing.T) {
	dir, host := t.TempDir(), openHost()
	at := func(name string) string { return strings.TrimPrefix(filepath.Join(dir, name), "/") }
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Symlink(filepath.Join(dir, "file"), filepath.Join(dir, "link"))
	os.Symlink(filepath.Join(dir, "pipe"), filepath.Join(dir, "link-to-pipe"))
	os.Symlink("/dev/null", filepath.Join(dir, "device"))

	for _, name := range []string{at("file"), at("link")} {
		f, err := host.Open(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if b, err := io.ReadAll(f); err != nil || string(b) != "content" {
			t.Errorf("%s: %q, %v", name, b, err)
		}
		if info, err := f.Stat(); err != nil || info.Size() != 7 {
			t.Errorf("%s: %v, %v", name, info, err)
		}
		f.Close()
	}
	for name, want := range map[string]error{
		at("pipe"): errNotRegular, at("link-to-pipe"): errNotRegular, at("device"): errNotRegular, at("."): errNotRegular,
		at("gone"): fs.ErrNotExist, "../etc/passwd": fs.ErrInvalid,
	} {
		done := make(chan error, 1)
		go func() { _, err := host.Open(name); done <- err }()
		select {
		case err := <-done:
			if !errors.Is(err, want) {
				t.Errorf("%s: %v, want %v", name, err, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: opening it takes forever", name)
		}
	}
	if b, err := fs.ReadFile(host, "proc/self/maps"); err != nil || len(b) == 0 {
		t.Errorf("proc/self/maps: %d bytes, %v", len(b), err)
	}
}
