package symbol

import (
	"fmt"
	"sort"
)

// StaticSym is one function of a Static symbol table: [Addr, Addr+Size).
type StaticSym struct {
	Addr, Size   uint64
	Name, Module string
}

// Static is a Symbolizer over a fixed table, the same for every process. It is for
// mock mode (`ecobpf energy -mock-watts` on the Mac) and tests, not for real stacks.
type Static struct {
	syms []StaticSym // sorted by Addr
}

// NewStatic returns a Static over syms (copied and sorted by address).
func NewStatic(syms []StaticSym) *Static {
	s := &Static{syms: append([]StaticSym(nil), syms...)}
	sort.Slice(s.syms, func(i, j int) bool { return s.syms[i].Addr < s.syms[j].Addr })
	return s
}

// Resolve names the function whose range holds addr, or "[unknown] 0x..." otherwise.
func (s *Static) Resolve(_ uint32, addr uint64) (string, string, bool) {
	i := sort.Search(len(s.syms), func(i int) bool { return s.syms[i].Addr > addr }) - 1
	if i >= 0 && addr < s.syms[i].Addr+s.syms[i].Size {
		return s.syms[i].Name, s.syms[i].Module, true
	}
	return fmt.Sprintf("[unknown] 0x%x", addr), "", false
}

// Refresh does nothing: the table never changes.
func (s *Static) Refresh() {}
