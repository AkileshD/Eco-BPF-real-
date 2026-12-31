package symbol

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func loadFile(t *testing.T, p string) *Binary {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadBinary(bytes.NewReader(data), nil)
	if err != nil {
		t.Fatalf("LoadBinary(%s): %v", p, err)
	}
	return b
}

// Known Go functions resolve by ELF virtual address in every build variant, including
// stripped ones (no .symtab), which go through .gopclntab.
func TestBinaryKnownFuncs(t *testing.T) {
	for _, v := range variants {
		t.Run(v.name, func(t *testing.T) {
			b := loadFile(t, buildVariant(t, v.name))
			if len(b.golang.addr) == 0 {
				t.Fatalf("%s: no Go table: %v", v.name, b)
			}
			for name, as := range expectedFuncs(t, v) {
				addr, size := as[0], as[1]
				for _, a := range []uint64{addr, addr + size/2, addr + size - 1} {
					if got, ok := b.Func(a); !ok || got != name {
						t.Errorf("Func(%#x) = %q, %v; want %q", a, got, ok, name)
					}
				}
				// pclntab counts alignment padding after a function as part of it, so
				// only the byte before the entry is sure to belong to another function.
				if got, _ := b.Func(addr - 1); got == name {
					t.Errorf("Func(entry-1 %#x) still %q", addr-1, name)
				}
			}
		})
	}
}

