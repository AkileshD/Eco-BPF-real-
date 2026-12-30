package symbol

import (
	"bytes"
	"debug/elf"
	"debug/gosym"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
)

// ErrNoSymbols means a binary has neither an ELF symbol table nor a Go pclntab.
var ErrNoSymbols = errors.New("no symbols (no .symtab, .dynsym or .gopclntab)")

// Binary is the symbol data of one ELF file, loaded once and then read-only.
//
// Go binaries are resolved through .gopclntab, which is kept even by `go build -ldflags=-s`.
// Other binaries (C, Rust) use .symtab, then .dynsym. A Go binary with cgo uses both:
// pclntab for Go code, the ELF symbols for the C parts. Distributions strip .symtab from
// their programs and ship it in a separate debug file (S29).
type Binary struct {
	loads  []segment // PT_LOAD segments, used to turn file offsets into addresses
	golang table     // the functions in the pclntab
	elf    table     // the functions that only the ELF symbols have
}

// segment is one PT_LOAD program header.
type segment struct{ off, filesz, vaddr uint64 }

// openFile is an open ELF file.
type openFile interface {
	io.ReaderAt
	io.Closer
}

// LoadBinary reads the symbol data of an ELF file. If the file is stripped, debugFile is
// asked for the debug file of its build ID (nil: there are none). Nothing is kept open:
// the returned Binary holds copies of what it needs.
func LoadBinary(r io.ReaderAt, debugFile func(buildID string) (openFile, error)) (*Binary, error) {
	f, err := elf.NewFile(r)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	b := &Binary{}
	for _, p := range f.Progs {
		if p.Type == elf.PT_LOAD {
			b.loads = append(b.loads, segment{off: p.Off, filesz: p.Filesz, vaddr: p.Vaddr})
		}
	}

	// Either table may be missing (stripped binaries); that is not an error by itself.
	all, err := f.Symbols()
	if err != nil {
		all = separateSymbols(f, debugFile)
	}
	if s, err := f.DynamicSymbols(); err == nil {
		all = append(s, all...) // first, so that write is called write, not __GI___write
	}
	syms := functionSymbols(all)

	if tab, err := goTable(f); err == nil {
		b.golang = newTable(goFunctions(tab))
		syms = slices.DeleteFunc(syms, func(s function) bool { return b.golang.find(s.addr) >= 0 })
	}
	b.elf = newTable(syms)
	if len(b.elf.addr) == 0 && len(b.golang.addr) == 0 {
		return nil, ErrNoSymbols
	}
	return b, nil
}

// goFunctions lists the functions of a Go symbol table. gosym's own table also holds the
// whole pclntab with its line numbers, so it isn't kept.
func goFunctions(tab *gosym.Table) []function {
	out := make([]function, len(tab.Funcs))
	for i, f := range tab.Funcs {
		out[i] = function{f.Entry, f.End - f.Entry, withoutTypes(f.Name)}
	}
	return out
}

// withoutTypes writes [...] for the types that a generic function was made for, as Go's own
// stack traces do. Go lists them in full: a struct with all its fields and their tags, for
// example. So the name would change with every new field.
func withoutTypes(name string) string {
	if !strings.Contains(name, "[") {
		return name
	}
	var b strings.Builder
	depth := 0
	for _, r := range name {
		switch {
		case r == '[':
			if depth == 0 {
				b.WriteString("[...]")
			}
			depth++
		case r == ']':
			depth--
		case depth == 0:
			b.WriteRune(r)
		}
	}
	if depth != 0 { // a bracket in a field's tag: the types end at the last one
		return name[:strings.IndexByte(name, '[')] + "[...]" + name[strings.LastIndexByte(name, ']')+1:]
	}
	return b.String()
}

