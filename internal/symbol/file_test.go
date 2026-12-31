package symbol

import (
	"bytes"
	"compress/zlib"
	"debug/buildinfo"
	"debug/elf"
	"debug/gosym"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// madeSection is a section of a file made by makeELF.
type madeSection struct {
	name  string
	kind  elf.SectionType
	flags elf.SectionFlag
	addr  uint64
	link  uint32
	data  []byte
	says  uint64 // how long it says it is, if that is not true
}

// makeELF writes a small ELF file: one segment with everything, an empty section, the given
// sections, and one with their names.
func makeELF(wide bool, order binary.ByteOrder, sections ...madeSection) []byte {
	names := []byte{0}
	sections = append([]madeSection{{}}, append(sections, madeSection{name: ".shstrtab", kind: elf.SHT_STRTAB})...)
	at := make([]uint32, len(sections))
	for i, s := range sections {
		at[i] = uint32(len(names))
		names = append(append(names, s.name...), 0)
	}
	sections[len(sections)-1].data = names

	id := [elf.EI_NIDENT]byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS32), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)}
	if order == binary.BigEndian {
		id[elf.EI_DATA] = byte(elf.ELFDATA2MSB)
	}
	head := binary.Size(elf.Header32{}) + binary.Size(elf.Prog32{})
	if wide {
		id[elf.EI_CLASS] = byte(elf.ELFCLASS64)
		head = binary.Size(elf.Header64{}) + binary.Size(elf.Prog64{})
	}
	body := make([]byte, 0, 1<<12)
	off := make([]int, len(sections))
	for i, s := range sections {
		for (head+len(body))%16 != 0 {
			body = append(body, 0)
		}
		off[i] = head + len(body)
		body = append(body, s.data...)
	}
	size, count, last := head+len(body), uint16(len(sections)), uint16(len(sections)-1)

	var out []byte
	put := func(v any) { out, _ = binary.Append(out, order, v) }
	if wide {
		put(elf.Header64{Ident: id, Type: uint16(elf.ET_EXEC), Machine: uint16(elf.EM_X86_64), Version: 1, Phoff: 64, Shoff: uint64(size), Ehsize: 64, Phentsize: 56, Phnum: 1, Shentsize: 64, Shnum: count, Shstrndx: last})
		put(elf.Prog64{Type: uint32(elf.PT_LOAD), Flags: 5, Vaddr: 0x400000, Filesz: uint64(size), Memsz: uint64(size), Align: 0x1000})
	} else {
		put(elf.Header32{Ident: id, Type: uint16(elf.ET_EXEC), Machine: uint16(elf.EM_386), Version: 1, Phoff: 52, Shoff: uint32(size), Ehsize: 52, Phentsize: 32, Phnum: 1, Shentsize: 40, Shnum: count, Shstrndx: last})
		put(elf.Prog32{Type: uint32(elf.PT_LOAD), Flags: 5, Vaddr: 0x400000, Filesz: uint32(size), Memsz: uint32(size), Align: 0x1000})
	}
	out = append(out, body...)
	for i, s := range sections {
		says := max(s.says, uint64(len(s.data)))
		if wide {
			put(elf.Section64{Name: at[i], Type: uint32(s.kind), Flags: uint64(s.flags), Addr: s.addr, Off: uint64(off[i]), Size: says, Link: s.link})
		} else {
			put(elf.Section32{Name: at[i], Type: uint32(s.kind), Flags: uint32(s.flags), Addr: uint32(s.addr), Off: uint32(off[i]), Size: uint32(says), Link: s.link})
		}
	}
	return out
}

// makeSymbols writes a symbol table and the names for it.
func makeSymbols(wide bool, order binary.ByteOrder, symbols ...elf.Symbol) (table, names []byte) {
	names = []byte{0}
	table = make([]byte, map[bool]int{true: elf.Sym64Size, false: elf.Sym32Size}[wide]) // the first one is empty
	for _, s := range symbols {
		if wide {
			table, _ = binary.Append(table, order, elf.Sym64{Name: uint32(len(names)), Info: s.Info, Shndx: uint16(s.Section), Value: s.Value, Size: s.Size})
		} else {
			table, _ = binary.Append(table, order, elf.Sym32{Name: uint32(len(names)), Info: s.Info, Shndx: uint16(s.Section), Value: uint32(s.Value), Size: uint32(s.Size)})
		}
		names = append(append(names, s.Name...), 0)
	}
	return table, names
}

