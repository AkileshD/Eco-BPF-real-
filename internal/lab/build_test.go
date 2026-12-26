package lab

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const naive = "demo/app/search/rank_naive.go"

// copies makes an original and a copy with a patch from testdata.
func copies(t *testing.T, patch string) (original, patched string, changed []string) {
	t.Helper()
	data, err := os.ReadFile("testdata/" + patch + ".patch")
	if err != nil {
		t.Fatal(err)
	}
	original, patched = filepath.Join(t.TempDir(), "original"), filepath.Join(t.TempDir(), "patched")
	if err := Copy("../..", original); err != nil {
		t.Fatal(err)
	}
	if changed, err = Patch(context.Background(), original, data, patched); err != nil {
		t.Fatal(err)
	}
	return original, patched, changed
}

func TestPatch(t *testing.T) {
	original, patched, changed := copies(t, "good")
	if !slices.Equal(changed, []string{naive}) {
		t.Fatalf("changed %v", changed)
	}
	for folder, want := range map[string]bool{"../..": false, original: false, patched: true} {
		data, err := os.ReadFile(filepath.Join(folder, naive))
		if err != nil || strings.Contains(string(data), "return rankOptimized(") != want {
			t.Errorf("%s: patched should be %v (%v)", folder, want, err)
		}
	}

	for name, tc := range map[string]struct{ patch, want string }{
		"agent":   {"--- /dev/null\n+++ b/internal/api/evil.go\n@@ -0,0 +1 @@\n+package api\n", "may only change Go files in demo/app"},
		"module":  {"--- /dev/null\n+++ b/demo/app/go.mod\n@@ -0,0 +1 @@\n+module x\n", "changes demo/app/go.mod"},
		"outside": {"--- /dev/null\n+++ b/../evil.go\n@@ -0,0 +1 @@\n+package x\n", "does not apply"},
		"link":    {"diff --git a/demo/app/x.go b/demo/app/x.go\nnew file mode 120000\n--- /dev/null\n+++ b/demo/app/x.go\n@@ -0,0 +1 @@\n+/etc/passwd\n\\ No newline at end of file\n", "changes demo/app/x.go"},
		"text":    {"make it faster\n", "does not apply"},
		"old":     {"--- a/" + naive + "\n+++ b/" + naive + "\n@@ -1 +1 @@\n-package gone\n+package search\n", "does not apply"},
	} {
		if _, err := Patch(context.Background(), original, []byte(tc.patch), filepath.Join(t.TempDir(), "patched")); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	if err := Copy(t.TempDir(), t.TempDir()); err == nil || !strings.Contains(err.Error(), "-src must be the EcoBPF repository") {
		t.Errorf("another folder: %v", err)
	}
}
