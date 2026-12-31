package symbol

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
)

const (
	testPID  = 42
	testPath = "/opt/app/server"
	pieBias  = 0x7f3a00000000 // where a fake loader put the PIE builds (page aligned)
)

var t0 = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

// fakeMaps writes the /proc/<pid>/maps lines a Linux loader would create for binPath's
// PT_LOAD segments when it loads the file at load bias `bias`.
func fakeMaps(t *testing.T, binPath string, bias uint64, path string) string {
	t.Helper()
	f, err := elf.Open(binPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	const page = 0xfff
	var sb strings.Builder
	for _, p := range f.Progs {
		if p.Type != elf.PT_LOAD {
			continue
		}
		perms := []byte("---p")
		if p.Flags&elf.PF_R != 0 {
			perms[0] = 'r'
		}
		if p.Flags&elf.PF_W != 0 {
			perms[1] = 'w'
		}
		if p.Flags&elf.PF_X != 0 {
			perms[2] = 'x'
		}
		start := bias + p.Vaddr&^page
		end := bias + (p.Vaddr+p.Memsz+page)&^page
		fmt.Fprintf(&sb, "%x-%x %s %08x fd:01 4242                       %s\n", start, end, perms, p.Off&^page, path)
	}
	return sb.String()
}

func readFile(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// procFS is a fake / with one process (testPID) running the given build variant.
func procFS(t *testing.T, variantName string, bias uint64) fstest.MapFS {
	bin := buildVariant(t, variantName)
	return fstest.MapFS{
		fmt.Sprintf("proc/%d/maps", testPID):             {Data: []byte(fakeMaps(t, bin, bias, testPath))},
		fmt.Sprintf("proc/%d/root%s", testPID, testPath): {Data: readFile(t, bin), ModTime: t0},
	}
}

func biasFor(v variant) uint64 {
	if strings.HasPrefix(v.name, "pie") {
		return pieBias
	}
	return 0 // ET_EXEC: loaded at its link address
}

// The main S6 test: runtime addresses of known functions resolve through fake maps,
// for plain, stripped and PIE (load-biased) builds.
func TestResolverKnownFuncs(t *testing.T) {
	for _, v := range variants {
		t.Run(v.name, func(t *testing.T) {
			bias := biasFor(v)
			r := New(procFS(t, v.name, bias), Config{})
			for name, as := range expectedFuncs(t, v) {
				addr := bias + as[0] + 4
				fn, mod, ok := r.Resolve(testPID, addr)
				if !ok || fn != name || mod != testPath {
					t.Errorf("Resolve(%#x) = %q, %q, %v; want %q, %q, true", addr, fn, mod, ok, name, testPath)
				}
			}
		})
	}
}

// countFS counts Open calls per path.
type countFS struct {
	fs.FS
	mu    sync.Mutex
	opens map[string]int
}

func newCountFS(f fs.FS) *countFS { return &countFS{FS: f, opens: map[string]int{}} }

func (c *countFS) Open(name string) (fs.File, error) {
	c.mu.Lock()
	c.opens[name]++
	c.mu.Unlock()
	return c.FS.Open(name)
}

func (c *countFS) count(name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.opens[name]
}

func TestResolverCache(t *testing.T) {
	mfs := procFS(t, "exe", 0)
	binKeyPath := fmt.Sprintf("proc/%d/root%s", testPID, testPath)
	// A second process runs the same binary (same path, device, inode).
	mfs["proc/43/maps"] = mfs[fmt.Sprintf("proc/%d/maps", testPID)]
	mfs["proc/43/root"+testPath] = mfs[binKeyPath]

	exp := expectedFuncs(t, variants[0])
	addr := exp["main.burnCPU"][0] + 1
	r := New(mfs, Config{})
	resolve := func(pid uint32) (string, bool) {
		fn, _, ok := r.Resolve(pid, addr)
		return fn, ok
	}

	if fn, ok := resolve(testPID); !ok || fn != "main.burnCPU" {
		t.Fatalf("first resolve: %q %v", fn, ok)
	}
	resolve(43)
	if s := r.Stats(); s.BinariesLoaded != 1 || s.Cached != 1 || s.Processes != 2 {
		t.Fatalf("one binary, two processes: %+v", s)
	}

	// Same key (mtime, size) after Refresh: cache hit, even though the bytes changed.
	r.Refresh()
	orig := mfs[binKeyPath].Data
	same := make([]byte, len(orig))
	mfs[binKeyPath] = &fstest.MapFile{Data: same, ModTime: t0}
	if fn, ok := resolve(testPID); !ok || fn != "main.burnCPU" {
		t.Fatalf("cache hit expected: %q %v", fn, ok)
	}
	if s := r.Stats(); s.BinariesLoaded != 1 || s.Processes != 1 {
		t.Fatalf("after Refresh: %+v", s)
	}

	// Rebuilt binary (new mtime): reloaded. It is garbage now, so the address is unknown.
	r.Refresh()
	mfs[binKeyPath] = &fstest.MapFile{Data: same, ModTime: t0.Add(time.Second)}
	if fn, ok := resolve(testPID); ok || !strings.HasPrefix(fn, "[unknown] server+0x") {
		t.Fatalf("rebuilt garbage: %q %v", fn, ok)
	}
	if s := r.Stats(); s.LoadErrors != 1 || s.Cached != 2 {
		t.Fatalf("after rebuild: %+v", s)
	}

	// Rebuilt again, valid: resolves; the failed load stayed cached and was not retried.
	r.Refresh()
	mfs[binKeyPath] = &fstest.MapFile{Data: orig, ModTime: t0.Add(2 * time.Second)}
	if fn, ok := resolve(testPID); !ok || fn != "main.burnCPU" {
		t.Fatalf("rebuilt valid: %q %v", fn, ok)
	}
	if s := r.Stats(); s.BinariesLoaded != 2 || s.LoadErrors != 1 {
		t.Fatalf("after second rebuild: %+v", s)
	}
}

func TestResolverCacheBound(t *testing.T) {
	mfs := procFS(t, "exe", 0)
	binKeyPath := fmt.Sprintf("proc/%d/root%s", testPID, testPath)
	addr := expectedFuncs(t, variants[0])["main.main"][0]
	r := New(mfs, Config{MaxBinaries: 2})
	for i := 0; i < 5; i++ {
		r.Refresh()
		mfs[binKeyPath].ModTime = t0.Add(time.Duration(i) * time.Second)
		if fn, _, ok := r.Resolve(testPID, addr); !ok || fn != "main.main" {
			t.Fatalf("round %d: %q %v", i, fn, ok)
		}
		if s := r.Stats(); s.Cached > 2 {
			t.Fatalf("round %d: cache over bound: %+v", i, s)
		}
	}
	if s := r.Stats(); s.BinariesLoaded != 5 {
		t.Errorf("loads = %d, want 5", s.BinariesLoaded)
	}
}

func TestResolverUnknown(t *testing.T) {
	maps := "" +
		"00400000-0047e000 r-xp 00000000 fd:01 1234 /opt/app/server\n" +
		"7f0000000000-7f0000010000 r-xp 00001000 fd:01 99 /usr/lib/libfoo.so\n" +
		"7f1000000000-7f1000001000 rwxp 00000000 00:00 0 \n" +
		"7f2000000000-7f2000001000 r-xp 00900000 fd:01 1234 /opt/app/server\n" +
		"7f3000000000-7f3000001000 r-xp 00000000 fd:01 55 /usr/lib/gone.so\n" +
		"7ffd5b5f0000-7ffd5b5f2000 r-xp 00000000 00:00 0 [vdso]\n"
	mfs := fstest.MapFS{
		"proc/42/maps":                   {Data: []byte(maps)},
		"proc/42/root/opt/app/server":    {Data: readFile(t, buildVariant(t, "exe"))},
		"proc/42/root/usr/lib/libfoo.so": {Data: []byte("not an elf")},
	}
	cases := []struct {
		name    string
		pid     uint32
		addr    uint64
		fn, mod string
	}{
		{"no such process", 7, 0x401000, "[unknown] 0x401000", ""},
		{"no code there", 42, 0x1000, "[unknown] 0x1000", NoCode},
		{"not an ELF", 42, 0x7f0000000a2b, "[unknown] libfoo.so+0x1a2b", "/usr/lib/libfoo.so"},
		{"anonymous (JIT)", 42, 0x7f1000000010, "[unknown] [anon]+0x10", "[anon]"},
		{"offset outside PT_LOAD", 42, 0x7f2000000010, "[unknown] server+0x900010", testPath},
		{"file missing", 42, 0x7f3000000010, "[unknown] gone.so+0x10", "/usr/lib/gone.so"},
	}
	r := New(mfs, Config{})
	for _, c := range cases {
		fn, mod, ok := r.Resolve(c.pid, c.addr)
		if ok || fn != c.fn || mod != c.mod {
			t.Errorf("%s: Resolve = %q, %q, %v; want %q, %q, false", c.name, fn, mod, ok, c.fn, c.mod)
		}
	}
	if s := r.Stats(); s.LoadErrors != 2 { // libfoo.so (not ELF) and gone.so (missing)
		t.Errorf("LoadErrors = %d, want 2", s.LoadErrors)
	}
}

// Only what can be code can have called something.
func TestCaller(t *testing.T) {
	r := New(fstest.MapFS{"proc/42/maps": {Data: []byte("00400000-0047e000 r-xp 00000000 fd:01 1234 /opt/app/server\n7ffc00000000-7ffc00021000 rw-p 00000000 00:00 0 [stack]\n")}}, Config{})
	for addr, want := range map[uint64]bool{0x401000: true, 0x7ffc00000010: false, 0x2a: false, 0xffffffffffffffff: false} {
		if _, module, _ := r.Resolve(42, addr); Caller(addr, module) != want {
			t.Errorf("%#x in %q: want %v", addr, module, want)
		}
	}
	if _, module, _ := r.Resolve(7, 0x2a); !Caller(0x2a, module) {
		t.Error("a process that is gone: nobody knows what was code")
	}
}

// The kernel's clock code in every program has no file, but it is no mystery either.
func TestResolverVDSO(t *testing.T) {
	maps := "7ffd5b5f0000-7ffd5b5f2000 r-xp 00000000 00:00 0 [vdso]\n"
	r := New(fstest.MapFS{"proc/42/maps": {Data: []byte(maps)}}, Config{})
	if fn, module, ok := r.Resolve(42, 0x7ffd5b5f0100); !ok || fn != "[vdso]" || module != "[vdso]" {
		t.Errorf("Resolve = %q, %q, %v", fn, module, ok)
	}
}

// A binary replaced on disk while it runs shows as "(deleted)" and is read via map_files.
func TestResolverDeleted(t *testing.T) {
	bin := buildVariant(t, "exe")
	maps := fakeMaps(t, bin, 0, testPath+" (deleted)")
	m, err := ParseMaps(strings.NewReader(maps))
	if err != nil {
		t.Fatal(err)
	}
	text := ExecMappings(m)[0]
	mfs := fstest.MapFS{
		"proc/42/maps": {Data: []byte(maps)},
		fmt.Sprintf("proc/42/map_files/%x-%x", text.Start, text.End): {Data: readFile(t, bin)},
	}
	r := New(mfs, Config{})
	addr := expectedFuncs(t, variants[0])["main.burnCPU"][0]
	if fn, mod, ok := r.Resolve(42, addr); !ok || fn != "main.burnCPU" || mod != testPath {
		t.Errorf("Resolve = %q %q %v", fn, mod, ok)
	}
}

// A process that is gone has names if somebody knows its memory and its file is still there.
func TestResolverEnded(t *testing.T) {
	const host = "opt/app/server" // testPath
	bin := buildVariant(t, "exe")
	addr := expectedFuncs(t, variants[0])["main.burnCPU"][0]
	all, err := ParseMaps(strings.NewReader(fakeMaps(t, bin, 0, testPath)))
	if err != nil {
		t.Fatal(err)
	}
	past := func(pid uint32) []Mapping {
		if pid != testPID {
			return nil
		}
		return ExecMappings(all)
	}
	file := func(inode uint64) *fstest.MapFile {
		return &fstest.MapFile{Data: readFile(t, bin), ModTime: t0, Sys: &syscall.Stat_t{Ino: inode}}
	}
	running := procFS(t, "exe", 0)
	running["proc/42/root"+testPath].Sys = &syscall.Stat_t{Ino: 4242}
	inContainer := fstest.MapFS{ // another process has the same file, and the host has another one
		"proc/43/maps": running["proc/42/maps"], "proc/43/root" + testPath: running["proc/42/root"+testPath], host: file(5),
	}
	for name, tc := range map[string]struct {
		fsys fstest.MapFS
		want string
	}{
		"the host's file":                   {fstest.MapFS{host: file(4242)}, "main.burnCPU"},
		"its parent has not noticed yet":    {fstest.MapFS{host: file(4242), "proc/42/maps": {}}, "main.burnCPU"},
		"a file of another container":       {fstest.MapFS{host: file(5)}, "[unknown] server+"},
		"no file":                           {fstest.MapFS{"proc/uptime": {}}, "[unknown] server+"},
		"a file that another process loads": {inContainer, "main.burnCPU"},
	} {
		r := New(tc.fsys, Config{Past: past})
		r.Resolve(43, addr)
		if fn, mod, ok := r.Resolve(testPID, addr); !strings.HasPrefix(fn, tc.want) || mod != testPath || ok != (fn == tc.want) {
			t.Errorf("%s: %q %q %v, want %s", name, fn, mod, ok, tc.want)
		}
		if fn, mod, ok := r.Resolve(99, addr); ok || mod != "" {
			t.Errorf("%s: a process that nobody knows: %q %q %v", name, fn, mod, ok)
		}
	}
}

// A script that has become a server: the samples from before belong to the code of the shell.
// Both programs begin at the same address here, as those that can't be moved do.
func TestResolverExec(t *testing.T) {
	file := func(function string, at, inode uint64) *fstest.MapFile {
		table, names := makeSymbols(true, binary.LittleEndian, sym(function, elf.STT_FUNC, 1, 0x400000+at, 0x10))
		data := makeELF(true, binary.LittleEndian, madeSection{name: ".symtab", kind: elf.SHT_SYMTAB, link: 2, data: table}, madeSection{name: ".strtab", kind: elf.SHT_STRTAB, data: names})
		return &fstest.MapFile{Data: data, ModTime: t0, Sys: &syscall.Stat_t{Dev: 1, Ino: inode}}
	}
	fsys := fstest.MapFS{
		"proc/42/maps":            {Data: []byte("00400000-00400080 r-xp 00000000 fd:01 1 /bin/server\n")},
		"proc/42/root/bin/server": file("serve", 0x40, 1),
		"proc/42/root/bin/sh":     file("parse", 0x90, 2),
	}
	past := []Mapping{{Start: 0x400000, End: 0x401000, Perms: "r-xp", Dev: "fd:01", Inode: 2, Path: "/bin/sh"}}
	r := New(fsys, Config{Past: func(uint32) []Mapping { return past }})
	check := func(addr uint64, want, wantModule string) {
		t.Helper()
		if fn, module, _ := r.Resolve(42, addr); fn != want || module != wantModule {
			t.Errorf("%#x: %q of %q, want %q of %q", addr, fn, module, want, wantModule)
		}
	}
	for range 2 {
		check(0x400044, "serve", "/bin/server")
		check(0x400094, "parse", "/bin/sh")
		check(0x500000, "[unknown] 0x500000", NoCode)
	}
	past = nil // a second later
	r.Refresh()
	check(0x400094, "[unknown] 0x400094", NoCode)
}

// swapFS says that one file lies at a path, and opens another one. A program can be that quick.
type swapFS struct {
	fstest.MapFS
	opens map[string]*fstest.MapFile
}

func (s swapFS) Open(name string) (fs.File, error) {
	if f, ok := s.opens[name]; ok {
		return fstest.MapFS{"it": f}.Open("it")
	}
	return s.MapFS.Open(name)
}

// A process decides what lies at the paths in its own root. It can fool the agent about itself,
// but never about others that run the same file.
func TestResolverHidden(t *testing.T) {
	const path = "/usr/lib/libx.so"
	id := func(name string) madeSection {
		return madeSection{name: name, kind: elf.SHT_NOTE, data: []byte("\x04\x00\x00\x00\x04\x00\x00\x00\x03\x00\x00\x00GNU\x00abcd")}
	}
	// file is a library with one function, or without names.
	file := func(function string, inode uint64) *fstest.MapFile {
		sections := []madeSection{id(".note.gnu.build-id")}
		if function != "" {
			table, names := makeSymbols(true, binary.LittleEndian, sym(function, elf.STT_FUNC, 1, 0x400040, 0x10))
			sections = append(sections, madeSection{name: ".symtab", kind: elf.SHT_SYMTAB, link: 3, data: table}, madeSection{name: ".strtab", kind: elf.SHT_STRTAB, data: names})
		}
		return &fstest.MapFile{Data: makeELF(true, binary.LittleEndian, sections...), ModTime: t0, Sys: &syscall.Stat_t{Dev: 1, Ino: inode}}
	}
	const own, other, debug = "proc/42/root" + path, "proc/43/root" + path, "usr/lib/debug/.build-id/61/626364.debug"
	const unknown = "[unknown] libx.so+0x44"
	pipe := &fstest.MapFile{Mode: fs.ModeNamedPipe}
	for name, tc := range map[string]struct {
		files, opens    map[string]*fstest.MapFile
		it, others, was string // the names in process 42, in process 43, and in one that has ended
	}{
		"nobody hides anything": {map[string]*fstest.MapFile{own: file("real", 4242), other: file("real", 4242)}, nil, "real", "real", "real"},
		"a file behind another": {map[string]*fstest.MapFile{own: file("fake", 7), other: file("real", 4242)}, nil, "fake", "real", "real"},
		"another one a moment later": {map[string]*fstest.MapFile{own: file("real", 4242), other: file("real", 4242)},
			map[string]*fstest.MapFile{own: file("fake", 7)}, "fake", "real", "real"},
		"a pipe a moment later": {map[string]*fstest.MapFile{own: file("real", 4242), other: file("real", 4242)},
			map[string]*fstest.MapFile{own: pipe}, unknown, "real", "real"},
		"false names for the host's file": {map[string]*fstest.MapFile{own: file("", 4242), other: file("", 4242), path[1:]: file("", 4242), "proc/42/root/" + debug: file("fake", 8)},
			nil, unknown, unknown, unknown},
		"names of the host for it": {map[string]*fstest.MapFile{own: file("", 4242), other: file("", 4242), path[1:]: file("", 4242), "proc/42/root/" + debug: file("fake", 8), debug: file("real", 9)},
			nil, "real", "real", "real"},
		"names for a container's own file": {map[string]*fstest.MapFile{own: file("", 4242), other: file("", 4243), "proc/42/root/" + debug: file("own", 8)},
			nil, "own", unknown, "own"},
	} {
		t.Run(name, func(t *testing.T) {
			maps := []byte("00400000-00401000 r-xp 00000000 fd:01 4242 " + path + "\n")
			fsys := swapFS{fstest.MapFS{"proc/42/maps": {Data: maps}, "proc/43/maps": {Data: maps}}, tc.opens}
			for name, f := range tc.files {
				fsys.MapFS[name] = f
			}
			r := New(fsys, Config{Past: func(uint32) []Mapping {
				all, _ := ParseMaps(bytes.NewReader(maps))
				return all
			}})
			for _, look := range []struct {
				pid  uint32
				want string
			}{{42, tc.it}, {43, tc.others}, {44, tc.was}, {42, tc.it}} {
				if fn, _, _ := r.Resolve(look.pid, 0x400044); fn != look.want {
					t.Errorf("process %d: %q, want %q", look.pid, fn, look.want)
				}
			}
		})
	}
}

// All names together have a limit, and the program with the most of them pays for it.
func TestResolverKeepsLittle(t *testing.T) {
	r := New(fstest.MapFS{}, Config{})
	r.maxKept = 1000
	entry := func(functions int) *binEntry {
		return &binEntry{bin: &Binary{elf: newTable(make([]function, functions))}} // 16 bytes for each
	}
	a, large, b, c := entry(10), entry(40), entry(5), entry(30)
	for i, e := range []*binEntry{a, large, b, c} {
		r.keep(binKey{size: int64(i)}, e)
	}
	if a.err != nil || b.err != nil || c.err != nil || !errors.Is(large.err, errTooLarge) || large.bin != nil || r.kept != 45*16 {
		t.Errorf("%d bytes are kept, errors: %v, %v, %v, %v", r.kept, a.err, large.err, b.err, c.err)
	}
	huge := entry(100)
	if r.keep(binKey{size: 9}, huge); !errors.Is(huge.err, errTooLarge) || c.err != nil || r.kept != 45*16 {
		t.Errorf("one that is too large by itself: %v, %d bytes are kept", huge.err, r.kept)
	}
}

// A miss reads the maps again once (a library may have been loaded since), not on
// every miss; Refresh allows another read.
func TestResolverMapsReread(t *testing.T) {
	mfs := procFS(t, "exe", 0)
	cfs := newCountFS(mfs)
	mapsPath := fmt.Sprintf("proc/%d/maps", testPID)
	r := New(cfs, Config{})
	lib := uint64(0x7f0000000010)

	if _, _, ok := r.Resolve(testPID, lib); ok {
		t.Fatal("library not mapped yet")
	}
	if n := cfs.count(mapsPath); n != 2 {
		t.Fatalf("maps opened %d times, want 2 (read + one reread)", n)
	}
	r.Resolve(testPID, lib)
	if n := cfs.count(mapsPath); n != 2 {
		t.Fatalf("second miss reread maps: %d opens", n)
	}

	// The process loads a library; after Refresh the miss is retried and resolves.
	mfs[mapsPath].Data = append(mfs[mapsPath].Data, []byte("7f0000000000-7f0000001000 r-xp 00000000 fd:01 9 /usr/lib/libx.so\n")...)
	r.Refresh()
	if fn, mod, _ := r.Resolve(testPID, lib); fn != "[unknown] libx.so+0x10" || mod != "/usr/lib/libx.so" {
		t.Errorf("after load: %q %q", fn, mod)
	}

	// A known address after Refresh reads the maps once and reuses the cached binary.
	before := r.Stats().BinariesLoaded
	r.Refresh()
	addr := expectedFuncs(t, variants[0])["main.main"][0]
	if fn, _, ok := r.Resolve(testPID, addr); !ok || fn != "main.main" {
		t.Errorf("main.main: %q %v", fn, ok)
	}
	if after := r.Stats().BinariesLoaded; after != before+1 && after != before {
		t.Errorf("BinariesLoaded jumped from %d to %d", before, after)
	}
}

func TestResolverKernel(t *testing.T) {
	cfs := newCountFS(fstest.MapFS{"proc/kallsyms": {Data: []byte(sampleKallsyms)}})
	r := New(cfs, Config{})
	for i := 0; i < 3; i++ {
		fn, mod, ok := r.Resolve(1, 0xffffffff81003010)
		if !ok || fn != "schedule" || mod != KernelModule {
			t.Fatalf("Resolve = %q %q %v", fn, mod, ok)
		}
	}
	if fn, mod, ok := r.Resolve(1, 0xffffffffc0a00004); !ok || fn != "e1000_xmit_frame" || mod != "e1000e" {
		t.Errorf("module symbol: %q %q %v", fn, mod, ok)
	}
	if fn, _, ok := r.Resolve(1, 0xffff800000000000); ok || fn != "[unknown] 0xffff800000000000" {
		t.Errorf("below first symbol: %q %v", fn, ok)
	}
	if n := cfs.count("proc/kallsyms"); n != 1 {
		t.Errorf("kallsyms opened %d times, want 1", n)
	}
}

func TestResolverKernelUnavailable(t *testing.T) {
	cases := map[string]fstest.MapFS{
		"missing":    {},
		"restricted": {"proc/kallsyms": {Data: []byte("0000000000000000 T _stext\n")}},
	}
	for name, mfs := range cases {
		r := New(mfs, Config{})
		fn, mod, ok := r.Resolve(1, 0xffffffff81000010)
		if ok || fn != "[unknown] 0xffffffff81000010" || mod != KernelModule {
			t.Errorf("%s: %q %q %v", name, fn, mod, ok)
		}
		if _, err := r.Kernel(); err == nil {
			t.Errorf("%s: Kernel() err = nil", name)
		}
	}
	r := New(cases["restricted"], Config{})
	if _, err := r.Kernel(); !errors.Is(err, ErrKallsymsRestricted) {
		t.Errorf("restricted: %v", err)
	}
}

func TestIsKernel(t *testing.T) {
	for addr, want := range map[uint64]bool{
		0x400000:           false,
		0x7fffffffffff:     false,
		0xffff800000000000: true,
		0xffffffff81000000: true,
	} {
		if IsKernel(addr) != want {
			t.Errorf("IsKernel(%#x) != %v", addr, want)
		}
	}
}

// Many goroutines share one Resolver (run with -race).
func TestResolverConcurrent(t *testing.T) {
	mfs := procFS(t, "pie", pieBias)
	mfs["proc/kallsyms"] = &fstest.MapFile{Data: []byte(sampleKallsyms)}
	r := New(mfs, Config{})
	exp := expectedFuncs(t, variants[2])
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if i%10 == 0 && g == 0 {
					r.Refresh()
				}
				for name, as := range exp {
					if fn, _, _ := r.Resolve(testPID, pieBias+as[0]); fn != name {
						t.Errorf("got %q want %q", fn, name)
						return
					}
				}
				if fn, _, _ := r.Resolve(testPID, 0xffffffff81003000); fn != "schedule" {
					t.Errorf("kernel: %q", fn)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

type fakeSym map[uint64]string

func (f fakeSym) Resolve(_ uint32, addr uint64) (string, string, bool) {
	if n, ok := f[addr]; ok {
		return n, "/bin/x", true
	}
	return fmt.Sprintf("[unknown] x+0x%x", addr), "/bin/x", false
}

// ForAttrib plugs a Symbolizer into the attribution engine without changing attrib.
func TestForAttrib(t *testing.T) {
	s := ForAttrib(fakeSym{0x10: "main.leaf", 0x20: "main.main"})
	if got := s.Resolve(1, 0x10); got != "main.leaf" {
		t.Errorf("resolved: %q", got)
	}
	if got := s.Resolve(1, 0x99); got != "[unknown] x+0x99" {
		t.Errorf("unknown: %q", got)
	}
	rep := attrib.Attribute(attrib.Interval{
		Start: t0, End: t0.Add(time.Second), EnergyUJ: 1000,
		// The caller frame is a return address: attrib looks it up as 0x21 − 1.
		Samples: []attrib.Sample{{TGID: 1, PID: 1, User: []uint64{0x10, 0x21}, Weight: 10}},
	}, 0, s)
	names := map[string]bool{}
	for _, f := range rep.Functions {
		names[f.Name] = true
	}
	if !names["main.leaf"] || !names["main.main"] {
		t.Errorf("report functions: %+v", rep.Functions)
	}
}

func TestNewHost(t *testing.T) {
	r := NewHost(Config{})
	if r.maxBinaries != DefaultMaxBinaries {
		t.Errorf("maxBinaries = %d", r.maxBinaries)
	}
	// Nothing is mapped at address 1 in any process, on any OS.
	if fn, _, ok := r.Resolve(1<<31, 1); ok || fn != "[unknown] 0x1" {
		t.Errorf("Resolve = %q %v", fn, ok)
	}
}

// plainFS hides io.ReaderAt on its files, so the Resolver must read them into memory.
type plainFS struct{ fs.FS }

type plainFile struct{ f fs.File }

func (p plainFile) Stat() (fs.FileInfo, error) { return p.f.Stat() }
func (p plainFile) Read(b []byte) (int, error) { return p.f.Read(b) }
func (p plainFile) Close() error               { return p.f.Close() }

func (p plainFS) Open(name string) (fs.File, error) {
	f, err := p.FS.Open(name)
	if err != nil {
		return nil, err
	}
	return plainFile{f}, nil
}

func TestResolverWithoutReaderAt(t *testing.T) {
	r := New(plainFS{procFS(t, "exe", 0)}, Config{})
	addr := expectedFuncs(t, variants[0])["main.burnCPU"][0]
	if fn, _, ok := r.Resolve(testPID, addr); !ok || fn != "main.burnCPU" {
		t.Errorf("Resolve = %q %v", fn, ok)
	}
}

func TestStatic(t *testing.T) {
	s := NewStatic([]StaticSym{
		{Addr: 0x2000, Size: 0x10, Name: "b", Module: "/m"},
		{Addr: 0x1000, Size: 0x10, Name: "a", Module: "/m"},
	})
	s.Refresh()
	for _, tc := range []struct {
		addr uint64
		fn   string
		ok   bool
	}{
		{0x1000, "a", true}, {0x100f, "a", true}, {0x1010, "[unknown] 0x1010", false},
		{0x2005, "b", true}, {0x0fff, "[unknown] 0xfff", false}, {0x3000, "[unknown] 0x3000", false},
	} {
		fn, mod, ok := s.Resolve(1, tc.addr)
		if fn != tc.fn || ok != tc.ok || (ok && mod != "/m") {
			t.Errorf("Resolve(0x%x) = %q %q %v", tc.addr, fn, mod, ok)
		}
	}
}
