package symbol

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"iter"
	"math"
	"slices"
)

// The agent runs as root and reads the file of every program that runs, also of one that was
// made to hurt it. Go's packages for such files (debug/elf, debug/gosym, debug/buildinfo) believe
// every number in them, so a small file can make them ask for more memory than there is, and that
// ends the whole agent. So the few parts that the agent needs are read here and in gotable.go,
// and each number is checked before it is used. No real program comes near these limits.
const (
	maxRead      = 256 << 20 // bytes from one file, all its parts together
	maxHeaders   = 1024      // sections; most programs have about 40
	maxFunctions = 2 << 20   // in one table
	maxNames     = 128 << 20 // bytes of the names in all tables of a file together
	maxName      = 1 << 10   // bytes that are kept of one name
	maxLongName  = 64 << 10  // bytes of a name before withoutTypes shortens it
)

var errTooLarge = errors.New("a program file that asks for too much")

// File is an ELF file, the format of programs and libraries on Linux.
type File struct {
	r        io.ReaderAt
	left     uint64 // how many bytes may still be read,
	names    int    // and how many bytes of functions' names
	refused  bool   // something was larger than that
	order    binary.ByteOrder
	wide     bool // 64-bit
	machine  elf.Machine
	sections []section
	segments []segment
}

// section is a part of the file with one purpose, such as the code or the names of functions.
type section struct {
	name            string
	kind            elf.SectionType
	flags           elf.SectionFlag
	addr, off, size uint64 // where it is in memory and in the file
	link            uint32 // the section that belongs to it: a symbol table's names
	read            bool   // what it holds is in content
	content         []byte
}

// segment is a part of the file that is loaded into memory as a whole.
type segment struct {
	kind                             elf.ProgType
	off, filesz, vaddr, memsz, align uint64
}

// NewFile reads what is where in an ELF file.
func NewFile(r io.ReaderAt) (*File, error) {
	f := &File{r: r, left: maxRead, names: maxNames, order: binary.LittleEndian}
	start, err := f.bytes(0, 64)
	if err != nil {
		return nil, err
	}
	if string(start[:4]) != elf.ELFMAG {
		return nil, errors.New("not an ELF file")
	}
	if elf.Data(start[elf.EI_DATA]) == elf.ELFDATA2MSB {
		f.order = binary.BigEndian
	}
	var names []uint32 // where each section's name is
	var namesIn uint16 // and in which section
	add := func(name, kind uint32, flags, addr, off, size uint64, link uint32) {
		names = append(names, name)
		f.sections = append(f.sections, section{kind: elf.SectionType(kind), flags: elf.SectionFlag(flags), addr: addr, off: off, size: size, link: link})
	}
	if f.wide = elf.Class(start[elf.EI_CLASS]) == elf.ELFCLASS64; f.wide {
		var h elf.Header64
		_, _ = binary.Decode(start, f.order, &h)
		f.machine, namesIn = elf.Machine(h.Machine), h.Shstrndx
		segments, err1 := headers[elf.Prog64](f, h.Phoff, h.Phnum, h.Phentsize)
		sections, err2 := headers[elf.Section64](f, h.Shoff, h.Shnum, h.Shentsize)
		for _, p := range segments {
			f.segments = append(f.segments, segment{elf.ProgType(p.Type), p.Off, p.Filesz, p.Vaddr, p.Memsz, p.Align})
		}
		for _, s := range sections {
			add(s.Name, s.Type, s.Flags, s.Addr, s.Off, s.Size, s.Link)
		}
		err = errors.Join(err1, err2)
	} else {
		var h elf.Header32
		_, _ = binary.Decode(start, f.order, &h)
		f.machine, namesIn = elf.Machine(h.Machine), h.Shstrndx
		segments, err1 := headers[elf.Prog32](f, uint64(h.Phoff), h.Phnum, h.Phentsize)
		sections, err2 := headers[elf.Section32](f, uint64(h.Shoff), h.Shnum, h.Shentsize)
		for _, p := range segments {
			f.segments = append(f.segments, segment{elf.ProgType(p.Type), uint64(p.Off), uint64(p.Filesz), uint64(p.Vaddr), uint64(p.Memsz), uint64(p.Align)})
		}
		for _, s := range sections {
			add(s.Name, s.Type, uint64(s.Flags), uint64(s.Addr), uint64(s.Off), uint64(s.Size), s.Link)
		}
		err = errors.Join(err1, err2)
	}
	if err != nil {
		return nil, err
	}
	if int(namesIn) < len(f.sections) {
		text := f.data(&f.sections[namesIn])
		for i, at := range names {
			f.sections[i].name = string(textAt(text, uint64(at), 64)) // ".data.rel.ro.gopclntab" is a long one
		}
	}
	return f, nil
}