// separateSymbols reads the symbol table of a stripped file from its debug file. The
// addresses in there are the stripped file's own. Only this table is read, not the far
// larger DWARF data next to it, so code that the compiler inlined counts for the function
// it was inlined into.
func separateSymbols(f *elf.File, debugFile func(buildID string) (openFile, error)) []elf.Symbol {
	id := buildID(f)
	if id == "" || debugFile == nil {
		return nil
	}
	r, err := debugFile(id)
	if err != nil {
		return nil
	}
	defer r.Close()
	d, err := elf.NewFile(r)
	if err != nil || buildID(d) != id { // the table of another build gives wrong names
		return nil
	}
	syms, _ := d.Symbols()
	return syms
}

// buildID returns the hash the linker gave this build, in hex, or "". It is an ELF note:
// the sizes of name and hash, a type, the name "GNU", the hash.
func buildID(f *elf.File) string {
	s := f.Section(".note.gnu.build-id")
	if s == nil {
		return ""
	}
	note, err := s.Data()
	if err != nil || len(note) < 16 || string(note[12:16]) != "GNU\x00" {
		return ""
	}
	id := note[16:]
	if size := f.ByteOrder.Uint32(note[4:]); uint64(size) <= uint64(len(id)) {
		return hex.EncodeToString(id[:size])
	}
	return ""
}

var errNoPclntab = errors.New("no Go pclntab")

// pclntabFinders are the ways to find the Go pclntab bytes, tried in order:
//  1. by section name: ".gopclntab", or ".data.rel.ro.gopclntab" in PIE builds of Go ≤ 1.25;
//  2. by the runtime.pclntab / runtime.epclntab symbols (needs .symtab);
//  3. by scanning read-only data sections for the pclntab header (stripped binaries
//     whose section names are gone too).
var pclntabFinders = []func(*elf.File) []pclntab{pclntabBySection, pclntabBySymbols, pclntabByScan}

// pclntab is Go's function table as it lies in the file, and its ELF address.
type pclntab struct {
	addr uint64
	data []byte
}

