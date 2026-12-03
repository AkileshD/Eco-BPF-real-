package symbol

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sync"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
)

// Symbolizer turns an address seen in process pid into a function name and the module
// (binary, library or kernel module) it belongs to.
//
// fn is always printable: when ok is false it holds a fallback label such as
// "[unknown] libfoo.so+0x1a2b" (module + file offset) or "[unknown] 0x7f00deadbeef".
type Symbolizer interface {
	Resolve(pid uint32, addr uint64) (fn, module string, ok bool)
}

// IsKernel reports whether addr is a kernel address. On 64-bit Linux the kernel owns the
// upper half of the address space, so kernel addresses have the top bit set.
func IsKernel(addr uint64) bool { return addr>>63 == 1 }

// DefaultMaxBinaries bounds the binary cache when Config.MaxBinaries is 0.
const DefaultMaxBinaries = 256

// Config tunes a Resolver. The zero value is ready to use.
type Config struct {
	// MaxBinaries is how many loaded binaries are kept. When the cache is full it is
	// emptied and refilled on demand (simple, and rebuilt binaries leave old entries).
	MaxBinaries int
}

// Resolver is the Symbolizer for a live Linux system. It reads everything through an
// fs.FS rooted at "/", so tests can hand it a fake /proc tree:
//
//	proc/<pid>/maps               which file is mapped where
//	proc/<pid>/root/<path>        the mapped file, as the process sees it (containers too)
//	proc/<pid>/map_files/<range>  a mapped file that was deleted or replaced (needs root)
//	proc/kallsyms                 kernel symbols (needs root for real addresses)
//
// Binaries are cached by (path, device, inode, mtime, size), so a rebuilt binary is
// loaded again. Process maps are cached until Refresh; call it once per interval.
// A Resolver is safe for concurrent use.
type Resolver struct {
	fsys        fs.FS
	maxBinaries int

	mu    sync.Mutex
	procs map[uint32]*procState
	bins  map[binKey]*binEntry
	stats Stats

	kernelOnce sync.Once
	kernel     *Kallsyms
	kernelErr  error
}

// Stats counts the Resolver's work, for logs and `ecobpf doctor`.
type Stats struct {
	BinariesLoaded int // successful binary loads (a cache hit does not count)
	LoadErrors     int // binaries that could not be loaded (not ELF, unreadable, no symbols)
	Cached         int // binaries in the cache now
	Processes      int // processes with cached maps
}

type procState struct {
	maps   []Mapping
	err    error
	reread bool                 // maps were read again after a miss, since the last Refresh
	links  map[uint64]*binEntry // mapping Start -> its binary, so stat runs once per mapping
}

type binKey struct {
	path, dev   string
	inode       uint64
	mtime, size int64
}

type binEntry struct {
	bin *Binary
	err error
}

// New returns a Resolver that reads the system through fsys (rooted at "/").
func New(fsys fs.FS, cfg Config) *Resolver {
	if cfg.MaxBinaries <= 0 {
		cfg.MaxBinaries = DefaultMaxBinaries
	}
	return &Resolver{
		fsys:        fsys,
		maxBinaries: cfg.MaxBinaries,
		procs:       map[uint32]*procState{},
		bins:        map[binKey]*binEntry{},
	}
}

// NewHost returns a Resolver for the running system.
func NewHost(cfg Config) *Resolver { return New(os.DirFS("/"), cfg) }

// Resolve implements Symbolizer. Kernel addresses go to /proc/kallsyms; user addresses
// go through the process's maps to the mapped binary.
func (r *Resolver) Resolve(pid uint32, addr uint64) (string, string, bool) {
	if IsKernel(addr) {
		return r.ResolveKernel(addr)
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	ps, m, found := r.mapping(pid, addr)
	if !found {
		return fmt.Sprintf("[unknown] 0x%x", addr), "", false
	}
	module := moduleOf(m)
	if !m.FileBacked() {
		return unknownLabel(m, addr), module, false
	}
	e := r.binaryFor(pid, ps, m)
	if e.err != nil {
		return unknownLabel(m, addr), module, false
	}
	vaddr, ok := e.bin.Vaddr(m.FileOffset(addr))
	if !ok {
		return unknownLabel(m, addr), module, false
	}
	fn, ok := e.bin.Func(vaddr)
	if !ok {
		return unknownLabel(m, addr), module, false
	}
	return fn, module, true
}

// ResolveKernel looks a kernel address up in /proc/kallsyms (read once, on first use).
func (r *Resolver) ResolveKernel(addr uint64) (string, string, bool) {
	k, err := r.Kernel()
	if err == nil {
		if fn, mod, ok := k.Lookup(addr); ok {
			return fn, mod, true
		}
	}
	return fmt.Sprintf("[unknown] 0x%x", addr), KernelModule, false
}

// Kernel returns the kernel symbol table, loading it on first use. The error says why
// kernel frames cannot be named (missing file, hidden addresses).
func (r *Resolver) Kernel() (*Kallsyms, error) {
	r.kernelOnce.Do(func() {
		f, err := r.fsys.Open("proc/kallsyms")
		if err != nil {
			r.kernelErr = err
			return
		}
		defer f.Close()
		r.kernel, r.kernelErr = ParseKallsyms(f)
	})
	return r.kernel, r.kernelErr
}

// Refresh forgets every process's maps, so the next Resolve reads them again. Loaded
// binaries stay cached; their key is checked again on next use.
func (r *Resolver) Refresh() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.procs = map[uint32]*procState{}
}