// makePclntab writes Go's function table the way the Go versions with this magic number do.
// With another value for count, it lies about the number of functions.
func makePclntab(magic uint32, pointer int, order binary.ByteOrder, start uint64, all []function, count int) []byte {
	word := func(b []byte, v uint64) []byte {
		if pointer == 8 {
			return binary.LittleEndian.AppendUint64(b, v) // replaced below for big endian
		}
		return binary.LittleEndian.AppendUint32(b, uint32(v))
	}
	short := func(b []byte, v uint64) []byte { return binary.LittleEndian.AppendUint32(b, uint32(v)) }
	if order == binary.BigEndian {
		word = func(b []byte, v uint64) []byte {
			if pointer == 8 {
				return binary.BigEndian.AppendUint64(b, v)
			}
			return binary.BigEndian.AppendUint32(b, uint32(v))
		}
		short = func(b []byte, v uint64) []byte { return binary.BigEndian.AppendUint32(b, uint32(v)) }
	}
	var names []byte
	var nameAt []int
	for _, f := range all {
		nameAt = append(nameAt, len(names))
		names = append(append(names, f.name...), 0)
	}
	end := all[len(all)-1].addr + all[len(all)-1].size
	head := append(short(nil, uint64(magic)), 0, 0, 1, byte(pointer))

	// The entries, and after them what they point to. base is what these places count from.
	parts := func(num func([]byte, uint64) []byte, width int, from uint64, base, namesFrom int) []byte {
		const info = 48 // bytes for each function
		var entries, infos []byte
		first := base + (2*len(all)+1)*width + 4
		for i, f := range all {
			entries = num(num(entries, f.addr-from), uint64(first+i*info))
			one := short(num(nil, f.addr-from), uint64(namesFrom+nameAt[i]))
			infos = append(infos, append(one, make([]byte, info-len(one))...)...)
		}
		entries = num(entries, end-from)
		return append(append(entries, 0, 0, 0, 0), infos...)
	}
	n := uint64(count)
	switch magic {
	case magicGo12:
		head = word(head, n)
		body := parts(word, pointer, 0, len(head), 0)
		// The names stand at the very end, and before them a list of files with one entry.
		files := len(head) + len(body)
		namesFrom := files + 8
		body = parts(word, pointer, 0, len(head), namesFrom)
		copy(body[(2*len(all)+1)*pointer:], short(nil, uint64(files)))
		return slices.Concat(head, body, short(short(nil, 1), 0), names)
	case magicGo116:
		at := uint64(8 + 7*pointer)
		for _, v := range []uint64{n, 1, at, at, at, at, at + uint64(len(names))} {
			head = word(head, v)
		}
		return slices.Concat(head, names, parts(word, pointer, 0, 0, 0))
	default:
		at := uint64(8 + 8*pointer)
		for _, v := range []uint64{n, 1, 0, at, at, at, at, at + uint64(len(names))} {
			head = word(head, v)
		}
		return slices.Concat(head, names, parts(short, 4, start, 0, 0))
	}
}

var someFunctions = []function{{0x401000, 0x20, "main.main"}, {0x401020, 0x60, "main.(*worker).step"}, {0x401080, 0x10, "net/http.(*conn).serve"}, {0x401090, 0x70, "runtime.goexit"}}

