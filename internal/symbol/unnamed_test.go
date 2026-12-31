package symbol

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// makeUnwind writes .eh_frame_hdr and .eh_frame for these functions, as compilers and linkers do.
func makeUnwind(order binary.ByteOrder, indexAt, entriesAt uint64, all []function) (index, entries madeSection) {
	put := func(b []byte, v ...uint64) []byte {
		for _, v := range v {
			b, _ = binary.Append(b, order, uint32(v))
		}
		return b
	}
	list := put([]byte{1, 0x1b, 3, 0x3b}, entriesAt-(indexAt+4), uint64(len(all)))
	data := make([]byte, 24) // what all entries have in common
	for _, f := range all {
		list = put(list, f.addr-indexAt, entriesAt+uint64(len(data))-indexAt)
		data = put(data, 16, uint64(len(data)+4))
		data = put(data, f.addr-(entriesAt+uint64(len(data))), f.size, 0)
	}
	return madeSection{name: ".eh_frame_hdr", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC, addr: indexAt, data: list},
		madeSection{name: ".eh_frame", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC, addr: entriesAt, data: append(data, 0, 0, 0, 0)}
}

// A program without names still says where its functions are, so everything in one of them
// counts together.
func TestNameless(t *testing.T) {
	text := madeSection{name: ".text", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC | elf.SHF_EXECINSTR, addr: 0x401000, data: make([]byte, 0x2000)}
	functions := []function{{addr: 0x401000, size: 0x40}, {addr: 0x401040, size: 0x60}, {addr: 0x401100, size: 0x20}, {addr: 0x401200, size: 0x80}, {addr: 0x401240, size: 0x10}, {addr: 0x401300, size: 0x10}}
	want := map[uint64]string{
		0x401000: "write", 0x40103f: "write",
		0x401040: "+0x1040", 0x40109f: "+0x1040",
		0x4010a0: "+0x10a0", 0x4010a1: "+0x10a1", // in no function
		0x401110: "asm", 0x401120: "+0x1120", // the exported name has no size, but the table does
		0x401200: "+0x1200", 0x401245: "+0x1200", 0x401260: "+0x1200", // one inside of it is a piece of it
		0x401305: "+0x1300", 0x401310: "+0x1310",
	}
	for _, c := range []struct {
		wide  bool
		order binary.ByteOrder
		at    uint64 // where the table is: behind the code or before it
	}{{true, binary.LittleEndian, 0x404000}, {true, binary.BigEndian, 0x300000}, {false, binary.LittleEndian, 0x300000}, {false, binary.BigEndian, 0x404000}} {
		table, names := makeSymbols(c.wide, c.order, sym("write", elf.STT_FUNC, 1, 0x401000, 0x40), sym("asm", elf.STT_FUNC, 1, 0x401100, 0))
		index, entries := makeUnwind(c.order, c.at, c.at+0x1000, functions)
		dynamic := madeSection{name: ".dynsym", kind: elf.SHT_DYNSYM, link: 3, data: table}
		data := makeELF(c.wide, c.order, text, dynamic, madeSection{name: ".dynstr", kind: elf.SHT_STRTAB, data: names}, index, entries)
		r := New(fstest.MapFS{
			"proc/7/maps":          {Data: []byte("00400000-00404000 r-xp 00000000 08:01 7 /srv/shop\n")},
			"proc/7/root/srv/shop": {Data: data},
		}, Config{})
		for addr, want := range want {
			if strings.HasPrefix(want, "+") {
				want = "[unknown] shop" + want
			}
			if got, _, ok := r.Resolve(7, addr); got != want || ok == strings.HasPrefix(want, "[") {
				t.Errorf("%v: 0x%x is %q, want %q", c, addr, got, want)
			}
		}

		// With a table that is damaged, or written in another way, only the exported names are left.
		for name, change := range map[string]func(b []byte) []byte{
			"half of the head": func(b []byte) []byte { return b[:6] },
			"another version":  func(b []byte) []byte { b[0] = 2; return b },
			"other numbers":    func(b []byte) []byte { b[3] = 0x1b; return b },
			"nothing":          func(b []byte) []byte { return nil },
		} {
			index := index
			index.data = change(slices.Clone(index.data))
			b, err := LoadBinary(bytes.NewReader(makeELF(c.wide, c.order, text, dynamic, madeSection{name: ".dynstr", kind: elf.SHT_STRTAB, data: names}, index, entries)), nil)
			if err != nil {
				t.Fatal(name, err)
			}
			if fn, _ := b.Func(0x401010); fn != "write" || b.Start(0x401050) != 0x401050 || len(b.elf.addr) != 2 {
				t.Errorf("%s: %q, 0x%x, %d functions", name, fn, b.Start(0x401050), len(b.elf.addr))
			}
		}

		// One that says it has more functions than it can hold, or no sizes, still says where they begin.
		index.data = slices.Clone(index.data)
		c.order.PutUint32(index.data[8:], 1<<32-1)
		entries.data = entries.data[:20]
		b, err := LoadBinary(bytes.NewReader(makeELF(c.wide, c.order, text, index, entries)), nil)
		if err != nil {
			t.Fatal(err)
		}
		if at := []uint64{b.Start(0x401010), b.Start(0x4010ff), b.Start(0x401245), b.Start(0x4012ff)}; !slices.Equal(at, []uint64{0x401000, 0x401040, 0x401240, 0x401240}) {
			t.Errorf("without sizes: %x", at)
		}
		if fn, ok := b.Func(0x401010); ok || fn != "" {
			t.Errorf("a function without a name is called %q", fn)
		}
	}
}

