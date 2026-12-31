package symbol

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"sync"
	"syscall"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
)

// Symbolizer turns an address seen in process pid into a function name and the module
// (binary, library or kernel module) it belongs to.
//
// fn is always printable: when ok is false it holds a fallback label such as
// "[unknown] libfoo.so+0x1a2b" or "[unknown] 0x7f00deadbeef". 0x1a2b is where the function begins
// in the file, or the address itself if the file doesn't say where its functions begin.
type Symbolizer interface {
	Resolve(pid uint32, addr uint64) (fn, module string, ok bool)
}

// IsKernel reports whether addr is a kernel address. On 64-bit Linux the kernel owns the
// upper half of the address space, so kernel addresses have the top bit set.
func IsKernel(addr uint64) bool { return addr>>63 == 1 }

// vdso is the code the kernel maps into every program so that it can read the clock
// without a system call. It has no file, and it is named as a whole.
const vdso = "[vdso]"

// NoCode is the module of an address where the process has no code at all. Programs without
// frame pointers have other values where their callers should be, so such an address is no
// frame (see Caller).
const NoCode = "[no code]"

// Caller reports whether a frame above the leaf of a user stack can be real, by its address
// and the module that Resolve found for it.
func Caller(addr uint64, module string) bool { return !IsKernel(addr) && module != NoCode }

// DefaultMaxBinaries bounds the binary cache when Config.MaxBinaries is 0.
const DefaultMaxBinaries = 256

// Config tunes a Resolver. The zero value is ready to use.
type Config struct {
	// MaxBinaries is how many loaded binaries are kept. When the cache is full it is
	// emptied and refilled on demand (simple, and rebuilt binaries leave old entries).
	MaxBinaries int
	// Past says where a process had code in its memory (package proclog), also when it is gone
	// or has become another program a moment ago. nil means that nobody knows, and then the
	// functions from before have no names.
	Past func(pid uint32) []Mapping
}

// Resolver is the Symbolizer for a live Linux system. It reads everything through an
// fs.FS rooted at "/", so tests can hand it a fake /proc tree:
//
//	proc/<pid>/maps               which file is mapped where
//	proc/<pid>/root/<path>        the mapped file, as the process sees it (containers too)
//	proc/<pid>/map_files/<range>  a mapped file that was deleted or replaced (needs root)
//	usr/lib/debug/.build-id/...   the names a distribution stripped from a file, as the
//	                              process sees them, or else the host's
//	proc/kallsyms                 kernel symbols (needs root for real addresses)
//
// Binaries are cached by (path, device, inode, mtime, size), so a rebuilt binary is
// loaded again. Debug files installed later need a restart of the agent. Process maps are
// cached until Refresh; call it once per interval.
// A Resolver is safe for concurrent use.
type Resolver struct {
	fsys        fs.FS
	maxBinaries int
	maxKept     int // bytes that all names together may take
	past        func(pid uint32) []Mapping

	mu    sync.Mutex
	procs map[uint32]*procState
	bins  map[binKey]*binEntry
	kept  int // bytes of names in bins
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
	maps  []Mapping
	err   error
	links map[uint64]*binEntry // mapping Start -> its binary, so stat runs once per mapping
	past  *procState           // what Config.Past says; nil until an address is in none of maps
}

// binKey says which file it is: as the process has it in its memory, and as it was read. These
// are the same, unless a process hides the file behind another one. That one then gives its
// names to nobody else.
type binKey struct {
	path, dev          string
	inode              uint64
	readDev, readInode uint64
	mtime, size        int64
}

func keyOf(m Mapping, info fs.FileInfo) binKey {
	key := binKey{path: m.File(), dev: m.Dev, inode: m.Inode, mtime: info.ModTime().UnixNano(), size: info.Size()}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		key.readDev, key.readInode = uint64(st.Dev), st.Ino
	}
	return key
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
		maxKept:     256 << 20, // a program with 16,000 functions needs 1 MB
		past:        cfg.Past,
		procs:       map[uint32]*procState{},
		bins:        map[binKey]*binEntry{},
	}
}

// NewHost returns a Resolver for the running system.
func NewHost(cfg Config) *Resolver { return New(openHost(), cfg) }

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
		module := NoCode
		if ps.err != nil || len(ps.maps) == 0 { // the process is gone, so nobody knows
			module = ""
		}
		return fmt.Sprintf("[unknown] 0x%x", addr), module, false
	}
	module := moduleOf(m)
	if module == vdso {
		return vdso, vdso, true
	}
	at := m.FileOffset(addr)
	if m.FileBacked() {
		if e := r.binaryFor(pid, ps, m); e.err == nil {
			if vaddr, ok := e.bin.Vaddr(at); ok {
				if fn, ok := e.bin.Func(vaddr); ok {
					return fn, module, true
				}
				at -= min(at, vaddr-e.bin.Start(vaddr)) // so that everything in one function counts together
			}
		}
	}
	return fmt.Sprintf("[unknown] %s+0x%x", path.Base(module), at), module, false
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
// (the process may have loaded a library since), at most once per Refresh. If it is not there
// either, the process may have run something else when the sample was taken.
func (r *Resolver) mapping(pid uint32, addr uint64) (*procState, Mapping, bool) {
	ps, ok := r.procs[pid]
	if !ok {
		ps = r.readMaps(pid)
		r.procs[pid] = ps
	}
	if m, ok := findMapping(ps.maps, addr); ok {
		return ps, m, true
	}
	if ps.past == nil {
		ps = r.readMaps(pid)
		ps.past = &procState{links: map[uint64]*binEntry{}}
		if r.past != nil {
			ps.past.maps = r.past(pid)
		}
		r.procs[pid] = ps
		if m, ok := findMapping(ps.maps, addr); ok {
			return ps, m, true
		}
	}
	if m, ok := findMapping(ps.past.maps, addr); ok {
		return ps.past, m, true
	}
	return ps, Mapping{}, false
}