// headers reads count headers of type T.
func headers[T any](f *File, at uint64, count, size uint16) ([]T, error) {
	if count == 0 {
		return nil, nil
	}
	list := make([]T, min(count, maxHeaders))
	if count > maxHeaders || int(size) != binary.Size(list[0]) {
		return nil, errTooLarge
	}
	b, err := f.bytes(at, uint64(count)*uint64(size))
	if err != nil {
		return nil, err
	}
	_, err = binary.Decode(b, f.order, list)
	return list, err
}

// bytes reads a piece of the file.
func (f *File) bytes(at, size uint64) ([]byte, error) {
	if size > f.left || at > math.MaxInt64-size {
		f.refused = true
		return nil, errTooLarge
	}
	f.left -= size
	if size == 0 {
		return nil, nil
	}
	var last [1]byte // a short file can say that it has a long piece
	if n, err := f.r.ReadAt(last[:], int64(at+size-1)); n < 1 {
		return nil, err
	}
	b := make([]byte, size)
	if n, err := f.r.ReadAt(b, int64(at)); n < len(b) {
		return nil, err
	}
	return b, nil
}

// data returns what a section holds, or nil. It is read only once. A packed section counts as
// empty: it could be a thousand times as large once it is unpacked, and compilers pack only what
// debuggers read.
func (f *File) data(s *section) []byte {
	if s == nil || s.kind == elf.SHT_NOBITS || s.flags&elf.SHF_COMPRESSED != 0 {
		return nil
	}
	if !s.read {
		s.read = true
		s.content, _ = f.bytes(s.off, s.size)
	}
	return s.content
}

// section returns the first section with this name, or nil.
func (f *File) section(name string) *section {
	for i := range f.sections {
		if f.sections[i].name == name {
			return &f.sections[i]
		}
	}
	return nil
}

// textAt returns the text at a place, which ends before a zero byte, or its first bytes.
func textAt(b []byte, at uint64, most int) []byte {
	if at >= uint64(len(b)) {
		return nil
	}
	b = b[at:]
	b = b[:min(len(b), most)]
	if end := bytes.IndexByte(b, 0); end >= 0 {
		b = b[:end]
	}
	return b
}

// entry is one symbol of a symbol table: the name of a function or a variable.
type entry struct {
	kind       elf.SymType
	defined    bool // in this file, and not in another one
	addr, size uint64
	names      []byte // its name is in there,
	name       uint64 // from here on
}

