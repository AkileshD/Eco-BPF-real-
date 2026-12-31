package symbol

import (
	"cmp"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// ErrNoSymbols means a binary has neither an ELF symbol table nor a Go pclntab.
var ErrNoSymbols = errors.New("no symbols (no .symtab, .dynsym or .gopclntab)")

// Binary is the symbol data of one ELF file, loaded once and then read-only.
//
// Go binaries are resolved through .gopclntab, which is kept even by `go build -ldflags=-s`.
// Other binaries (C, Rust) use .symtab, then .dynsym. A Go binary with cgo uses both:
// pclntab for Go code, the ELF symbols for the C parts. Distributions strip .symtab from
// their programs and ship it in a separate debug file (S29). Without that, .eh_frame still says
// where each function is, but not its name.
type Binary struct {
	loads  []segment // PT_LOAD segments, used to turn file offsets into addresses
	golang table     // the functions in the pclntab
	elf    table     // all others, also those without a name
}

// openFile is an open ELF file.
type openFile interface {
	io.ReaderAt
	io.Closer
}

// LoadBinary reads the symbol data of an ELF file. If the file is stripped, debugFile is
// asked for the debug file of its build ID (nil: there are none). Nothing is kept open:
// the returned Binary holds copies of what it needs.
func LoadBinary(r io.ReaderAt, debugFile func(buildID string) (openFile, error)) (*Binary, error) {
	f, err := NewFile(r)
	if err != nil {
		return nil, err
	}
	return f.binary(debugFile)
}

// Binary reads the names of the functions that the file itself has.
func (f *File) Binary() (*Binary, error) { return f.binary(nil) }

func (f *File) binary(debugFile func(buildID string) (openFile, error)) (*Binary, error) {
	b := &Binary{}
	for _, s := range f.segments {
		if s.kind == elf.PT_LOAD {
			b.loads = append(b.loads, s)
		}
	}

	// Any of the tables can be missing.
	dynamic, static := f.functions(elf.SHT_DYNSYM), f.functions(elf.SHT_SYMTAB)
	if len(static) == 0 && debugFile != nil {
		static = separateFunctions(f.buildID(), debugFile)
	}
	fromELF := append(append(dynamic, static...), f.stubs()...)
	if len(static) == 0 {
		fromELF = append(fromELF, f.nameless()...)
	}
	fromELF = sorted(fromELF)
	b.golang = newTable(f.goFunctions())
	b.elf = newTable(slices.DeleteFunc(fromELF, func(s function) bool { return b.golang.find(s.addr) >= 0 }))
	if f.refused { // with a part of the file missing, names could be wrong
		return nil, errTooLarge
	}
	if len(b.elf.addr) == 0 && len(b.golang.addr) == 0 {
		return nil, ErrNoSymbols
	}
	return b, nil
}

// separateFunctions reads the symbol table of a stripped file from its debug file. The
// addresses in there are the stripped file's own. Only this table is read, not the far
// larger DWARF data next to it, so code that the compiler inlined counts for the function
// it was inlined into.
func separateFunctions(buildID string, debugFile func(buildID string) (openFile, error)) []function {
	if buildID == "" {
		return nil
	}
	r, err := debugFile(buildID)
	if err != nil {
		return nil
	}
	defer r.Close()
	d, err := NewFile(r)
	if err != nil || d.buildID() != buildID { // the table of another build gives wrong names
		return nil
	}
	return d.functions(elf.SHT_SYMTAB)
}

// buildNumber is what clang and Rust add to some names. It is another one in each build.
var buildNumber = regexp.MustCompile(`\.llvm\.\d{9,}`)

// shortName makes the name of a function fit to be shown and kept.
func shortName(name string) string {
	if strings.Contains(name, ".llvm.") {
		name = buildNumber.ReplaceAllString(name, "")
	}
	if s, ok := readable(name); ok {
		name = s
	} else {
		name = withoutTypes(name)
	}
	if name = Printable(name); len(name) > maxName {
		name = strings.ToValidUTF8(name[:maxName], "") + "..."
	}
	return name
}

// withoutTypes writes [...] for the types that a generic function was made for, as Go's own
// stack traces do. Go lists them in full: a struct with all its fields and their tags, for
// example. So the name would change with every new field.
func withoutTypes(name string) string {
	if !strings.Contains(name, "[") || !strings.Contains(name, "]") {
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

// stt_GNU_IFUNC is an indirect function (glibc uses it for memcpy, strlen, ...).
const sttGNUIFunc = 10

// functions lists the functions in one of the file's two symbol tables, nil if there are too many.
func (f *File) functions(kind elf.SectionType) []function {
	var all []function
	for e := range f.symbols(kind) {
		if (e.kind != elf.STT_FUNC && e.kind != sttGNUIFunc) || !e.defined || e.addr == 0 {
			continue
		}
		if !f.add(&all, e.addr, e.size, e.names, e.name) {
			return nil
		}
	}
	return all
}

// sorted sorts functions by address. When two share an address, one with a known size beats one
// without, and then the plainer name wins. One without a size is taken to run up to the next one.
// One without a name counts only where nothing else is known.
func sorted(all []function) []function {
	slices.SortStableFunc(all, func(a, b function) int { return cmp.Compare(a.addr, b.addr) })
	out := all[:0]
	for _, s := range all {
		if n := len(out); n > 0 {
			last := &out[n-1]
			if last.addr == s.addr {
				if last.size == 0 && s.size > 0 {
					s.name = cmp.Or(s.name, last.name)
					*last = s
				} else if (last.size == 0) == (s.size == 0) && plainer(s.name, last.name) {
					last.name = s.name
				}
				continue
			}
			if s.name == "" && s.addr < last.addr+last.size { // a piece of the one before
				continue
			}
		}
		out = append(out, s)
	}
	for i := range out {
		if out[i].size == 0 && i+1 < len(out) {
			out[i].size = out[i+1].addr - out[i].addr
		}
	}
	return out
}

// plainer reports whether a says more to a person than b, if both are names of the same function:
// "free" is also called "__libc_free" and "cfree".
func plainer(a, b string) bool {
	hidden := func(name string) int { return len(name) - len(strings.TrimLeft(name, "_")) }
	return a != "" && (b == "" || cmp.Or(cmp.Compare(hidden(a), hidden(b)), cmp.Compare(len(a), len(b))) < 0)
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
	name, _ := b.elf.lookup(vaddr)
	return name, name != ""
}

// Start returns where the function begins that contains vaddr, or vaddr if nobody knows.
func (b *Binary) Start(vaddr uint64) uint64 {
	for _, t := range []*table{&b.golang, &b.elf} {
		if i := t.find(vaddr); i >= 0 {
			return t.addr[i]
		}
	}
	return vaddr
}

// bytes is how much memory the names need. nil needs none.
func (b *Binary) bytes() int {
	if b == nil {
		return 0
	}
	return b.golang.bytes() + b.elf.bytes()
}

// String is a short summary, for debugging.
func (b *Binary) String() string {
	return fmt.Sprintf("binary{segments:%d elf:%d go:%d}", len(b.loads), len(b.elf.addr), len(b.golang.addr))
}
