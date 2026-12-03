package symbol

import (
	"bytes"
	"debug/elf"
	"errors"
	"os"
	"testing"
)

func loadFile(t *testing.T, p string) *Binary {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadBinary(bytes.NewReader(data))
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
			if b.gotab == nil {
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
	b := loadFile(t, buildVariant(t, "exe"))
	b.gotab = nil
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
	if _, err := LoadBinary(bytes.NewReader([]byte("not an elf file at all"))); err == nil {
		t.Error("LoadBinary(garbage): want error")
	}
}

func sym(name string, typ elf.SymType, sect elf.SectionIndex, addr, size uint64) elf.Symbol {
	return elf.Symbol{Name: name, Info: elf.ST_INFO(elf.STB_GLOBAL, typ), Section: sect, Value: addr, Size: size}
}

func TestFunctionSymbols(t *testing.T) {
	in := []elf.Symbol{
		sym("later", elf.STT_FUNC, 1, 0x3000, 0x10),
		sym("main", elf.STT_FUNC, 1, 0x1000, 0x100),
		sym("main_dyn_alias", elf.STT_FUNC, 1, 0x1000, 0x100), // same address: first wins
		sym("asm_nosize", elf.STT_FUNC, 1, 0x2000, 0),
		sym("asm_sized", elf.STT_FUNC, 1, 0x2000, 0x20), // sized beats sizeless
		sym("memcpy", sttGNUIFunc, 1, 0x4000, 0x8),
		sym("a_variable", elf.STT_OBJECT, 2, 0x5000, 8),
		sym("printf", elf.STT_FUNC, elf.SHN_UNDEF, 0, 0),
		sym("zero", elf.STT_FUNC, 1, 0, 4),
		sym("", elf.STT_FUNC, 1, 0x6000, 4),
	}
	got := functionSymbols(in)
	want := []elfSymbol{
		{0x1000, 0x100, "main"},
		{0x2000, 0x20, "asm_sized"},
		{0x3000, 0x10, "later"},
		{0x4000, 0x8, "memcpy"},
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

func TestLookupSymbol(t *testing.T) {
	syms := []elfSymbol{
		{0x1000, 0x100, "sized"},
		{0x2000, 0, "nosize"},
		{0x3000, 0x10, "last"},
	}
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
		{0xffff_ffff, "", false}, //
	}
	for _, c := range cases {
		got, ok := lookupSymbol(syms, c.addr)
		if got != c.want || ok != c.ok {
			t.Errorf("lookupSymbol(%#x) = %q, %v; want %q, %v", c.addr, got, ok, c.want, c.ok)
		}
	}
	if _, ok := lookupSymbol(nil, 0x1000); ok {
		t.Error("empty table resolved")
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
