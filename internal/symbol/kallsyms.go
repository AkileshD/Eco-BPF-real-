package symbol

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// ErrKallsymsRestricted means /proc/kallsyms showed only zero addresses. The kernel does
// that for readers without CAP_SYSLOG, or when kernel.kptr_restrict is 2.
var ErrKallsymsRestricted = errors.New("kallsyms addresses are hidden (run as root; check kernel.kptr_restrict)")

// KernelModule is the module name used for symbols of the core kernel image.
const KernelModule = "vmlinux"

// Kallsyms is the kernel's function symbol table, from /proc/kallsyms.
type Kallsyms struct {
	syms []kernelSymbol // sorted by address
}

type kernelSymbol struct {
	addr   uint64
	name   string
	module string
}

// ParseKallsyms reads /proc/kallsyms ("ffffffff81000000 T _stext [module]"). Only text
// symbols (types t, T, w, W) are kept. Lines that do not parse are skipped.
func ParseKallsyms(r io.Reader) (*Kallsyms, error) {
	k := &Kallsyms{}
	modules := map[string]string{} // interned module names (thousands of repeats)
	nonzero := false
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 3 || len(f[1]) != 1 || !strings.ContainsAny(f[1], "tTwW") {
			continue
		}
		addr, err := strconv.ParseUint(f[0], 16, 64)
		if err != nil {
			continue
		}
		if addr != 0 {
			nonzero = true
		}
		mod := KernelModule
		if len(f) >= 4 {
			mod = strings.Trim(f[3], "[]")
			if m, ok := modules[mod]; ok {
				mod = m
			} else {
				modules[mod] = mod
			}
		}
		k.syms = append(k.syms, kernelSymbol{addr: addr, name: f[2], module: mod})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(k.syms) > 0 && !nonzero {
		return nil, ErrKallsymsRestricted
	}
	sort.SliceStable(k.syms, func(i, j int) bool { return k.syms[i].addr < k.syms[j].addr })
	return k, nil
}

// Len is the number of text symbols.
func (k *Kallsyms) Len() int { return len(k.syms) }

// Lookup returns the kernel function containing addr and its module. kallsyms has no
// sizes, so a symbol is taken to run up to the next one. Addresses below the first
// symbol do not resolve.
func (k *Kallsyms) Lookup(addr uint64) (name, module string, ok bool) {
	i := sort.Search(len(k.syms), func(i int) bool { return k.syms[i].addr > addr }) - 1
	if i < 0 {
		return "", "", false
	}
	s := k.syms[i]
	return s.name, s.module, true
}

// String is a short summary, for debugging.
func (k *Kallsyms) String() string { return fmt.Sprintf("kallsyms{%d symbols}", len(k.syms)) }
