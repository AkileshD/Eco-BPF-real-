package symbol

import (
	"math"
	"sort"
	"strings"
)

// table is a list of functions in the order of their addresses, packed to need little
// memory: a server runs programs with 100,000 functions and more (Kubernetes is one),
// and a Go string and a struct for each of them would need ten times as much.
type table struct {
	addr  []uint64
	size  []uint32 // 0 means unknown (common for assembly): it runs up to the next function
	name  []uint32 // where its name starts in names; it ends where the next one starts
	names string
}

// function is one entry of a table.
type function struct {
	addr, size uint64
	name       string
}

// newTable packs functions that are sorted by address.
func newTable(sorted []function) table {
	t := table{
		addr: make([]uint64, len(sorted)),
		size: make([]uint32, len(sorted)),
		name: make([]uint32, len(sorted)+1),
	}
	length := 0
	for i, f := range sorted {
		t.addr[i], t.size[i] = f.addr, uint32(min(f.size, math.MaxUint32))
		length += len(f.name)
		t.name[i+1] = uint32(length)
	}
	var names strings.Builder
	names.Grow(length)
	for _, f := range sorted {
		names.WriteString(f.name)
	}
	t.names = names.String()
	return t
}

func (t *table) bytes() int { return 16*len(t.addr) + len(t.names) }

// find returns the place of the function that contains addr, or -1. In a few programs a small
// function is inside of a larger one, which goes on behind it.
func (t *table) find(addr uint64) int {
	i := sort.Search(len(t.addr), func(i int) bool { return t.addr[i] > addr }) - 1
	if i >= 0 && t.size[i] == 0 {
		return i
	}
	for first := i - 3; i >= 0 && i >= first; i-- {
		if addr < t.addr[i]+uint64(t.size[i]) {
			return i
		}
	}
	return -1
}

// lookup returns the name of the function that contains addr.
func (t *table) lookup(addr uint64) (string, bool) {
	if i := t.find(addr); i >= 0 {
		return t.names[t.name[i]:t.name[i+1]], true
	}
	return "", false
}
