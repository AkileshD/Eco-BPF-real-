package symbol

import (
	"bytes"
	"debug/elf"
	"debug/gosym"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
)

// ErrNoSymbols means a binary has neither an ELF symbol table nor a Go pclntab.
var ErrNoSymbols = errors.New("no symbols (no .symtab, .dynsym or .gopclntab)")

// Binary is the symbol data of one ELF file, loaded once and then read-only.
//
// Go binaries are resolved through .gopclntab, which is kept even by `go build -ldflags=-s`.
// Other binaries (C, Rust) use .symtab, then .dynsym. A Go binary with cgo uses both:
// pclntab for Go code, the ELF symbols for the C parts.
type Binary struct {
	loads []segment   // PT_LOAD segments, used to turn file offsets into addresses
	syms  []elfSymbol // function symbols sorted by address, no duplicate addresses
	gotab *gosym.Table
}

// segment is one PT_LOAD program header.
type segment struct{ off, filesz, vaddr uint64 }

// elfSymbol is one function symbol. size 0 means unknown (common for assembly).
type elfSymbol struct {
	addr, size uint64
	name       string
}

// LoadBinary reads the symbol data of an ELF file. Nothing is kept open: the returned
// Binary holds copies of what it needs.
func LoadBinary(r io.ReaderAt) (*Binary, error) {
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
	var all []elf.Symbol
	if s, err := f.Symbols(); err == nil {
		all = append(all, s...)
	}
	if s, err := f.DynamicSymbols(); err == nil {
		all = append(all, s...)
	}
	b.syms = functionSymbols(all)

	if tab, err := goTable(f); err == nil {
		b.gotab = tab
	}
	if len(b.syms) == 0 && b.gotab == nil {
		return nil, ErrNoSymbols
	}
	return b, nil
}

var errNoPclntab = errors.New("no Go pclntab")

// pclntabFinders are the ways to find the Go pclntab bytes, tried in order:
//  1. by section name: ".gopclntab", or ".data.rel.ro.gopclntab" in PIE builds of Go ≤ 1.25;
//  2. by the runtime.pclntab / runtime.epclntab symbols (needs .symtab);
//  3. by scanning read-only data sections for the pclntab header (stripped binaries
//     whose section names are gone too).
var pclntabFinders = []func(*elf.File) [][]byte{pclntabBySection, pclntabBySymbols, pclntabByScan}

// goTable builds the Go symbol table. The pclntab stores function addresses relative to
// the start of .text, which is passed in as the base.
func goTable(f *elf.File) (*gosym.Table, error) {
	text := f.Section(".text")
	if text == nil {
		return nil, errNoPclntab
	}
	for _, find := range pclntabFinders {
		for _, data := range find(f) {
			if tab, err := newGoTable(data, text); err == nil {
				return tab, nil
			}
		}
	}
	return nil, errNoPclntab
}

// newGoTable parses pclntab bytes and checks that the result is plausible: at least one
// function, and every function entry inside .text. gosym can panic on bytes that only
// look like a pclntab, so a panic is turned into an error.
func newGoTable(data []byte, text *elf.Section) (tab *gosym.Table, err error) {
	defer func() {
		if recover() != nil {
			tab, err = nil, errNoPclntab
		}
	}()
	// Since Go 1.3 the Go symbol table lives inside pclntab, so the symtab argument is nil.
	tab, err = gosym.NewTable(nil, gosym.NewLineTable(data, text.Addr))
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

func pclntabBySection(f *elf.File) [][]byte {
	var out [][]byte
	for _, name := range []string{".gopclntab", ".data.rel.ro.gopclntab"} {
		if s := f.Section(name); s != nil {
			if data, err := s.Data(); err == nil {
				out = append(out, data)
			}
		}
	}
	return out
}

func pclntabBySymbols(f *elf.File) [][]byte {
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
		return [][]byte{data[lo:hi]}
	}
	return nil
}

func pclntabByScan(f *elf.File) [][]byte {
	var out [][]byte
	for _, s := range f.Sections {
		if s.Type != elf.SHT_PROGBITS || s.Flags&elf.SHF_ALLOC == 0 || s.Flags&elf.SHF_EXECINSTR != 0 {
			continue
		}
		if data, err := s.Data(); err == nil {
			out = append(out, pclntabCandidates(data, f.ByteOrder)...)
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
// share an address the first one wins, so .symtab names beat .dynsym names, except that
// a symbol with a known size beats one without.
func functionSymbols(in []elf.Symbol) []elfSymbol {
	var out []elfSymbol
	for _, s := range in {
		t := elf.ST_TYPE(s.Info)
		if (t != elf.STT_FUNC && t != sttGNUIFunc) || s.Section == elf.SHN_UNDEF || s.Value == 0 || s.Name == "" {
			continue
		}
		out = append(out, elfSymbol{addr: s.Value, size: s.Size, name: s.Name})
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

// Func returns the name of the function that contains the ELF virtual address vaddr.
func (b *Binary) Func(vaddr uint64) (string, bool) {
	if b.gotab != nil {
		if fn := b.gotab.PCToFunc(vaddr); fn != nil {
			return fn.Name, true
		}
	}
	return lookupSymbol(b.syms, vaddr)
}

// lookupSymbol finds the last symbol starting at or before vaddr. A symbol with a size
// must contain vaddr. A symbol without a size is taken to run up to the next symbol.
func lookupSymbol(syms []elfSymbol, vaddr uint64) (string, bool) {
	i := sort.Search(len(syms), func(i int) bool { return syms[i].addr > vaddr }) - 1
	if i < 0 {
		return "", false
	}
	s := syms[i]
	if s.size > 0 && vaddr >= s.addr+s.size {
		return "", false
	}
	return s.name, true
}

// String is a short summary, for debugging.
func (b *Binary) String() string {
	return fmt.Sprintf("binary{segments:%d elf-syms:%d go:%t}", len(b.loads), len(b.syms), b.gotab != nil)
}