func (r *Resolver) readMaps(pid uint32) *procState {
	ps := &procState{links: map[uint64]*binEntry{}}
	ps.maps, ps.err = ReadCode(r.fsys, pid)
	if len(ps.maps) == 0 && r.past != nil { // it is gone, or a thread of the kernel
		if ps.maps = r.past(pid); len(ps.maps) > 0 {
			ps.err = nil
		}
	}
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
	p, host := filePath(pid, m), strings.TrimPrefix(m.File(), "/")
	info, err := fs.Stat(r.fsys, p)
	if err != nil && r.past != nil { // no way through a process that is gone
		p = host
		if info, err = fs.Stat(r.fsys, p); err != nil || inode(info) != m.Inode { // in a container, where another process may have had the same one
			for key, e := range r.bins {
				if key.path == m.File() && key.dev == m.Dev && key.inode == m.Inode && key.readInode == m.Inode {
					return e
				}
			}
			err = fs.ErrNotExist
		}
	}
	if err != nil {
		r.stats.LoadErrors++
		return &binEntry{err: err}
	}
	if e, ok := r.bins[keyOf(m, info)]; ok {
		return e
	}
	f, info, err := r.open(p) // a process can have put another file there by now
	if err != nil {
		r.stats.LoadErrors++
		return &binEntry{err: err}
	}
	defer f.Close()
	key := keyOf(m, info)
	hosts := false // whether it is the host's file, which can be mapped in a container too
	if info, err := fs.Stat(r.fsys, host); err == nil {
		other := keyOf(m, info)
		hosts = other == key && key.readInode != 0
	}
	e := &binEntry{}
	e.bin, e.err = LoadBinary(f, func(buildID string) (openFile, error) { return r.debugFile(pid, buildID, hosts) })
	if e.err != nil {
		r.stats.LoadErrors++
	} else {
		r.stats.BinariesLoaded++
	}
	r.keep(key, e) // a failure too, so a bad file is not read again for every frame
	return e
}

// keep puts a program into the cache. If all names together take too much memory, the program
// with the most of them loses them.
func (r *Resolver) keep(key binKey, e *binEntry) {
	if len(r.bins) >= r.maxBinaries {
		r.bins, r.kept = map[binKey]*binEntry{}, 0
	}
	r.bins[key] = e
	for r.kept += e.bin.bytes(); r.kept > r.maxKept; {
		largest := e
		for _, other := range r.bins {
			if other.bin.bytes() > largest.bin.bytes() {
				largest = other
			}
		}
		r.kept -= largest.bin.bytes()
		largest.bin, largest.err = nil, errTooLarge
	}
}

// debugFile opens the debug file of a build: the one in the process's own file system, or else
// the host's. For the host's own files only that one counts, because all processes get these
// names, and a build ID is easy to copy.
func (r *Resolver) debugFile(pid uint32, buildID string, hosts bool) (openFile, error) {
	if len(buildID) < 4 {
		return nil, fs.ErrNotExist
	}
	p := fmt.Sprintf("usr/lib/debug/.build-id/%s/%s.debug", buildID[:2], buildID[2:])
	if !hosts {
		if f, _, err := r.open(fmt.Sprintf("proc/%d/root/%s", pid, p)); err == nil {
			return f, nil
		}
	}
	f, _, err := r.open(p)
	return f, err
}

// inode returns a file's number in its file system, 0 if it has none.
func inode(info fs.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return st.Ino
	}
	return 0
}

var errNotRegular = errors.New("not a regular file")

// open opens a regular file, and says which one it is. Anything can lie at a path inside a
// container, and opening a pipe there would wait forever.
func (r *Resolver) open(p string) (openFile, fs.FileInfo, error) {
	info, err := fs.Stat(r.fsys, p)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s: %w", p, errNotRegular)
	}
	f, err := r.fsys.Open(p)
	if err != nil {
		return nil, nil, err
	}
	if info, err = f.Stat(); err != nil {
		f.Close()
		return nil, nil, err
	}
	if of, ok := f.(openFile); ok {
		return of, info, nil
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	return inMemory{bytes.NewReader(data)}, info, err
}

// inMemory is a file that was read whole, for file systems without ReadAt.
type inMemory struct{ *bytes.Reader }

func (inMemory) Close() error { return nil }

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
		return Printable(m.File())
	default:
		return Printable(m.Path)
	}
}

// ForAttrib adapts a Symbolizer to attrib.Symbolizer, which wants one printable name per
// address. Unresolved addresses keep their "[unknown] module+0xoff" label.
func ForAttrib(s Symbolizer) attrib.Symbolizer { return attribAdapter{s} }

type attribAdapter struct{ s Symbolizer }

func (a attribAdapter) Resolve(tgid uint32, addr uint64) string {
	fn, _, _ := a.s.Resolve(tgid, addr)
	return fn
}