// goTable builds the Go symbol table.
func goTable(f *elf.File) (*gosym.Table, error) {
	text := f.Section(".text")
	if text == nil {
		return nil, errNoPclntab
	}
	for _, find := range pclntabFinders {
		for _, p := range find(f) {
			if tab, err := newGoTable(p.data, goCodeStart(f, p.addr, text), text); err == nil {
				return tab, nil
			}
		}
	}
	return nil, errNoPclntab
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
func goCodeStart(f *elf.File, pclntab uint64, text *elf.Section) uint64 {
	var modules []uint64
	eachPointer(f, func(at, to uint64) {
		if to == pclntab {
			modules = append(modules, at)
		}
	})
	start := text.Addr
	eachPointer(f, func(at, to uint64) {
		if slices.Contains(modules, at-moduleText) && to > text.Addr && to < text.Addr+text.Size {
			start = to
		}
	})
	return start
}

// eachPointer calls fn for every pointer stored in the file's data (at address at,
// pointing to to): the words of the writable sections, then the relative relocations. In
// a position-independent file an external linker may leave the words zero and list their
// values as relocations, which the loader fills in at start.
func eachPointer(f *elf.File, fn func(at, to uint64)) {
	for _, s := range f.Sections {
		if s.Type != elf.SHT_PROGBITS || s.Flags&elf.SHF_WRITE == 0 {
			continue
		}
		data, err := s.Data()
		if err != nil {
			continue
		}
		for i := 0; i+8 <= len(data); i += 8 {
			if to := f.ByteOrder.Uint64(data[i:]); to != 0 {
				fn(s.Addr+uint64(i), to)
			}
		}
	}
	for _, s := range f.Sections {
		if s.Type != elf.SHT_RELA || f.Machine != elf.EM_X86_64 {
			continue
		}
		data, err := s.Data()
		if err != nil {
			continue
		}
		for ; len(data) >= 24; data = data[24:] { // Elf64_Rela: offset, info, addend
			if elf.R_X86_64(elf.R_TYPE64(f.ByteOrder.Uint64(data[8:]))) == elf.R_X86_64_RELATIVE {
				fn(f.ByteOrder.Uint64(data), f.ByteOrder.Uint64(data[16:]))
			}
		}
	}
}

// newGoTable parses pclntab bytes whose function addresses count from start, and checks
// that the result is plausible: at least one function, and every function entry inside
// .text. gosym can panic on bytes that only look like a pclntab, so a panic is turned
// into an error.
func newGoTable(data []byte, start uint64, text *elf.Section) (tab *gosym.Table, err error) {
	defer func() {
		if recover() != nil {
			tab, err = nil, errNoPclntab
		}
	}()
	// Since Go 1.3 the Go symbol table lives inside pclntab, so the symtab argument is nil.
	tab, err = gosym.NewTable(nil, gosym.NewLineTable(data, start))
	if err != nil {
		return nil, err
	}
	if len(tab.Funcs) == 0 {
		return nil, errNoPclntab
	}
	end := text.Addr + text.Size
	for _, fn := range []gosym.Func{tab.Funcs[0], tab.Funcs[len(tab.Funcs)-1]} {
		if fn.Entry < text.Addr || fn.Entry >= end {
			return nil, errNoPclntab
		}
	}
	return tab, nil
}

func pclntabBySection(f *elf.File) []pclntab {
	var out []pclntab
	for _, name := range []string{".gopclntab", ".data.rel.ro.gopclntab"} {
		if s := f.Section(name); s != nil {
			if data, err := s.Data(); err == nil {
				out = append(out, pclntab{s.Addr, data})
			}
		}
	}
	return out
}

func pclntabBySymbols(f *elf.File) []pclntab {
	syms, err := f.Symbols()
	if err != nil {
		return nil
	}
	var start, end uint64
	for _, s := range syms {
		switch s.Name {
		case "runtime.pclntab":
			start = s.Value
		case "runtime.epclntab":
			end = s.Value
		}
	}
	if start == 0 || end <= start {
		return nil
	}
	for _, s := range f.Sections {
		if s.Type == elf.SHT_NOBITS || start < s.Addr || start >= s.Addr+s.Size {
			continue
		}
		data, err := s.Data()
		if err != nil {
			return nil
		}
		lo, hi := start-s.Addr, min(end-s.Addr, uint64(len(data)))
		return []pclntab{{start, data[lo:hi]}}
	}
	return nil
}

func pclntabByScan(f *elf.File) []pclntab {
	var out []pclntab
	for _, s := range f.Sections {
		if s.Type != elf.SHT_PROGBITS || s.Flags&elf.SHF_ALLOC == 0 || s.Flags&elf.SHF_EXECINSTR != 0 {
			continue
		}
		if data, err := s.Data(); err == nil {
			for _, c := range pclntabCandidates(data, f.ByteOrder) {
				out = append(out, pclntab{s.Addr + uint64(len(data)-len(c)), c})
			}
		}
	}
	return out
}

// pclntabMagics are the first 4 bytes of a pclntab, by Go version.
var pclntabMagics = []uint32{
	0xfffffff1, // Go 1.20+
	0xfffffff0, // Go 1.18–1.19
	0xfffffffa, // Go 1.16–1.17
	0xfffffffb, // Go 1.2–1.15
}

// pclntabCandidates returns every slice of data, from a 4-byte-aligned offset to the
// end, that starts with a pclntab header: magic, two zero pad bytes, instruction size
// quantum 1, 2 or 4, pointer size 4 or 8. goTable then tries to parse each one.
func pclntabCandidates(data []byte, order binary.ByteOrder) [][]byte {
	var out [][]byte
	for _, magic := range pclntabMagics {
		var m [4]byte
		order.PutUint32(m[:], magic)
		for off := 0; ; {
			i := bytes.Index(data[off:], m[:])
			if i < 0 {
				break
			}
			at := off + i
			off = at + 1
			if at%4 != 0 || len(data)-at < 8 {
				continue
			}
			if plausibleHeader(data[at:], magic, order) {
				out = append(out, data[at:])
			}
		}
	}
	return out
}

// plausibleHeader checks a pclntab header against the bytes that follow it, before
// gosym reads it: gosym sizes its tables from the header, so a random match with a
// huge function count would make it allocate gigabytes.
//
// Layout (runtime.pcHeader): magic u32, pad u8, pad u8, quantum u8, ptrsize u8, then
// pointer-sized words: nfunc, and for Go 1.16+ nfiles, [textStart, Go 1.18+], and five
// offsets into the table.
func plausibleHeader(d []byte, magic uint32, order binary.ByteOrder) bool {
	if len(d) < 8 || d[4] != 0 || d[5] != 0 {
		return false
	}
	quantum, ptr := d[6], d[7]
	if (quantum != 1 && quantum != 2 && quantum != 4) || (ptr != 4 && ptr != 8) {
		return false
	}
	words := 1 // Go 1.2: nfunc only
	switch magic {
	case 0xfffffff1, 0xfffffff0:
		words = 8
	case 0xfffffffa:
		words = 7
	}
	if len(d) < 8+words*int(ptr) {
		return false
	}
	word := func(i int) uint64 {
		b := d[8+i*int(ptr):]
		if ptr == 4 {
			return uint64(order.Uint32(b))
		}
		return order.Uint64(b)
	}
	size := uint64(len(d))
	// Every function has a functab entry of at least 8 bytes.
	if n := word(0); n == 0 || n > size/8 {
		return false
	}
	for i := 1; i < words; i++ {
		if magic != 0xfffffffa && i == 2 {
			continue // textStart is an address, not an offset
		}
		if word(i) > size {
			return false
		}
	}
	return true
}

// stt_GNU_IFUNC is an indirect function (glibc uses it for memcpy, strlen, ...).
const sttGNUIFunc = 10

// functionSymbols keeps defined function symbols, sorted by address. When two symbols
// share an address the first one wins, except that one with a known size beats one without.
// One without a size is taken to run up to the next symbol.
func functionSymbols(in []elf.Symbol) []function {
	var out []function
	for _, s := range in {
		t := elf.ST_TYPE(s.Info)
		if (t != elf.STT_FUNC && t != sttGNUIFunc) || s.Section == elf.SHN_UNDEF || s.Value == 0 || s.Name == "" {
			continue
		}
		out = append(out, function{addr: s.Value, size: s.Size, name: s.Name})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].addr < out[j].addr })

	dedup := out[:0]
	for _, s := range out {
		if n := len(dedup); n > 0 && dedup[n-1].addr == s.addr {
			if dedup[n-1].size == 0 && s.size > 0 {
				dedup[n-1] = s
			}
			continue
		}
		dedup = append(dedup, s)
	}
	for i := range dedup {
		if dedup[i].size == 0 && i+1 < len(dedup) {
			dedup[i].size = dedup[i+1].addr - dedup[i].addr
		}
	}
	return dedup
}

