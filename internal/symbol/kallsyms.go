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
	table
	module  []uint16 // of each function: its number in modules
	modules []string
}

// ParseKallsyms reads /proc/kallsyms ("ffffffff81000000 T _stext [module]"). Only text
// symbols (types t, T, w, W) are kept. Lines that do not parse are skipped.
func ParseKallsyms(r io.Reader) (*Kallsyms, error) {
	type symbol struct {
		function
		module uint16
	}
	var syms []symbol
	k := &Kallsyms{}
	modules := map[string]uint16{} // number in k.modules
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
		}
		n, seen := modules[mod]
		if !seen {
			n = uint16(len(k.modules))
			modules[mod] = n
			k.modules = append(k.modules, mod)
		}
		syms = append(syms, symbol{function{addr: addr, name: f[2]}, n})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(syms) > 0 && !nonzero {
		return nil, ErrKallsymsRestricted
	}
	sort.SliceStable(syms, func(i, j int) bool { return syms[i].addr < syms[j].addr })
	functions := make([]function, len(syms))
	k.module = make([]uint16, len(syms))
	for i, s := range syms {
		functions[i], k.module[i] = s.function, s.module
	}
	k.table = newTable(functions)
	return k, nil
}

// Len is the number of text symbols.
func (k *Kallsyms) Len() int { return len(k.addr) }

// Lookup returns the kernel function containing addr and its module. kallsyms has no
// sizes, so a symbol is taken to run up to the next one. Addresses below the first
// symbol do not resolve.
func (k *Kallsyms) Lookup(addr uint64) (name, module string, ok bool) {
	name, ok = k.lookup(addr)
	if !ok {
		return "", "", false
	}
	return name, k.modules[k.module[k.find(addr)]], true
}

// String is a short summary, for debugging.
func (k *Kallsyms) String() string { return fmt.Sprintf("kallsyms{%d symbols}", k.Len()) }