// Stats returns a snapshot of the Resolver's counters.
func (r *Resolver) Stats() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.stats
	s.Cached = len(r.bins)
	s.Processes = len(r.procs)
	return s
}

// mapping finds the mapping that holds addr. On a miss the maps are read once more
// (the process may have loaded a library since), at most once per Refresh.
func (r *Resolver) mapping(pid uint32, addr uint64) (*procState, Mapping, bool) {
	ps, ok := r.procs[pid]
	if !ok {
		ps = r.readMaps(pid)
		r.procs[pid] = ps
	}
	if m, ok := findMapping(ps.maps, addr); ok {
		return ps, m, true
	}
	if ps.reread {
		return ps, Mapping{}, false
	}
	ps = r.readMaps(pid)
	ps.reread = true
	r.procs[pid] = ps
	m, ok := findMapping(ps.maps, addr)
	return ps, m, ok
}

func (r *Resolver) readMaps(pid uint32) *procState {
	ps := &procState{links: map[uint64]*binEntry{}}
	f, err := r.fsys.Open(fmt.Sprintf("proc/%d/maps", pid))
	if err != nil {
		ps.err = err // process gone, or no permission
		return ps
	}
	defer f.Close()
	all, err := ParseMaps(f)
	ps.maps, ps.err = ExecMappings(all), err
	return ps
}

// binaryFor returns the loaded binary behind mapping m, from the cache when its key
// (path, device, inode, mtime, size) still matches.
func (r *Resolver) binaryFor(pid uint32, ps *procState, m Mapping) *binEntry {
	if e, ok := ps.links[m.Start]; ok {
		return e
	}
	e := r.loadCached(pid, m)
	ps.links[m.Start] = e
	return e
}

func (r *Resolver) loadCached(pid uint32, m Mapping) *binEntry {
	p := filePath(pid, m)
	info, err := fs.Stat(r.fsys, p)
	if err != nil {
		r.stats.LoadErrors++
		return &binEntry{err: err}
	}
	key := binKey{path: m.File(), dev: m.Dev, inode: m.Inode, mtime: info.ModTime().UnixNano(), size: info.Size()}
	if e, ok := r.bins[key]; ok {
		return e
	}
	if len(r.bins) >= r.maxBinaries {
		r.bins = map[binKey]*binEntry{}
	}
	bin, err := r.load(p)
	if err != nil {
		r.stats.LoadErrors++
	} else {
		r.stats.BinariesLoaded++
	}
	e := &binEntry{bin: bin, err: err}
	r.bins[key] = e // failures are cached too, so a bad file is not re-read every frame
	return e
}

func (r *Resolver) load(p string) (*Binary, error) {
	f, err := r.fsys.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ra, ok := f.(io.ReaderAt)
	if !ok {
		data, err := io.ReadAll(f)
		if err != nil {
			return nil, err
		}
		ra = bytes.NewReader(data)
	}
	return LoadBinary(ra)
}

// filePath is where the mapped file of m can be read. It goes through the process's own
// root, so binaries inside containers resolve. A deleted file is read via map_files.
func filePath(pid uint32, m Mapping) string {
	if m.Deleted() {
		return fmt.Sprintf("proc/%d/map_files/%x-%x", pid, m.Start, m.End)
	}
	return path.Clean(fmt.Sprintf("proc/%d/root/%s", pid, m.File()))
}

// moduleOf names the module of a mapping: the file path, a pseudo path like "[vdso]",
// or "[anon]" for anonymous memory (JIT code).
func moduleOf(m Mapping) string {
	switch {
	case m.Path == "":
		return "[anon]"
	case m.FileBacked():
		return m.File()
	default:
		return m.Path
	}
}

// unknownLabel is the fallback name "[unknown] module+0xoff", where off is the file offset.
func unknownLabel(m Mapping, addr uint64) string {
	return fmt.Sprintf("[unknown] %s+0x%x", path.Base(moduleOf(m)), m.FileOffset(addr))
}

// ForAttrib adapts a Symbolizer to attrib.Symbolizer, which wants one printable name per
// address. Unresolved addresses keep their "[unknown] module+0xoff" label.
func ForAttrib(s Symbolizer) attrib.Symbolizer { return attribAdapter{s} }

type attribAdapter struct{ s Symbolizer }

func (a attribAdapter) Resolve(tgid uint32, addr uint64) string {
	fn, _, _ := a.s.Resolve(tgid, addr)
	return fn
}