// Vaddr converts a file offset to the ELF virtual address it is loaded at. Together with
// Mapping.FileOffset this removes the load bias of PIE binaries and shared libraries:
// runtime addr → file offset (via the mapping) → ELF vaddr (via PT_LOAD).
func (b *Binary) Vaddr(off uint64) (uint64, bool) {
	for _, s := range b.loads {
		if off >= s.off && off < s.off+s.filesz {
			return off - s.off + s.vaddr, true
		}
	}
	return 0, false
}

// Code returns where the machine code of a Go function is in the file.
func (b *Binary) Code(name string) (off, size uint64, ok bool) {
	t := &b.golang
	for i, addr := range t.addr {
		if t.names[t.name[i]:t.name[i+1]] != name {
			continue
		}
		for _, s := range b.loads {
			if addr >= s.vaddr && addr < s.vaddr+s.filesz {
				return addr - s.vaddr + s.off, uint64(t.size[i]), true
			}
		}
	}
	return 0, 0, false
}

// Func returns the name of the function that contains the ELF virtual address vaddr.
func (b *Binary) Func(vaddr uint64) (string, bool) {
	if name, ok := b.golang.lookup(vaddr); ok {
		return name, true
	}
	return b.elf.lookup(vaddr)
}

// String is a short summary, for debugging.
func (b *Binary) String() string {
	return fmt.Sprintf("binary{segments:%d elf:%d go:%d}", len(b.loads), len(b.elf.addr), len(b.golang.addr))
}
