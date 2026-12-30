package symbol

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"slices"
)

// Every Go program has a table of its functions, the pclntab, also when `go build -ldflags=-s`
// has left out all other names: the runtime needs it for stack traces. This file finds the table
// and reads it.

// pclntab is Go's function table as it lies in the file, and its ELF address.
type pclntab struct {
	addr uint64
	data []byte
}

// pclntabFinders are the ways to find the Go pclntab bytes, tried in order:
//  1. by section name: ".gopclntab", or ".data.rel.ro.gopclntab" in PIE builds of Go ≤ 1.25;
//  2. by the runtime.pclntab / runtime.epclntab symbols (needs .symtab);
//  3. by scanning the data sections for the pclntab header. An external linker (cgo) puts the
//     table of a PIE build into .data.rel.ro, and stripping takes the symbols away.
var pclntabFinders = []func(*File) []pclntab{pclntabBySection, pclntabBySymbols, pclntabByScan}

// goFunctions lists the functions in the Go function table, sorted by address. It returns nil
// if there is no such table.
func (f *File) goFunctions() []function {
	text := f.section(".text")
	if text == nil {
		return nil
	}
	for _, find := range pclntabFinders {
		for _, p := range find(f) {
			if out := p.functions(f, text); out != nil {
				return out
			}
		}
	}
	return nil
}

// pclntabHeader says where things are in a table, in bytes from its start.
type pclntabHeader struct {
	functions uint64 // how many there are
	entries   uint64 // two numbers for each: its address, and where there is more about it
	width     uint64 // of these numbers, in bytes
	infos     uint64 // that place counts from here; it has the address again, then where the name is
	names     uint64 // and that counts from here
	relative  bool   // the addresses count from the start of the Go code
}

// The first 4 bytes of a table say which Go version made it.
const (
	magicGo120 = 0xfffffff1
	magicGo118 = 0xfffffff0
	magicGo116 = 0xfffffffa
	magicGo12  = 0xfffffffb
)

// pclntabHeaderOf reads the start of a table. ok is false if these bytes can't be one, or if the
// entries would not fit into them.
//
// Layout (runtime.pcHeader): magic, two zero bytes, the size of the shortest instruction, the
// size of a pointer, and then numbers of that size: how many functions, and since Go 1.16 how
// many files, since 1.18 the start of the code, and the places of five parts: names, units,
// files, line numbers, functions. Before Go 1.16 the entries follow at once.
func pclntabHeaderOf(d []byte, order binary.ByteOrder) (h pclntabHeader, ok bool) {
	if len(d) < 8 || d[4] != 0 || d[5] != 0 || (d[6] != 1 && d[6] != 2 && d[6] != 4) || (d[7] != 4 && d[7] != 8) {
		return h, false
	}
	pointer := uint64(d[7])
	word := func(i uint64) uint64 {
		at := 8 + i*pointer
		if at+pointer > uint64(len(d)) {
			return uint64(len(d)) // behind the end, so nothing fits there
		}
		return number(d[at:], pointer, order)
	}
	switch order.Uint32(d) {
	case magicGo120, magicGo118:
		h = pclntabHeader{word(0), word(7), 4, word(7), word(3), true}
	case magicGo116:
		h = pclntabHeader{word(0), word(6), pointer, word(6), word(2), false}
	case magicGo12:
		h = pclntabHeader{word(0), 8 + pointer, pointer, 0, 0, false}
	default:
		return h, false
	}
	size := uint64(len(d))
	return h, h.names < size && h.entries < size && h.functions > 0 && h.functions <= maxFunctions &&
		(2*h.functions+1)*h.width <= size-h.entries // behind the last function, there is one more address
}

func number(b []byte, width uint64, order binary.ByteOrder) uint64 {
	if width == 8 {
		return order.Uint64(b)
	}
	return uint64(order.Uint32(b))
}

// functions reads the table. It returns nil if it is none after all: if it names a place that
// it does not have, or if its functions are not in the file's code.
func (p pclntab) functions(f *File, text *section) []function {
	h, ok := pclntabHeaderOf(p.data, f.order)
	if !ok {
		return nil
	}
	var start uint64
	if h.relative {
		start = goCodeStart(f, p.addr, text)
	}
	infos, names := p.data[h.infos:], p.data[h.names:]
	entry := func(i uint64) uint64 { return number(p.data[h.entries+i*h.width:], h.width, f.order) }
	var all []function
	for i := range h.functions {
		addr, info, next := entry(2*i), entry(2*i+1), entry(2*i+2)
		if next < addr || info > uint64(len(infos)) || info+h.width+4 > uint64(len(infos)) {
			return nil
		}
		if !f.add(&all, start+addr, next-addr, names, uint64(f.order.Uint32(infos[info+h.width:]))) {
			return nil
		}
	}
	if len(all) == 0 || all[0].addr < text.addr || all[len(all)-1].addr >= text.addr+text.size {
		return nil
	}
	return all
}