// symbols goes through one of the two symbol tables that a file can have, .symtab and .dynsym.
func (f *File) symbols(kind elf.SectionType) iter.Seq[entry] {
	return func(yield func(entry) bool) {
		i := slices.IndexFunc(f.sections, func(s section) bool { return s.kind == kind })
		if i < 0 || int(f.sections[i].link) >= len(f.sections) {
			return
		}
		table, names := f.data(&f.sections[i]), f.data(&f.sections[f.sections[i].link])
		size := elf.Sym32Size
		if f.wide {
			size = elf.Sym64Size
		}
		for ; len(table) >= size; table = table[size:] {
			e := entry{names: names, name: uint64(f.order.Uint32(table))}
			var info byte
			var section uint16
			if f.wide {
				info, section = table[4], f.order.Uint16(table[6:])
				e.addr, e.size = f.order.Uint64(table[8:]), f.order.Uint64(table[16:])
			} else {
				info, section = table[12], f.order.Uint16(table[14:])
				e.addr, e.size = uint64(f.order.Uint32(table[4:])), uint64(f.order.Uint32(table[8:]))
			}
			e.kind, e.defined = elf.ST_TYPE(info), elf.SectionIndex(section) != elf.SHN_UNDEF
			if !yield(e) {
				return
			}
		}
	}
}

// Address returns the address of a function or variable that .symtab names.
func (f *File) Address(name string) (uint64, bool) {
	for e := range f.symbols(elf.SHT_SYMTAB) {
		if string(textAt(e.names, e.name, len(name)+1)) == name {
			return e.addr, true
		}
	}
	return 0, false
}

// ThreadData returns how much memory each thread gets for its own variables, and how that is
// aligned. It is 0 if the program has none.
func (f *File) ThreadData() (size, align uint64) {
	for _, s := range f.segments {
		if s.kind == elf.PT_TLS {
			return s.memsz, max(s.align, 1)
		}
	}
	return 0, 1
}

// GoVersion returns the version of Go that built the file, such as "go1.27.4", or "" if it is no
// Go program. The linker writes it into a section of its own, after 14 known bytes, the size of a
// pointer and some flags. Since Go 1.18 it stands at byte 32, after its length. Before, there was
// a pointer to it at byte 16: to its own pointer and its length, as Go keeps every text.
func (f *File) GoVersion() string {
	info := f.data(f.section(".go.buildinfo"))
	if len(info) < 32 || !bytes.HasPrefix(info, []byte("\xff Go buildinf:")) {
		return ""
	}
	if info[15]&2 != 0 {
		size, n := binary.Uvarint(info[32:])
		if n <= 0 || size > uint64(len(info)-32-n) {
			return ""
		}
		return shortName(string(info[32+n:][:size]))
	}
	pointer := uint64(4)
	if f.wide {
		pointer = 8
	}
	text := f.memory(number(info[16:], pointer, f.order), 2*pointer)
	if text == nil {
		return ""
	}
	return shortName(string(f.memory(number(text, pointer, f.order), min(number(text[pointer:], pointer, f.order), maxName))))
}

// memory returns what the file has for this place in memory, or nil.
func (f *File) memory(addr, size uint64) []byte {
	for _, s := range f.segments {
		if s.kind == elf.PT_LOAD && addr >= s.vaddr && addr-s.vaddr < s.filesz && size <= s.filesz-(addr-s.vaddr) {
			b, _ := f.bytes(s.off+addr-s.vaddr, size)
			return b
		}
	}
	return nil
}

// buildID returns the hash the linker gave this build, in hex, or "". It is an ELF note:
// the sizes of name and hash, a type, the name "GNU", the hash.
func (f *File) buildID() string {
	note := f.data(f.section(".note.gnu.build-id"))
	if len(note) < 16 || string(note[12:16]) != "GNU\x00" {
		return ""
	}
	id := note[16:]
	if size := f.order.Uint32(note[4:]); uint64(size) <= uint64(len(id)) {
		return hex.EncodeToString(id[:min(size, 64)])
	}
	return ""
}

// add adds a function to a list. Its name is at this place of names. It says whether there was
// room for it: a file can have many places that look like a table, and all of them take time.
func (f *File) add(list *[]function, addr, size uint64, names []byte, at uint64) bool {
	name := textAt(names, at, maxLongName)
	f.names -= max(len(name), maxNames/maxFunctions)
	if f.names < 0 {
		f.refused = true
		return false
	}
	if len(name) > 0 {
		*list = append(*list, function{addr, size, shortName(string(name))})
	}
	return true
}
