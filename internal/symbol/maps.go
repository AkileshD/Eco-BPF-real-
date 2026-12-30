package symbol

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"sort"
	"strconv"
	"strings"
)

// Mapping is one line of /proc/<pid>/maps.
type Mapping struct {
	Start, End uint64 // virtual address range [Start, End)
	Perms      string // e.g. "r-xp"
	Offset     uint64 // file offset that Start maps to
	Dev        string // device, "major:minor"
	Inode      uint64 // 0 for anonymous mappings
	Path       string // file path, a pseudo path like "[vdso]", or "" (anonymous)
}

// deletedSuffix is what the kernel appends to the path of a file that was removed or
// replaced after it was mapped (for example a binary rebuilt while it runs).
const deletedSuffix = " (deleted)"

// Exec reports whether the mapping is executable (holds code).
func (m Mapping) Exec() bool { return strings.Contains(m.Perms, "x") }

// FileBacked reports whether the mapping comes from a file on disk.
func (m Mapping) FileBacked() bool { return m.Inode != 0 && strings.HasPrefix(m.Path, "/") }

// Deleted reports whether the mapped file was deleted or replaced on disk.
func (m Mapping) Deleted() bool { return strings.HasSuffix(m.Path, deletedSuffix) }

// File is the mapped file's path without the " (deleted)" marker.
func (m Mapping) File() string { return strings.TrimSuffix(m.Path, deletedSuffix) }

// FileOffset converts an address inside the mapping to an offset in the mapped file.
// The caller must make sure Start <= addr < End.
func (m Mapping) FileOffset(addr uint64) uint64 { return addr - m.Start + m.Offset }

// ParseMaps reads /proc/<pid>/maps. It returns every mapping in file order (the kernel
// writes them sorted by address). A malformed line is an error.
func ParseMaps(r io.Reader) ([]Mapping, error) {
	var out []Mapping
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		m, err := parseMapsLine(line)
		if err != nil {
			return nil, fmt.Errorf("maps line %d: %w", n, err)
		}
		out = append(out, m)
	}
	return out, sc.Err()
}

// parseMapsLine parses "start-end perms offset dev inode   path". The path is the rest
// of the line and may contain spaces.
func parseMapsLine(line string) (Mapping, error) {
	var m Mapping
	var f [5]string
	rest := line
	for i := range f {
		rest = strings.TrimLeft(rest, " ")
		end := strings.IndexByte(rest, ' ')
		if end < 0 {
			end = len(rest)
		}
		f[i], rest = rest[:end], rest[end:]
		if f[i] == "" {
			return m, fmt.Errorf("want at least 5 fields: %q", line)
		}
	}
	lo, hi, ok := strings.Cut(f[0], "-")
	if !ok {
		return m, fmt.Errorf("bad range %q", f[0])
	}
	var err error
	if m.Start, err = strconv.ParseUint(lo, 16, 64); err != nil {
		return m, fmt.Errorf("bad start: %w", err)
	}
	if m.End, err = strconv.ParseUint(hi, 16, 64); err != nil {
		return m, fmt.Errorf("bad end: %w", err)
	}
	if m.End < m.Start {
		return m, fmt.Errorf("end before start: %q", f[0])
	}
	m.Perms = f[1]
	if m.Offset, err = strconv.ParseUint(f[2], 16, 64); err != nil {
		return m, fmt.Errorf("bad offset: %w", err)
	}
	m.Dev = f[3]
	if m.Inode, err = strconv.ParseUint(f[4], 10, 64); err != nil {
		return m, fmt.Errorf("bad inode: %w", err)
	}
	m.Path = strings.TrimLeft(rest, " ")
	return m, nil
}

// ReadCode returns where a running process has code in its memory, from proc/<pid>/maps in
// fsys. The kernel's own threads have none, and neither has a process that has ended but
// still waits for its parent to notice.
func ReadCode(fsys fs.FS, pid uint32) ([]Mapping, error) {
	f, err := fsys.Open(fmt.Sprintf("proc/%d/maps", pid))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	all, err := ParseMaps(f)
	return ExecMappings(all), err
}

// ExecMappings keeps only the executable mappings, in order.
func ExecMappings(ms []Mapping) []Mapping {
	var out []Mapping
	for _, m := range ms {
		if m.Exec() {
			out = append(out, m)
		}
	}
	return out
}

// findMapping returns the mapping that contains addr. ms must be sorted by Start and
// must not overlap, which is how the kernel writes them.
func findMapping(ms []Mapping, addr uint64) (Mapping, bool) {
	i := sort.Search(len(ms), func(i int) bool { return ms[i].End > addr })
	if i < len(ms) && ms[i].Start <= addr {
		return ms[i], true
	}
	return Mapping{}, false
}