// moduleText is where runtime.moduledata holds the start of the Go code: word 22 (Go
// 1.16 to 1.27; words are 8 bytes, EcoBPF runs on 64-bit CPUs only).
const moduleText = 22 * 8

// goCodeStart returns the address the pclntab counts function addresses from: the start
// of the Go code. Go's own linker puts it at the start of .text. An external linker (cgo
// programs, most distribution packages) puts C start-up code first, and counting from
// .text would then give every function the name of a neighbour. The runtime needs the
// true value too: runtime.moduledata, which starts with a pointer to the pclntab, holds
// it. If that struct can't be found, .text is the best guess.
func goCodeStart(f *File, pclntab uint64, text *section) uint64 {
	var modules []uint64
	eachPointer(f, func(at, to uint64) {
		if to == pclntab && len(modules) < 16 { // it is one, or two
			modules = append(modules, at)
		}
	})
	start := text.addr
	eachPointer(f, func(at, to uint64) {
		if to > text.addr && to < text.addr+text.size && slices.Contains(modules, at-moduleText) {
			start = to
		}
	})
	return start
}

// eachPointer calls fn for every pointer stored in the file's data (at address at,
// pointing to to): the words of the writable sections, then the relative relocations. In
// a position-independent file an external linker may leave the words zero and list their
// values as relocations, which the loader fills in at start.
func eachPointer(f *File, fn func(at, to uint64)) {
	for i := range f.sections {
		s := &f.sections[i]
		if s.kind != elf.SHT_PROGBITS || s.flags&elf.SHF_WRITE == 0 {
			continue
		}
		data := f.data(s)
		for i := 0; i+8 <= len(data); i += 8 {
			if to := f.order.Uint64(data[i:]); to != 0 {
				fn(s.addr+uint64(i), to)
			}
		}
	}
	for i := range f.sections {
		s := &f.sections[i]
		if s.kind != elf.SHT_RELA || f.machine != elf.EM_X86_64 {
			continue
		}
		for data := f.data(s); len(data) >= 24; data = data[24:] { // Elf64_Rela: offset, info, addend
			if elf.R_X86_64(elf.R_TYPE64(f.order.Uint64(data[8:]))) == elf.R_X86_64_RELATIVE {
				fn(f.order.Uint64(data), f.order.Uint64(data[16:]))
			}
		}
	}
}

func pclntabBySection(f *File) []pclntab {
	var out []pclntab
	for _, name := range []string{".gopclntab", ".data.rel.ro.gopclntab"} {
		if s := f.section(name); s != nil {
			out = append(out, pclntab{s.addr, f.data(s)})
		}
	}
	return out
}

func pclntabBySymbols(f *File) []pclntab {
	start, ok := f.Address("runtime.pclntab")
	end, _ := f.Address("runtime.epclntab")
	if !ok || end <= start {
		return nil
	}
	for i := range f.sections {
		s := &f.sections[i]
		if start < s.addr || start-s.addr >= s.size {
			continue
		}
		if data := f.data(s); start-s.addr < uint64(len(data)) {
			return []pclntab{{start, data[start-s.addr : min(end-s.addr, uint64(len(data)))]}}
		}
	}
	return nil
}

func pclntabByScan(f *File) []pclntab {
	if f.section(".go.buildinfo") == nil {
		return nil // every Go program has this, and no other one is worth the search
	}
	var out []pclntab
	for i := range f.sections {
		s := &f.sections[i]
		if s.kind != elf.SHT_PROGBITS || s.flags&elf.SHF_ALLOC == 0 || s.flags&elf.SHF_EXECINSTR != 0 {
			continue
		}
		if s.size > maxRead/4 {
			continue // files that were built into a program can be that large, a table is not
		}
		data := f.data(s)
		for _, c := range pclntabCandidates(data, f.order, maxTries-len(out)) {
			out = append(out, pclntab{s.addr + uint64(len(data)-len(c)), c})
		}
	}
	return out
}

// maxTries is how many places in a file are tried that look like the start of a table.
const maxTries = 8

// pclntabCandidates returns the slices of data, from a 4-byte-aligned offset to the end, that
// start like a pclntab, at most this many.
func pclntabCandidates(data []byte, order binary.ByteOrder, most int) [][]byte {
	var out [][]byte
	for _, magic := range []uint32{magicGo120, magicGo118, magicGo116, magicGo12} {
		var m [4]byte
		order.PutUint32(m[:], magic)
		for off := 0; len(out) < most; {
			i := bytes.Index(data[off:], m[:])
			if i < 0 {
				break
			}
			at := off + i
			off = at + 1
			if at%4 != 0 {
				continue
			}
			if _, ok := pclntabHeaderOf(data[at:], order); ok {
				out = append(out, data[at:])
			}
		}
	}
	return out
}