// The third name is one of a real gRPC server.
func TestWithoutTypes(t *testing.T) {
	for in, want := range map[string]string{
		"main.main": "main.main",
		"slices.SortFunc[go.shape.[]github.com/a/b.T,go.shape.int]": "slices.SortFunc[...]",
		`google.golang.org/grpc.(*GenericServerStream[go.shape.struct { example.com/shop.state "protogen:\"open.v1\""; N []int32 "json:\"n,omitempty\"" },go.shape.struct { x int }]).Recv`: "google.golang.org/grpc.(*GenericServerStream[...]).Recv",
		"a.(*L[go.shape.int]).Do.(*M[go.shape.int]).each.func1": "a.(*L[...]).Do.(*M[...]).each.func1",
		`a.F[go.shape.struct { X int "re:\"[a-\"" }].func1`:     "a.F[...].func1",
	} {
		if got := withoutTypes(in); got != want {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
	}
}

// likeExternalLinker returns a copy of a binary changed the way an external linker
// writes it: .text starts before the Go code (C start-up code sits there), and in a PIE
// the words that relocations fill in at start are zero in the file.
func likeExternalLinker(t *testing.T, binPath string) []byte {
	t.Helper()
	data, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	f, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	le := binary.LittleEndian
	for _, r := range f.Sections {
		if r.Type != elf.SHT_RELA {
			continue
		}
		rela, _ := r.Data()
		for ; len(rela) >= 24; rela = rela[24:] {
			at := le.Uint64(rela)
			for _, s := range f.Sections {
				if s.Type == elf.SHT_PROGBITS && at >= s.Addr && at < s.Addr+s.Size {
					clear(data[s.Offset+at-s.Addr:][:8])
				}
			}
		}
	}
	const before = 0x400 // C code ahead of the Go code
	text := f.Section(".text")
	shoff, shentsize, shnum := le.Uint64(data[0x28:]), uint64(le.Uint16(data[0x3a:])), uint64(le.Uint16(data[0x3c:]))
	for i := range shnum { // Elf64_Shdr: sh_addr at 16, sh_offset at 24, sh_size at 32
		sh := data[shoff+i*shentsize:]
		if le.Uint64(sh[16:]) == text.Addr && le.Uint64(sh[24:]) == text.Offset {
			le.PutUint64(sh[16:], text.Addr-before)
			le.PutUint64(sh[24:], text.Offset-before)
			le.PutUint64(sh[32:], text.Size+before)
			return data
		}
	}
	t.Fatal("no .text section header")
	return nil
}

// When C code comes before the Go code, every function still gets its own name and not
// its neighbour's (found on Ubuntu's Caddy package, S16).
func TestCodeBeforeGo(t *testing.T) {
	for _, v := range variants {
		t.Run(v.name, func(t *testing.T) {
			b, err := LoadBinary(bytes.NewReader(likeExternalLinker(t, buildVariant(t, v.name))), nil)
			if err != nil {
				t.Fatal(err)
			}
			b.elf = table{} // names must come from the pclntab
			for name, as := range expectedFuncs(t, v) {
				for _, a := range []uint64{as[0], as[0] + as[1] - 1} {
					if got, ok := b.Func(a); !ok || got != name {
						t.Errorf("Func(%#x) = %q, %v; want %q", a, got, ok, name)
					}
				}
			}
		})
	}
}

// The same with files the system's linker really made. The Mac has no C toolchain for
// Linux, so this runs in CI and on the Victus.
func TestExternalLinker(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("needs a C toolchain for linux/amd64")
	}
	if _, err := exec.LookPath("gcc"); err != nil {
		t.Skip("needs gcc")
	}
	for _, v := range externalVariants {
		t.Run(v.name, func(t *testing.T) {
			f, err := elf.Open(buildVariant(t, v.name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			first, _ := funcSym(t, buildVariant(t, v.symbolsFrom), "runtime.text")
			if text := f.Section(".text"); first <= text.Addr {
				t.Errorf("the Go code starts at %#x, not after .text %#x: this test proves nothing", first, text.Addr)
			}
			b := loadFile(t, buildVariant(t, v.name))
			b.elf = table{}
			for name, as := range expectedFuncs(t, v) {
				if got, ok := b.Func(as[0]); !ok || got != name {
					t.Errorf("Func(%#x) = %q, %v; want %q", as[0], got, ok, name)
				}
			}
		})
	}
}

// Stripped binaries really have no .symtab, so the test above proves the pclntab path.
func TestStrippedHasNoSymtab(t *testing.T) {
	for _, name := range []string{"stripped", "pie-stripped"} {
		f, err := elf.Open(buildVariant(t, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Symbols(); !errors.Is(err, elf.ErrNoSymbols) {
			t.Errorf("%s: Symbols() err = %v, want ErrNoSymbols", name, err)
		}
		f.Close()
	}
}

// Stripping must not move code, or the stripped variants' expected addresses are wrong.
func TestStrippedKeepsLayout(t *testing.T) {
	for _, pair := range [][2]string{{"exe", "stripped"}, {"pie", "pie-stripped"}} {
		text := func(name string) [2]uint64 {
			f, err := elf.Open(buildVariant(t, name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			s := f.Section(".text")
			return [2]uint64{s.Addr, s.Size}
		}
		if a, b := text(pair[0]), text(pair[1]); a != b {
			t.Errorf(".text of %s %x != %s %x", pair[0], a, pair[1], b)
		}
	}
}

// The ELF symbol table path alone (no pclntab) also resolves known functions.
func TestBinaryELFSymbolsOnly(t *testing.T) {
	f, err := NewFile(bytes.NewReader(readFile(t, buildVariant(t, "exe"))))
	if err != nil {
		t.Fatal(err)
	}
	b := &Binary{elf: newTable(sorted(f.functions(elf.SHT_SYMTAB)))}
	for name, as := range expectedFuncs(t, variants[0]) {
		if got, ok := b.Func(as[0] + 1); !ok || got != name {
			t.Errorf("Func(%#x) = %q, %v; want %q", as[0]+1, got, ok, name)
		}
		// .symtab has sizes, so the address just past the function is not it.
		if got, _ := b.Func(as[0] + as[1]); got == name {
			t.Errorf("Func(end %#x) still %q", as[0]+as[1], name)
		}
	}
}

func TestLoadBinaryErrors(t *testing.T) {
	if _, err := LoadBinary(bytes.NewReader([]byte("not an elf file at all")), nil); err == nil {
		t.Error("LoadBinary(garbage): want error")
	}
}

func sym(name string, typ elf.SymType, sect elf.SectionIndex, addr, size uint64) elf.Symbol {
	return elf.Symbol{Name: name, Info: elf.ST_INFO(elf.STB_GLOBAL, typ), Section: sect, Value: addr, Size: size}
}

func TestFunctionSymbols(t *testing.T) {
	table, names := makeSymbols(true, binary.LittleEndian,
		sym("later", elf.STT_FUNC, 1, 0x3000, 0x10),
		sym("main", elf.STT_FUNC, 1, 0x1000, 0x100),
		sym("main_dyn_alias", elf.STT_FUNC, 1, 0x1000, 0x100), // same address: the plainer name wins
		sym("__libc_free", elf.STT_FUNC, 1, 0x3800, 0x10),
		sym("cfree", elf.STT_FUNC, 1, 0x3800, 0x10),
		sym("free", elf.STT_FUNC, 1, 0x3800, 0x10),
		sym("_free", elf.STT_FUNC, 1, 0x3800, 0), // no size, so it does not count
		sym("asm_nosize", elf.STT_FUNC, 1, 0x2000, 0),
		sym("asm_sized", elf.STT_FUNC, 1, 0x2000, 0x20), // sized beats sizeless
		sym("memcpy", sttGNUIFunc, 1, 0x4000, 0x8),
		sym("asm", elf.STT_FUNC, 1, 0x7000, 0), // runs up to the next one
		sym("asm_last", elf.STT_FUNC, 1, 0x7100, 0),
		sym("a_variable", elf.STT_OBJECT, 2, 0x5000, 8),
		sym("printf", elf.STT_FUNC, elf.SHN_UNDEF, 0, 0),
		sym("zero", elf.STT_FUNC, 1, 0, 4),
		sym("", elf.STT_FUNC, 1, 0x6000, 4),
	)
	f, err := NewFile(bytes.NewReader(makeELF(true, binary.LittleEndian, madeSection{name: ".symtab", kind: elf.SHT_SYMTAB, link: 2, data: table}, madeSection{name: ".strtab", kind: elf.SHT_STRTAB, data: names})))
	if err != nil {
		t.Fatal(err)
	}
	got := sorted(f.functions(elf.SHT_SYMTAB))
	want := []function{
		{0x1000, 0x100, "main"},
		{0x2000, 0x20, "asm_sized"},
		{0x3000, 0x10, "later"},
		{0x3800, 0x10, "free"},
		{0x4000, 0x8, "memcpy"},
		{0x7000, 0x100, "asm"},
		{0x7100, 0, "asm_last"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] = %v, want %v", i, got[i], want[i])
		}
	}
}

// Loading a Go program keeps its names and little more. Kubernetes runs programs with
// more than 100,000 functions, and keeping all of their pclntab took 500 MB (S32).
func TestBinaryIsSmall(t *testing.T) {
	path := buildVariant(t, "exe")
	inUse := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	before := inUse()
	b := loadFile(t, path)
	after := inUse()
	n := len(b.golang.addr) + len(b.elf.addr)
	if kept := int(after - before); n < 1000 || kept > 150*n {
		t.Errorf("%d functions need %d bytes, want at most 150 each", n, kept)
	}
	runtime.KeepAlive(b)
}

func TestTable(t *testing.T) {
	tab := newTable([]function{
		{0x1000, 0x100, "sized"},
		{0x2000, 0, "nosize"},
		{0x3000, 0x10, "last"},
		{0x4000, 0x100, "write"},
		{0x4010, 0x20, "__write_nocancel"}, // inside of the one before
		{0x4100, 0x10, "after"},
	})
	cases := []struct {
		addr uint64
		want string
		ok   bool
	}{
		{0x0fff, "", false},      // before the first symbol
		{0x1000, "sized", true},  // first byte
		{0x10ff, "sized", true},  // last byte
		{0x1100, "", false},      // gap after a sized symbol
		{0x2000, "nosize", true}, // sizeless: runs up to the next symbol
		{0x2fff, "nosize", true}, //
		{0x300f, "last", true},   //
		{0x3010, "", false},      // past the last sized symbol
		{0x400f, "write", true},
		{0x4010, "__write_nocancel", true},
		{0x4030, "write", true}, // it goes on
		{0x40ff, "write", true},
		{0x4110, "", false},
		{0xffff_ffff, "", false}, //
	}
	for _, c := range cases {
		got, ok := tab.lookup(c.addr)
		if got != c.want || ok != c.ok {
			t.Errorf("lookup(%#x) = %q, %v; want %q, %v", c.addr, got, ok, c.want, c.ok)
		}
	}
	if name, ok := new(table).lookup(0x1000); ok {
		t.Errorf("an empty table has %q", name)
	}
}

func TestVaddr(t *testing.T) {
	b := &Binary{loads: []segment{
		{off: 0, filesz: 0x7e010, vaddr: 0x400000},
		{off: 0x7f000, filesz: 0x1000, vaddr: 0x47f000},
	}}
	cases := []struct {
		off, want uint64
		ok        bool
	}{
		{0x1000, 0x401000, true},
		{0x7e00f, 0x47e00f, true},
		{0x7e010, 0, false}, // between segments
		{0x7f010, 0x47f010, true},
		{0x90000, 0, false},
	}
	for _, c := range cases {
		got, ok := b.Vaddr(c.off)
		if got != c.want || ok != c.ok {
			t.Errorf("Vaddr(%#x) = %#x, %v; want %#x, %v", c.off, got, ok, c.want, c.ok)
		}
	}
	if s := b.String(); s == "" {
		t.Error("empty String()")
	}
}

// Each way of finding the pclntab works on its own, for every build variant, so the
// fallbacks are tested even on Go versions where the section name is enough.
// (Go ≤ 1.25 PIE builds name the section .data.rel.ro.gopclntab, newer ones .gopclntab.)
func TestPclntabFinders(t *testing.T) {
	finders := map[string]func(*File) []pclntab{
		"section": pclntabBySection,
		"symbols": pclntabBySymbols,
		"scan":    pclntabByScan,
	}
	for _, v := range variants {
		f, err := NewFile(bytes.NewReader(readFile(t, buildVariant(t, v.name))))
		if err != nil {
			t.Fatal(err)
		}
		exp := expectedFuncs(t, v)
		for fname, find := range finders {
			stripped := strings.Contains(v.name, "stripped")
			cands := find(f)
			if fname == "symbols" && stripped {
				if len(cands) != 0 {
					t.Errorf("%s/%s: found data without symbols", v.name, fname)
				}
				continue
			}
			var all []function
			for _, c := range cands {
				if all = c.functions(f, f.section(".text")); all != nil {
					break
				}
			}
			if all == nil {
				t.Errorf("%s/%s: no usable pclntab among %d candidates", v.name, fname, len(cands))
				continue
			}
			tab := newTable(all)
			for name, as := range exp {
				if got, _ := tab.lookup(as[0]); got != name {
					t.Errorf("%s/%s: the function at %#x is %q, want %s", v.name, fname, as[0], got, name)
				}
			}
		}
	}
}

// The scan skips bytes that only look like a pclntab header, and garbage after a valid
// header is rejected without crashing.
func TestPclntabCandidates(t *testing.T) {
	f, err := NewFile(bytes.NewReader(readFile(t, buildVariant(t, "exe"))))
	if err != nil {
		t.Fatal(err)
	}
	real := pclntabBySection(f)[0]
	text := f.section(".text")

	le := []byte{0xf1, 0xff, 0xff, 0xff}
	word := func(v uint64) []byte { return binary.LittleEndian.AppendUint64(nil, v) }
	var buf []byte
	buf = append(buf, 1, 2, 3, 4)
	// Header-shaped, but nfunc is huge.
	buf = append(buf, append(le, 0, 0, 1, 8)...)
	buf = append(buf, bytes.Repeat([]byte{0xee}, 64)...)
	// Plausible counts and offsets, garbage tables: passes the header check only.
	decoyAt := len(buf)
	buf = append(buf, append(le, 0, 0, 1, 8)...)
	for _, w := range []uint64{1, 1, 0, 72, 72, 72, 72, 72} {
		buf = append(buf, word(w)...)
	}
	buf = append(buf, bytes.Repeat([]byte{0xee}, 64)...)
	buf = append(buf, append(le, 0, 1, 1, 8)...) // bad pad byte
	buf = append(buf, append(le, 0, 0, 3, 8)...) // bad quantum
	buf = append(buf, 0)                         // misalign the next magic
	buf = append(buf, append(le, 0, 0, 1, 8)...) // misaligned
	for len(buf)%4 != 0 {
		buf = append(buf, 0)
	}
	realAt := len(buf)
	buf = append(buf, real.data...)

	if one := pclntabCandidates(buf, f.order, 1); len(one) != 1 {
		t.Errorf("%d candidates, want at most one", len(one))
	}
	cands := pclntabCandidates(buf, f.order, maxTries)
	if len(cands) != 2 {
		t.Fatalf("got %d candidates, want 2 (plausible decoy + real)", len(cands))
	}
	if len(cands[0]) != len(buf)-decoyAt || len(cands[1]) != len(buf)-realAt {
		t.Fatalf("candidates at wrong offsets")
	}
	if (pclntab{real.addr, cands[0]}).functions(f, text) != nil {
		t.Error("decoy parsed as a pclntab")
	}
	if (pclntab{real.addr, cands[1]}).functions(f, text) == nil {
		t.Error("real pclntab rejected")
	}

	// A pclntab whose functions run past the end of .text is rejected. (Go 1.18+ tables
	// are relative to the .text start passed in, so only the size can disagree.)
	wrong := *text
	wrong.size = 1
	if real.functions(f, &wrong) != nil {
		t.Error("pclntab accepted with a .text it does not match")
	}
	if pclntabCandidates([]byte{0xf1, 0xff, 0xff, 0xff, 0, 0}, f.order, maxTries) != nil {
		t.Error("truncated header accepted")
	}
}