// makeStubs is what a program has that calls three functions of other libraries, in all the ways
// that linkers write such calls.
func makeStubs() []madeSection {
	le := binary.LittleEndian
	table, names := makeSymbols(true, le, sym("memcmp", elf.STT_FUNC, elf.SHN_UNDEF, 0, 0), sym("_ZN4shop6Basket3sumEi", elf.STT_FUNC, elf.SHN_UNDEF, 0, 0), sym("free", elf.STT_FUNC, elf.SHN_UNDEF, 0, 0))
	rela := func(slots ...uint64) (b []byte) {
		for i, slot := range slots {
			b, _ = binary.Append(b, le, elf.Rela64{Off: slot, Info: uint64(i+1)<<32 | uint64(elf.R_X86_64_JMP_SLOT)})
		}
		return b
	}
	// A stub at this address: bytes, then the jump to what is in the slot, then bytes up to its size.
	stub := func(code []byte, at uint64, before string, slot uint64, size int) []byte {
		b := append([]byte(before), 0xff, 0x25)
		b = le.AppendUint32(b, uint32(slot-(at+uint64(len(code)+len(before)+6))))
		return append(append(code, b...), bytes.Repeat([]byte{0x90}, size-len(b))...)
	}
	const endbr = "\xf3\x0f\x1e\xfa"
	section := func(name string, addr uint64, before string, size int, code []byte) madeSection {
		for i := range uint64(3) {
			code = stub(code, addr, before, 0x404000+8*i, size)
		}
		return madeSection{name: name, kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC | elf.SHF_EXECINSTR, addr: addr, data: code}
	}
	return []madeSection{
		{name: ".dynsym", kind: elf.SHT_DYNSYM, link: 2, data: table},
		{name: ".dynstr", kind: elf.SHT_STRTAB, data: names},
		{name: ".rela.plt", kind: elf.SHT_RELA, flags: elf.SHF_ALLOC, link: 1, data: rela(0x404000, 0x404008, 0x404010)},
		section(".plt", 0x401020, "", 16, make([]byte, 16)),                  // GNU ld; the first one is for all
		section(".plt.sec", 0x401100, endbr+"\xf2", 16, nil),                 // GNU ld on Ubuntu
		section(".plt", 0x401200, endbr+"\x41\xbb\x00\x00\x00\x00", 16, nil), // mold
		section(".plt.got", 0x401300, "", 8, nil),
		section(".plt.got", 0x401400, endbr, 16, nil),
	}
}

func TestStubs(t *testing.T) {
	sections := makeStubs()
	b, err := LoadBinary(bytes.NewReader(makeELF(true, binary.LittleEndian, sections...)), nil)
	if err != nil {
		t.Fatal(err)
	}
	for at, want := range map[uint64]string{
		0x401020: "", 0x401030: "memcmp@plt", 0x40103f: "memcmp@plt", 0x401040: "shop::Basket::sum@plt", 0x401050: "free@plt", 0x401060: "",
		0x401100: "memcmp@plt", 0x401110: "shop::Basket::sum@plt", 0x40112f: "free@plt", 0x401130: "",
		0x401200: "memcmp@plt", 0x40120c: "memcmp@plt", 0x401210: "shop::Basket::sum@plt",
		0x401300: "memcmp@plt", 0x401308: "shop::Basket::sum@plt", 0x401310: "free@plt", 0x401318: "",
		0x401400: "memcmp@plt", 0x401410: "shop::Basket::sum@plt",
	} {
		if got, _ := b.Func(at); got != want {
			t.Errorf("0x%x is %q, want %q", at, got, want)
		}
	}

	// A list that names a function which is not there, or no slot of a stub, is not believed.
	for name, change := range map[string]func(rela []byte){
		"no such function": func(rela []byte) { binary.LittleEndian.PutUint32(rela[12:], 1<<31) },
		"another slot":     func(rela []byte) { rela[1]++ },
		"another kind":     func(rela []byte) { rela[8] = byte(elf.R_X86_64_RELATIVE) },
	} {
		sections := slices.Clone(sections)
		sections[2].data = slices.Clone(sections[2].data)
		change(sections[2].data)
		b, err := LoadBinary(bytes.NewReader(makeELF(true, binary.LittleEndian, sections...)), nil)
		if err != nil {
			t.Fatal(name, err)
		}
		if first, _ := b.Func(0x401100); first != "" {
			t.Errorf("%s: %q", name, first)
		}
		if second, _ := b.Func(0x401110); second != "shop::Basket::sum@plt" {
			t.Errorf("%s: the second one is %q", name, second)
		}
	}
}