// Every layout of Go's table is read as Go's own package reads it.
func TestPclntabLayouts(t *testing.T) {
	for _, magic := range []uint32{magicGo12, magicGo116, magicGo118, magicGo120} {
		for _, pointer := range []int{4, 8} {
			for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
				name := fmt.Sprintf("%#x, %d bytes, %v", magic, pointer, order)
				d := makePclntab(magic, pointer, order, 0x401000, someFunctions, len(someFunctions))
				tab, err := gosym.NewTable(nil, gosym.NewLineTable(d, 0x401000))
				if err != nil || len(tab.Funcs) != len(someFunctions) {
					t.Fatalf("%s: Go finds %d functions, %v: the test is wrong", name, len(tab.Funcs), err)
				}
				f, err := NewFile(bytes.NewReader(makeELF(pointer == 8, order,
					madeSection{name: ".text", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC | elf.SHF_EXECINSTR, addr: 0x401000, data: make([]byte, 0x100)},
					madeSection{name: ".gopclntab", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC, addr: 0x402000, data: d})))
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				got := f.goFunctions()
				for i, want := range tab.Funcs {
					if i >= len(got) || got[i] != (function{want.Entry, want.End - want.Entry, want.Name}) || got[i] != someFunctions[i] {
						t.Errorf("%s: %+v, want %+v", name, got, someFunctions)
						break
					}
				}
			}
		}
	}
}

// likeGo compares what is read from a file with what Go's own packages read.
func likeGo(t *testing.T, name string, data []byte) {
	t.Helper()
	want, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	f, err := NewFile(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if len(f.sections) != len(want.Sections) || len(f.segments) != len(want.Progs) || f.machine != want.Machine {
		t.Fatalf("%s: %d sections, %d segments, %v; want %d, %d, %v", name, len(f.sections), len(f.segments), f.machine, len(want.Sections), len(want.Progs), want.Machine)
	}
	for i, w := range want.Sections {
		s := &f.sections[i]
		if s.name != w.Name || s.kind != w.Type || s.flags != w.Flags || s.addr != w.Addr || s.off != w.Offset || s.size != w.FileSize || s.link != w.Link {
			t.Errorf("%s: section %+v, want %+v", name, s, w.SectionHeader)
		}
		if w.Type != elf.SHT_NOBITS && w.Flags&elf.SHF_COMPRESSED == 0 {
			if content, err := w.Data(); err != nil || !bytes.Equal(f.data(s), content) {
				t.Errorf("%s: section %s has other content (%v)", name, w.Name, err)
			}
		}
	}
	for i, w := range want.Progs {
		if s := f.segments[i]; s != (segment{w.Type, w.Off, w.Filesz, w.Vaddr, w.Memsz, w.Align}) {
			t.Errorf("%s: segment %+v, want %+v", name, s, w.ProgHeader)
		}
	}
	for kind, read := range map[elf.SectionType]func() ([]elf.Symbol, error){elf.SHT_SYMTAB: want.Symbols, elf.SHT_DYNSYM: want.DynamicSymbols} {
		symbols, _ := read()
		i := -1 // Go leaves out the first one, which is empty
		for e := range f.symbols(kind) {
			if i >= 0 && i < len(symbols) {
				w := symbols[i]
				if n := string(textAt(e.names, e.name, 1<<20)); n != w.Name || e.addr != w.Value || e.size != w.Size || e.kind != elf.ST_TYPE(w.Info) || e.defined != (w.Section != elf.SHN_UNDEF) {
					t.Fatalf("%s: %v symbol %d: %s %+v, want %+v", name, kind, i, n, e.addr, w)
				}
			}
			i++
		}
		if max(i, 0) != len(symbols) {
			t.Errorf("%s: %d symbols in %v, want %d", name, i, kind, len(symbols))
		}
	}
	info, err := buildinfo.Read(bytes.NewReader(data))
	if got := f.GoVersion(); err == nil && got != info.GoVersion || err != nil && got != "" {
		t.Errorf("%s: Go version %q, want %+v, %v", name, got, info, err)
	}
	if f.refused {
		t.Errorf("%s: a part was refused", name)
	}
}

// Files are read as Go's own packages read them: real ones, and made-up ones for computers that
// nobody has here (32 bits, and the high byte first).
func TestFileLikeGo(t *testing.T) {
	for _, v := range variants {
		data := readFile(t, buildVariant(t, v.name))
		likeGo(t, v.name, data)

		f, err := NewFile(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		text, table := f.section(".text"), pclntabBySection(f)[0]
		tab, err := gosym.NewTable(nil, gosym.NewLineTable(table.data, goCodeStart(f, table.addr, text)))
		if err != nil {
			t.Fatal(err)
		}
		got := f.goFunctions()
		if len(got) != len(tab.Funcs) || len(got) < 1000 {
			t.Fatalf("%s: %d functions, want %d", v.name, len(got), len(tab.Funcs))
		}
		for i, w := range tab.Funcs {
			if got[i] != (function{w.Entry, w.End - w.Entry, shortName(w.Name)}) {
				t.Fatalf("%s: function %d is %+v, want %+v", v.name, i, got[i], w)
			}
		}
	}
	version := append(append([]byte("\xff Go buildinf:\x08\x02"), make([]byte, 16)...), "\x08go1.99.7\x00"...)
	for _, wide := range []bool{true, false} {
		for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
			table, names := makeSymbols(wide, order, sym("later", elf.STT_FUNC, 1, 0x3000, 0x10), sym("a", elf.STT_OBJECT, 2, 0x5000, 8), sym("printf", elf.STT_FUNC, elf.SHN_UNDEF, 0, 0))
			start := uint64(0x400060) // where the first section is in memory
			if wide {
				start = 0x400080
			}
			likeGo(t, fmt.Sprintf("made up, 64-bit %v, %v", wide, order), makeELF(wide, order,
				madeSection{name: ".go.buildinfo", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC | elf.SHF_WRITE, addr: start, data: version},
				madeSection{name: ".symtab", kind: elf.SHT_SYMTAB, link: 3, data: table},
				madeSection{name: ".strtab", kind: elf.SHT_STRTAB, data: names},
				madeSection{name: ".text", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC | elf.SHF_EXECINSTR, addr: 0x401000, data: make([]byte, 100)}))
		}
	}
}

// Before Go 1.18, a program had a pointer to its version.
func TestGoVersionOld(t *testing.T) {
	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		make17 := func(at, size uint64) []byte {
			b := append([]byte("\xff Go buildinf:\x08\x00"), make([]byte, 16)...)
			if order == binary.BigEndian {
				b[15] = 1
			}
			order.PutUint64(b[16:], at)
			b, _ = binary.Append(b, order, []uint64{at + 16, size})
			return append(b, "go1.17.13 and more"...)
		}
		// The section starts at 0x80 of the file, which is loaded at 0x400000. It has 32 bytes, and
		// what it points to follows in another one.
		file := func(at, size uint64) []byte {
			b := make17(at, size)
			return makeELF(true, order,
				madeSection{name: ".go.buildinfo", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC | elf.SHF_WRITE, addr: 0x400080, data: b[:32]},
				madeSection{name: ".data", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC | elf.SHF_WRITE, addr: 0x4000a0, data: b[32:]})
		}
		likeGo(t, "Go 1.17", file(0x4000a0, 9))
		for _, tc := range []struct {
			at, size uint64
			want     string
		}{{0x4000a0, 9, "go1.17.13"}, {0x4000a0, 1 << 62, ""}, {1 << 62, 9, ""}, {0, 9, ""}} {
			f, err := NewFile(bytes.NewReader(file(tc.at, tc.size)))
			if err != nil {
				t.Fatal(err)
			}
			if got := f.GoVersion(); got != tc.want {
				t.Errorf("%v, a pointer to %#x, %d bytes: %q, want %q", order, tc.at, tc.size, got, tc.want)
			}
		}
	}
}

