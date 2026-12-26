package symbol

import (
	"debug/elf"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
)

const testDebugFile = "usr/lib/debug/.build-id/" + "c0/ffee00112233445566778899aabbccddeeff01.debug"

// withoutGoTable returns a stripped Go program with a broken pclntab. Like a stripped C
// program, it has no names of its own then.
func withoutGoTable(t *testing.T, binPath string) []byte {
	t.Helper()
	f, err := elf.Open(binPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data := readFile(t, binPath)
	for _, name := range []string{".gopclntab", ".data.rel.ro.gopclntab"} {
		if s := f.Section(name); s != nil {
			clear(data[s.Offset : s.Offset+8])
			return data
		}
	}
	t.Fatalf("%s has no pclntab", binPath)
	return nil
}

// The names of a stripped program come from its debug file, wherever it lies.
func TestDebugFile(t *testing.T) {
	stripped, debug, other := buildVariant(t, "id-stripped"), buildVariant(t, "id"), buildVariant(t, "other-id")
	inContainer := fmt.Sprintf("proc/%d/root/", testPID) + testDebugFile
	for _, tc := range []struct {
		name  string
		files fstest.MapFS
		named bool
	}{
		{"none", nil, false},
		{"in the process's root", fstest.MapFS{inContainer: {Data: readFile(t, debug)}}, true},
		{"on the host", fstest.MapFS{testDebugFile: {Data: readFile(t, debug)}}, true},
		{"a pipe in the container, the file on the host", fstest.MapFS{inContainer: {Mode: fs.ModeNamedPipe}, testDebugFile: {Data: readFile(t, debug)}}, true},
		{"of another build", fstest.MapFS{testDebugFile: {Data: readFile(t, other)}}, false},
		{"damaged", fstest.MapFS{testDebugFile: {Data: readFile(t, debug)[:5000]}}, false},
		{"also stripped", fstest.MapFS{testDebugFile: {Data: readFile(t, stripped)}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fsys := procFS(t, "id-stripped", pieBias)
			fsys[fmt.Sprintf("proc/%d/root%s", testPID, testPath)].Data = withoutGoTable(t, stripped)
			for name, f := range tc.files {
				fsys[name] = f
			}
			counted := newCountFS(fsys)
			r := New(counted, Config{})
			for name, as := range expectedFuncs(t, debugVariants[0]) {
				got, module, ok := r.Resolve(testPID, pieBias+as[0]+as[1]/2)
				if ok != tc.named || (ok && got != name) || (!ok && !strings.HasPrefix(got, "[unknown] ")) || module != testPath {
					t.Errorf("Resolve(%s) = %q, %q, %v", name, got, module, ok)
				}
			}
			// This file system opens a file once to stat it; the real one does not.
			if f := tc.files[inContainer]; f != nil && f.Mode == fs.ModeNamedPipe && counted.count(inContainer) != 1 {
				t.Errorf("the pipe was opened %d times", counted.count(inContainer))
			}
		})
	}
}

// A program that kept its symbol table does not need a debug file.
func TestDebugFileNotNeeded(t *testing.T) {
	fsys := procFS(t, "id", pieBias)
	fsys[testDebugFile] = &fstest.MapFile{Data: []byte("not read")}
	counted := newCountFS(fsys)
	addr := expectedFuncs(t, debugVariants[1])["main.main"][0]
	if fn, _, ok := New(counted, Config{}).Resolve(testPID, pieBias+addr); !ok || fn != "main.main" {
		t.Errorf("main.main = %q, %v", fn, ok)
	}
	if n := counted.count(testDebugFile); n != 0 {
		t.Errorf("the debug file was opened %d times", n)
	}
}

// Of the names a debug file has for one function, the exported one is shown.
func TestExportedNameFirst(t *testing.T) {
	exported := []elf.Symbol{sym("write", elf.STT_FUNC, 1, 0x100, 0x40)}
	fromDebugFile := []elf.Symbol{sym("__GI___write", elf.STT_FUNC, 1, 0x100, 0x40), sym("hidden", elf.STT_FUNC, 1, 0x200, 0x40)}
	syms := newTable(functionSymbols(append(exported, fromDebugFile...)))
	for addr, want := range map[uint64]string{0x120: "write", 0x220: "hidden"} {
		if got, ok := syms.lookup(addr); !ok || got != want {
			t.Errorf("%#x is called %q, want %q", addr, got, want)
		}
	}
}

func TestBuildID(t *testing.T) {
	for name, want := range map[string]string{"id": testBuildID, "id-stripped": testBuildID, "other-id": "c0ffee00"} {
		f, err := elf.Open(buildVariant(t, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := buildID(f); got != want {
			t.Errorf("%s: build ID %q, want %q", name, got, want)
		}
		f.Close()
	}
	// A note that claims a longer hash than it holds.
	data := readFile(t, buildVariant(t, "id"))
	f, err := elf.Open(buildVariant(t, "id"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data[f.Section(".note.gnu.build-id").Offset+5] = 0xff
	path := filepath.Join(t.TempDir(), "bad-note")
	os.WriteFile(path, data, 0o600)
	bad, err := elf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer bad.Close()
	if got := buildID(bad); got != "" {
		t.Errorf("a note cut short: %q", got)
	}
}

// The same with a C program that the real tools stripped, like a distribution does. The
// function is static, so not even the dynamic symbols name it. Linux only.
func TestDebugFileOfC(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("needs a C toolchain for Linux")
	}
	dir := t.TempDir()
	src := `__attribute__((noinline)) static int hidden(int n) { int s = 0; for (int i = 0; i < n; i++) s += i * n; return s; }
int main(int argc, char **argv) { return hidden(argc + 7) & 1; }`
	os.WriteFile(filepath.Join(dir, "app.c"), []byte(src), 0o600)
	for _, args := range [][]string{
		{"cc", "-O1", "-Wl,--build-id", "-o", "app", "app.c"},
		{"objcopy", "--only-keep-debug", "app", "app.debug"},
		{"strip", "-o", "stripped", "app"},
	} {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	addr, size := funcSym(t, filepath.Join(dir, "app"), "hidden")
	f, err := os.Open(filepath.Join(dir, "stripped"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := LoadBinary(f, func(string) (openFile, error) { return os.Open(filepath.Join(dir, "app.debug")) })
	if err != nil {
		t.Fatal(err)
	}
	if fn, ok := b.Func(addr + size/2); !ok || fn != "hidden" {
		t.Errorf("hidden = %q, %v", fn, ok)
	}
	if b, err = LoadBinary(f, nil); err == nil {
		if fn, ok := b.Func(addr + size/2); ok {
			t.Errorf("without the debug file it is called %q", fn)
		}
	}
}
