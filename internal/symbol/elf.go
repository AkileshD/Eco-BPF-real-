package symbol

import (
	"debug/elf"
	"debug/gosym"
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

// goTable builds the Go symbol table from .gopclntab. The pclntab stores function
// addresses relative to the start of .text, which is passed in as the base.
func goTable(f *elf.File) (*gosym.Table, error) {
	pcln, text := f.Section(".gopclntab"), f.Section(".text")
	if pcln == nil || text == nil {
		return nil, errors.New("no .gopclntab")
	}
	data, err := pcln.Data()
	if err != nil {
		return nil, err
	}
	// Since Go 1.3 the Go symbol table lives inside pclntab, so the symtab argument is nil.
	return gosym.NewTable(nil, gosym.NewLineTable(data, text.Addr))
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
