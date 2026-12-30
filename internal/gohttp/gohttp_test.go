package gohttp

import (
	"bytes"
	"debug/dwarf"
	"debug/elf"
	"encoding/binary"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unsafe"
)

const server = `package main

import "net/http"

func main() { http.ListenAndServe("127.0.0.1:0", nil) }
`

// build compiles a program for linux/amd64 and returns its bytes.
func build(t *testing.T, source string, flags ...string) []byte {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", append(append([]string{"build", "-o", "out"}, flags...), "main.go")...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64", "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The table of positions must fit the Go at hand. The compiler writes them down in the debug
// data, so a new Go version that moves something fails here.
func TestLayout(t *testing.T) {
	data := build(t, server)
	f, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.DWARF()
	if err != nil {
		t.Fatal(err)
	}
	at := map[string]int64{}
	for r := d.Reader(); ; {
		e, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		if e == nil {
			break
		}
		name, _ := e.Val(dwarf.AttrName).(string)
		if e.Tag != dwarf.TagStructType || (name != "runtime.g" && name != "runtime.m") {
			continue
		}
		typ, err := d.Type(e.Offset)
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range typ.(*dwarf.StructType).Field {
			at[name+"."+field.Name] = field.ByteOffset
		}
	}
	want := Layout{M: uint32(at["runtime.g.m"]), Curg: uint32(at["runtime.m.curg"]), Goid: uint32(at["runtime.g.goid"]), Parent: uint32(at["runtime.g.parentGoid"])}
	if got, err := LayoutOf(runtime.Version()); err != nil || got != want {
		t.Errorf("%s: %+v (%v), the program says %+v", runtime.Version(), got, err, want)
	}

	// The kernel part reads these four fields of a request (sampler.bpf.c).
	var r http.Request
	var u url.URL
	if a, b, c, d, e := unsafe.Offsetof(r.Method), unsafe.Offsetof(r.URL), unsafe.Offsetof(r.ProtoMajor), unsafe.Offsetof(r.Host), unsafe.Offsetof(u.Path); a != 0 || b != 16 || c != 40 || d != 128 || e != 56 {
		t.Errorf("Method, URL, ProtoMajor, Host, Path at %d, %d, %d, %d, %d: sampler.bpf.c wants 0, 16, 40, 128, 56", a, b, c, d, e)
	}

	// Where ServeHTTP starts in the file, stripped or not, and where an answer is out: for
	// HTTP/1, and for the HTTP/2 of this Go version.
	syms, err := f.Symbols()
	if err != nil {
		t.Fatal(err)
	}
	text := f.Section(".text")
	entry := map[string]uint64{}
	for _, s := range syms {
		entry[s.Name] = s.Value - text.Addr + text.Offset
	}
	http2 := entry["net/http.(*http2responseWriter).handlerDone"] + entry["net/http/internal/http2.(*responseWriter).handlerDone"] // only one of them is there
	answers := []uint64{entry["net/http.(*connReader).abortPendingRead"], http2}
	for name, b := range map[string][]byte{"as built": data, "stripped": build(t, server, "-ldflags=-s -w")} {
		s, err := Inspect(bytes.NewReader(b))
		if err != nil || s.GoVersion != runtime.Version() || s.Layout != want || s.TLS != -8 || len(s.Answers) != 2 {
			t.Errorf("%s: %+v, %v", name, s, err)
		}
		if name == "as built" && (s.Entry != entry[ServeHTTP] || !slices.Equal(s.Answers, answers)) {
			t.Errorf("ServeHTTP starts at %#x of the file and the ends of answers at %#x, the symbol table says %#x and %#x", s.Entry, s.Answers, entry[ServeHTTP], answers)
		}
	}
	if s, err := Inspect(bytes.NewReader(build(t, server, "-buildmode=pie"))); err != nil || s.TLS != -8 || s.Entry == 0 || len(s.Answers) != 2 {
		t.Errorf("PIE: %+v, %v", s, err)
	}

	// A compiler that merges a function into its caller leaves no call to it.
	uncall := func(at uint64) (calls int) {
		for i := text.Offset; i < text.Offset+text.Size-5; i++ {
			if data[i] == 0xe8 && i+5+uint64(int64(int32(binary.LittleEndian.Uint32(data[i+1:])))) == at {
				data[i] = 0x90
				calls++
			}
		}
		return calls
	}
	calls := uncall(http2)
	if s, err := Inspect(bytes.NewReader(data)); calls == 0 || err != nil || s.Entry == 0 || s.Answers != nil {
		t.Errorf("HTTP/2 without its %d calls to handlerDone: %+v, %v; want no answers", calls, s, err)
	}
	calls = uncall(entry[ServeHTTP])
	if _, err := Inspect(bytes.NewReader(data)); calls == 0 || err == nil || !strings.Contains(err.Error(), "PGO") {
		t.Errorf("without its %d calls: %v", calls, err)
	}
}

func TestNotServer(t *testing.T) {
	for name, b := range map[string][]byte{
		"a Go program without net/http": build(t, "package main\n\nfunc main() { println(1) }\n"),
		"no program":                    []byte("#!/bin/sh\necho hello\n"),
		"nothing":                       nil,
	} {
		if _, err := Inspect(bytes.NewReader(b)); !errors.Is(err, ErrNotServer) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestLayoutOf(t *testing.T) {
	for version, want := range map[string]Layout{
		"go1.17":                      {48, 192, 152, 0},
		"go1.20.14":                   {48, 192, 152, 0},
		"go1.22.2":                    {48, 192, 152, 272}, // Ubuntu 24.04's Caddy
		"go1.24.11":                   {48, 192, 160, 280},
		"go1.25.0":                    {48, 184, 152, 272},
		"go1.27.3 X:nodwarf5":         {48, 184, 152, 280}, // Caddy 2.11
		"go1.16.15":                   {},
		"go1.28.0":                    {},
		"devel go1.28-3f2a1b Tue Aug": {},
		"":                            {},
	} {
		got, err := LayoutOf(version)
		if got != want || (err == nil) != (want != Layout{}) {
			t.Errorf("%q: %+v, %v; want %+v", version, got, err, want)
		}
	}
}
