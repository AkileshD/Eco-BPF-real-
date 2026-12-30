// Package gohttp knows how a Go web server keeps the requests it is working on, so that the
// sampler can tell them apart without any change to the server (`serve -requests`, S34).
//
// Every request of a server built with net/http (Caddy is one) passes through one function,
// net/http.serverHandler.ServeHTTP. The sampler puts a probe at its start. Inspect finds that
// place in a program file, and where a goroutine keeps its number, which differs by Go version.
// It also finds where an answer is out, for a second probe (`serve -xray`, S35).
package gohttp

import (
	"debug/buildinfo"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// ServeHTTP is the function that every request passes through.
const ServeHTTP = "net/http.serverHandler.ServeHTTP"

// Request is one kind of request to one server. The sampler cuts out the parts of the path
// that name one person, order or secret: Path has {id} there.
type Request struct {
	TGID   uint32 // the server's process
	Tag    uint32 // what the samples say instead of the names; another number after a restart
	Method string
	Host   string
	Path   string // "" with Other
	Count  uint64 // how many began in this interval
	Other  bool   // all those that were too many to tell apart
}

// Path turns a path as the kernel part notes it into the one to show. A "#" stands for a part
// that it has cut out.
func Path(noted string) string { return strings.ReplaceAll(noted, "#", "{id}") }

// Layout says where things are in the memory of a Go program, in bytes.
type Layout struct {
	M      uint32 // g.m: the thread a goroutine runs on
	Curg   uint32 // m.curg: the goroutine a thread runs
	Goid   uint32 // g.goid: a goroutine's number
	Parent uint32 // g.parentGoid: the number of the one that started it; 0 = this version has none
}

// layouts are the positions since Go 1.17, by the minor version they start with. They were
// read from the debug data of programs built with each version; TestLayout does that again for
// the Go at hand. Before 1.17, Go passed arguments in another way.
var layouts = []struct {
	since int
	Layout
}{
	{17, Layout{M: 48, Curg: 192, Goid: 152}},
	{21, Layout{M: 48, Curg: 192, Goid: 152, Parent: 272}},
	{23, Layout{M: 48, Curg: 192, Goid: 160, Parent: 280}},
	{25, Layout{M: 48, Curg: 184, Goid: 152, Parent: 272}},
	{26, Layout{M: 48, Curg: 184, Goid: 152, Parent: 280}},
}

// newest is the last Go version the table was checked with. A later one can have moved
// something, and no names are better than wrong ones.
const newest = 27

var goVersion = regexp.MustCompile(`^go1\.(\d+)`)

// LayoutOf returns the positions for a version as Go writes it into its programs: "go1.22.2".
func LayoutOf(version string) (Layout, error) {
	m := goVersion.FindStringSubmatch(version)
	if m == nil {
		return Layout{}, fmt.Errorf("built with %q, not with a released Go version", version)
	}
	minor, _ := strconv.Atoi(m[1])
	if minor > newest {
		return Layout{}, fmt.Errorf("built with %s, and this EcoBPF knows Go up to 1.%d", version, newest)
	}
	for i := len(layouts) - 1; i >= 0; i-- {
		if minor >= layouts[i].since {
			return layouts[i].Layout, nil
		}
	}
	return Layout{}, fmt.Errorf("built with %s, which is older than Go 1.%d", version, layouts[0].since)
}

// Server is what the sampler needs to know about the program file of a Go web server.
type Server struct {
	GoVersion string
	Entry     uint64   // where ServeHTTP starts in the file
	Answers   []uint64 // where the functions start that run when an answer is out; none = can't be seen
	TLS       int32    // where a thread keeps its goroutine, relative to its FS register
	Layout    Layout
}

// ErrNotServer means the file is no Go program, or one that serves no HTTP.
var ErrNotServer = errors.New("not a Go web server")

// Inspect looks for a Go web server in an ELF file. Any error but ErrNotServer means it is
// one, but its requests can't be told apart.
func Inspect(r io.ReaderAt) (Server, error) {
	info, err := buildinfo.Read(r)
	if err != nil {
		return Server{}, ErrNotServer
	}
	bin, err := symbol.LoadBinary(r, nil)
	if err != nil {
		return Server{}, ErrNotServer
	}
	s := Server{GoVersion: info.GoVersion}
	var ok bool
	if s.Entry, _, ok = bin.Code(ServeHTTP); !ok {
		return Server{}, ErrNotServer
	}
	if s.Layout, err = LayoutOf(info.GoVersion); err != nil {
		return Server{}, err
	}
	if off, size, ok := bin.Code("net/http.(*conn).serve"); !ok || !calls(r, off, size, s.Entry) {
		return Server{}, errors.New("it was built with a profile (PGO), which merged " + ServeHTTP + " into its caller, so it can't be watched")
	}
	f, err := elf.NewFile(r)
	if err != nil {
		return Server{}, err
	}
	s.Answers = answers(r, bin)
	s.TLS, err = tlsOffset(f)
	return s, err
}

// answers finds the functions that run on a request's goroutine when its answer is out.
//
// HTTP/1 calls abortPendingRead right after it has sent the last bytes. HTTP/2 calls handlerDone
// when the handler is done, and sends what is left right after that, at most 4 KB. Its code is in
// one of three places: in net/http up to Go 1.26, in a package below that since 1.27, and in a
// module that servers like Caddy can use instead.
//
// A profile (PGO) can merge handlerDone into its caller. Then some answers would never be seen,
// and their requests would look as if everything came before the answer. So it finds none then.
func answers(r io.ReaderAt, bin *symbol.Binary) []uint64 {
	entry, _, ok := bin.Code("net/http.(*connReader).abortPendingRead")
	if !ok {
		return nil
	}
	out := []uint64{entry}
	for _, http2 := range []string{"net/http.(*http2", "net/http/internal/http2.(*", "golang.org/x/net/http2.(*"} {
		off, size, ok := bin.Code(http2 + "serverConn).runHandler.func1")
		if !ok {
			continue // not in this program
		}
		entry, _, ok := bin.Code(http2 + "responseWriter).handlerDone")
		if !ok || !calls(r, off, size, entry) {
			return nil
		}
		out = append(out, entry)
	}
	return out
}

// calls says whether the code at off calls the function at entry. On x86 a call is the byte
// e8 and the distance from the next instruction to the function.
func calls(r io.ReaderAt, off, size, entry uint64) bool {
	code := make([]byte, size)
	if _, err := r.ReadAt(code, int64(off)); err != nil {
		return false
	}
	for i := 0; i+5 <= len(code); i++ {
		distance := int32(binary.LittleEndian.Uint32(code[i+1:]))
		if code[i] == 0xe8 && off+uint64(i)+5+uint64(int64(distance)) == entry {
			return true
		}
	}
	return false
}

// tlsOffset finds where a thread keeps the pointer to its goroutine. A thread's own variables
// end where its FS register points. In a pure Go program that pointer is the only one, 8 bytes
// before the end. C code that is linked in can have more, and then only the symbol table says.
func tlsOffset(f *elf.File) (int32, error) {
	for _, p := range f.Progs {
		if p.Type != elf.PT_TLS || p.Memsz == 8 {
			continue
		}
		syms, _ := f.Symbols()
		for _, s := range syms {
			if s.Name == "runtime.tlsg" {
				align := max(p.Align, 1)
				return int32(int64(s.Value) - int64((p.Memsz+align-1)/align*align)), nil
			}
		}
		return 0, errors.New("it has C code with thread variables, and no symbol table")
	}
	return -8, nil
}