// sparse is a file with a hole: endless zeros that take no room on the disk.
type sparse struct {
	data []byte
	size int64
}

func (s sparse) ReadAt(p []byte, off int64) (int, error) {
	n := int(min(int64(len(p)), max(s.size-off, 0)))
	clear(p[:n])
	if off < int64(len(s.data)) {
		copy(p[:n], s.data[off:])
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// allocated returns how much memory fn asks for in all, in MB.
func allocated(fn func()) int {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return int((after.TotalAlloc - before.TotalAlloc) >> 20)
}

// Somebody can run a program whose file asks for far more memory than there is, or for work
// without end. It gets no names, and that costs the agent next to nothing.
func TestHostileFiles(t *testing.T) {
	text := madeSection{name: ".text", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC | elf.SHF_EXECINSTR, addr: 0x401000, data: make([]byte, 0x100)}
	table := func(data []byte) madeSection {
		return madeSection{name: ".gopclntab", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC, addr: 0x402000, data: data}
	}
	le := binary.LittleEndian
	good := makePclntab(magicGo120, 8, le, 0x401000, someFunctions, len(someFunctions))
	var bomb bytes.Buffer // 64 MB of zeros in 64 KB
	z := zlib.NewWriter(&bomb)
	z.Write(make([]byte, 64<<20))
	z.Close()
	packed := append(le.AppendUint64(le.AppendUint64(le.AppendUint32(le.AppendUint32(nil, 1), 0), 64<<20), 1), bomb.Bytes()...)

	// 20,000 functions whose names are all the same 1 MB: 20 GB, if each one got its own copy.
	long := bytes.Repeat([]byte("n"), 1<<20)
	var same []byte
	for i := range uint64(20_000) {
		same, _ = binary.Append(same, le, elf.Sym64{Name: 0, Info: elf.ST_INFO(elf.STB_GLOBAL, elf.STT_FUNC), Shndx: 1, Value: 0x401000 + i, Size: 1})
	}
	// The same in Go's own table.
	many := make([]function, 20_000)
	for i := range many {
		many[i] = function{0x401000 + uint64(i), 1, ""}
	}
	many[0].name = string(long)
	manyTable := makePclntab(magicGo120, 8, le, 0x401000, many, len(many))
	at := le.Uint64(manyTable[8+7*8:])
	for i := range many { // every function's name is the first one
		clear(manyTable[at:][uint64(le.Uint32(manyTable[at+uint64(i)*8+4:]))+4:][:4])
	}
	// Seven more places that look like the start of that table.
	eightTables := manyTable
	for range 7 {
		const size = 8 + 8*8
		head := slices.Clone(eightTables[:size])
		for _, part := range []int{8 + 3*8, 8 + 7*8} { // the names and the functions are now further away
			le.PutUint64(head[part:], le.Uint64(head[part:])+size)
		}
		eightTables = append(head, eightTables...)
	}
	version := append(append([]byte("\xff Go buildinf:\x08\x02"), make([]byte, 16)...), "\x08go1.99.7\x00"...)
	big := text
	big.says = 1 << 40

	for name, data := range map[string][]byte{
		"a table with a billion functions":               makeELF(true, le, text, table(makePclntab(magicGo120, 8, le, 0x401000, someFunctions, 1<<30))),
		"one with more than a number can hold":           makeELF(true, le, text, table(makePclntab(magicGo120, 8, le, 0x401000, someFunctions, -1))),
		"an old table with a billion functions":          makeELF(true, le, text, table(makePclntab(magicGo12, 8, le, 0x401000, someFunctions, 1<<30))),
		"a table that ends early":                        makeELF(true, le, text, table(good[:len(good)/2])),
		"a packed table":                                 makeELF(true, le, text, madeSection{name: ".gopclntab", kind: elf.SHT_PROGBITS, flags: elf.SHF_COMPRESSED, data: packed}),
		"packed names":                                   makeELF(true, le, text, madeSection{name: ".symtab", kind: elf.SHT_SYMTAB, link: 3, data: same[:24]}, madeSection{name: ".strtab", kind: elf.SHT_STRTAB, flags: elf.SHF_COMPRESSED, data: packed}),
		"a symbol table that says it has a terabyte":     makeELF(true, le, text, madeSection{name: ".symtab", kind: elf.SHT_SYMTAB, link: 3, data: same[:24], says: 1 << 40}, madeSection{name: ".strtab", kind: elf.SHT_STRTAB}),
		"one that says it has 200 MB":                    makeELF(true, le, text, madeSection{name: ".symtab", kind: elf.SHT_SYMTAB, link: 3, data: same[:24], says: 200 << 20}, madeSection{name: ".strtab", kind: elf.SHT_STRTAB}),
		"a symbol table whose names are in no section":   makeELF(true, le, text, madeSection{name: ".symtab", kind: elf.SHT_SYMTAB, link: 1 << 31, data: same[:24]}),
		"20,000 functions with the same name of 1 MB":    makeELF(true, le, text, madeSection{name: ".symtab", kind: elf.SHT_SYMTAB, link: 3, data: same}, madeSection{name: ".strtab", kind: elf.SHT_STRTAB, data: long}),
		"20,000 Go functions with the same name of 1 MB": makeELF(true, le, madeSection{name: ".text", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC | elf.SHF_EXECINSTR, addr: 0x401000, data: make([]byte, 20_000)}, table(manyTable)),
		"eight tables with the same name of 1 MB": makeELF(true, le, text,
			madeSection{name: ".rodata", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC, addr: 0x402000, data: eightTables},
			madeSection{name: ".go.buildinfo", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC, addr: 0x600000, data: version}),
		"one word a million times, the address of a table": makeELF(true, le, text, table(good[:80]), madeSection{name: ".data", kind: elf.SHT_PROGBITS, flags: elf.SHF_WRITE | elf.SHF_ALLOC, addr: 0x500000, data: bytes.Repeat(le.AppendUint64(nil, 0x402000), 1<<20)}),
	} {
		used := allocated(func() {
			if b, err := LoadBinary(bytes.NewReader(data), nil); err == nil {
				t.Errorf("%s: %v, want an error", name, b)
			}
		})
		most := 40
		if strings.Contains(name, "same name") {
			most = 3 * maxNames >> 20 // one after the other, never all of them at once, and that takes a second
		}
		if used > most {
			t.Errorf("%s: a file of %d KB needs %d MB, want %d at most", name, len(data)>>10, used, most)
		}
	}

	// A file with a hole can really have all that a section says.
	hole := sparse{makeELF(true, le, big, madeSection{name: ".symtab", kind: elf.SHT_SYMTAB, link: 1, data: same[:24], says: 1 << 40}), 1 << 41}
	if used := allocated(func() {
		if _, err := LoadBinary(hole, nil); !errors.Is(err, errTooLarge) {
			t.Errorf("a file with a hole: %v, want %v", err, errTooLarge)
		}
	}); used > 1 {
		t.Errorf("a file with a hole: %d MB", used)
	}

	// Numbers in the header that no real program has.
	for name, change := range map[string]func(h *elf.Header64){
		"65,535 sections":           func(h *elf.Header64) { h.Shnum = 0xffff },
		"headers of 64 KB each":     func(h *elf.Header64) { h.Shentsize = 0xffff },
		"65,535 segments":           func(h *elf.Header64) { h.Phnum = 0xffff },
		"segment headers of 64 KB":  func(h *elf.Header64) { h.Phentsize = 0xffff },
		"headers behind the end":    func(h *elf.Header64) { h.Shoff = 1 << 40 },
		"headers before the start":  func(h *elf.Header64) { h.Shoff = 1<<64 - 1 },
		"no ELF file":               func(h *elf.Header64) { h.Ident[0] = 'M' },
		"segments behind the end":   func(h *elf.Header64) { h.Phoff = 1 << 63 },
		"32 bits, which is not so":  func(h *elf.Header64) { h.Ident[elf.EI_CLASS] = byte(elf.ELFCLASS32) },
		"high byte first, not true": func(h *elf.Header64) { h.Ident[elf.EI_DATA] = byte(elf.ELFDATA2MSB) },
	} {
		data := makeELF(true, le, text, table(good))
		var h elf.Header64
		binary.Decode(data, le, &h)
		change(&h)
		binary.Encode(data, le, h)
		if used := allocated(func() {
			if b, err := LoadBinary(sparse{data, 1 << 40}, nil); err == nil {
				t.Errorf("%s: %v, want an error", name, b)
			}
		}); used > 1 {
			t.Errorf("%s: %d MB", name, used)
		}
	}

	// The file they were made from is fine.
	b, err := LoadBinary(bytes.NewReader(makeELF(true, le, text, table(good))), nil)
	if err != nil {
		t.Fatal(err)
	}
	if name, ok := b.Func(0x401025); !ok || name != "main.(*worker).step" {
		t.Errorf("0x401025 is %q, %v", name, ok)
	}
}

// The name of a function is shown in terminals and web pages, whoever wrote it.
func TestShortName(t *testing.T) {
	for in, want := range map[string]string{
		"main.main":            "main.main",
		"a\x1b[2Jb\nc\x00\xff": "a?[2Jb?c??",
		"evil\x1b]0;title\x07": "evil?]0;title?",
		"main.F[go.shape.int]": "main.F[...]",
		"ஆசிரியர்.வணக்கம்":             "ஆசிரியர்.வணக்கம்",
		strings.Repeat("ab", maxName):  strings.Repeat("ab", maxName/2) + "...",
		strings.Repeat("ஆ", maxName):   strings.Repeat("ஆ", maxName/3) + "...",
		"_ZN" + strings.Repeat("x", 9): "_ZNxxxxxxxxx",
	} {
		if got := shortName(in); got != want {
			t.Errorf("%.40q: %.60q, want %.60q", in, got, want)
		}
	}
}

// Whatever a file says, reading it ends, does not crash the agent, and needs no more memory
// than the file is long, some times over. go test -fuzz FuzzLoadBinary ./internal/symbol
func FuzzLoadBinary(f *testing.F) {
	le := binary.LittleEndian
	text := madeSection{name: ".text", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC | elf.SHF_EXECINSTR, addr: 0x401000, data: make([]byte, 0x100)}
	for _, magic := range []uint32{magicGo12, magicGo116, magicGo120} {
		table, names := makeSymbols(true, le, sym("main", elf.STT_FUNC, 1, 0x401000, 0x10), sym("runtime.pclntab", elf.STT_OBJECT, 2, 0x402000, 8), sym("runtime.epclntab", elf.STT_OBJECT, 2, 0x402100, 8))
		module := make([]byte, 256)
		le.PutUint64(module, 0x402000)
		le.PutUint64(module[moduleText:], 0x401010)
		version := append(append([]byte("\xff Go buildinf:\x08\x02"), make([]byte, 16)...), "\x08go1.99.7\x00"...)
		for _, name := range []string{".gopclntab", ".rodata"} {
			f.Add(makeELF(true, le, text,
				madeSection{name: name, kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC, addr: 0x402000, data: makePclntab(magic, 8, le, 0x401000, someFunctions, len(someFunctions))},
				madeSection{name: ".symtab", kind: elf.SHT_SYMTAB, link: 4, data: table},
				madeSection{name: ".strtab", kind: elf.SHT_STRTAB, data: names},
				madeSection{name: ".data", kind: elf.SHT_PROGBITS, flags: elf.SHF_WRITE | elf.SHF_ALLOC, addr: 0x500000, data: module},
				madeSection{name: ".go.buildinfo", kind: elf.SHT_PROGBITS, flags: elf.SHF_ALLOC | elf.SHF_WRITE, addr: 0x505000, data: version},
				madeSection{name: ".note.gnu.build-id", kind: elf.SHT_NOTE, data: append(le.AppendUint32(le.AppendUint32(le.AppendUint32(nil, 4), 4), 3), "GNU\x00abcd"...)}))
		}
	}
	table, names := makeSymbols(false, binary.BigEndian, sym("main", elf.STT_FUNC, 1, 0x401000, 0x10))
	f.Add(makeELF(false, binary.BigEndian, text, madeSection{name: ".symtab", kind: elf.SHT_DYNSYM, link: 3, data: table}, madeSection{name: ".strtab", kind: elf.SHT_STRTAB, data: names}))
	index, entries := makeUnwind(le, 0x300000, 0x301000, someFunctions)
	f.Add(makeELF(true, le, text, index, entries))
	f.Add(makeELF(true, le, makeStubs()...))
	f.Fuzz(func(t *testing.T, data []byte) {
		used := allocated(func() {
			file, err := NewFile(bytes.NewReader(data))
			if err != nil {
				return
			}
			file.GoVersion()
			file.Address("runtime.tlsg")
			file.ThreadData()
			b, err := file.binary(func(string) (openFile, error) { return nil, os.ErrNotExist })
			if err != nil {
				return
			}
			for _, s := range b.loads {
				if addr, ok := b.Vaddr(s.off); ok {
					b.Func(addr)
					b.Start(addr)
				}
			}
			b.Code("main.main")
		})
		if used > 8+len(data)>>12 {
			t.Errorf("a file of %d bytes needs %d MB", len(data), used)
		}
	})
}
