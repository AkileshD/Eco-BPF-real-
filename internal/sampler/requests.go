package sampler

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/AkileshD/Eco-BPF-real-/internal/gohttp"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// The parts of `serve -requests` and `-xray` that need no Linux: which programs get probes, and
// which request a tag means. The kernel's side is in sampler.bpf.c under "Requests".

// tagOther is the kernel part's tag for requests that were too many to tell apart.
const tagOther = 1

// maxNames is how many requests are remembered by name. The kernel part names at most 1,024
// per interval, and one that takes longer than an interval has to be known in the next ones.
const maxNames = 8192

// names remembers which request a tag means.
type names map[uint32]gohttp.Request

// requests lists what the samples of one interval worked for, and what began in it. It is
// never nil: nil would mean that nobody looked.
func (n names) requests(records []Record, began []gohttp.Request) []gohttp.Request {
	type key struct{ tgid, tag uint32 }
	out := map[key]gohttp.Request{}
	for _, r := range began {
		if old, ok := n[r.Tag]; ok { // the same strings: keep them in memory once
			r.Method, r.Host, r.Path = old.Method, old.Host, old.Path
		}
		out[key{r.TGID, r.Tag}] = r
		r.Count = 0
		n[r.Tag] = r
	}
	for _, r := range records {
		k := key{r.Sample.TGID, r.Sample.Tag}
		if _, ok := out[k]; ok || k.tag == 0 {
			continue
		}
		known, ok := n[k.tag]
		if !ok {
			known = gohttp.Request{TGID: k.tgid, Tag: k.tag, Other: true}
		}
		out[k] = known
	}
	if len(n) > maxNames { // keep what is in use
		clear(n)
		for _, r := range out {
			if r.Count = 0; !r.Other {
				n[r.Tag] = r
			}
		}
	}
	list := slices.AppendSeq(make([]gohttp.Request, 0, len(out)), maps.Values(out))
	slices.SortFunc(list, func(a, b gohttp.Request) int {
		return strings.Compare(a.Host+a.Path+a.Method, b.Host+b.Path+b.Method)
	})
	return list
}

// text reads a string that the kernel part has copied. Anyone can send any bytes as a path,
// so what can't be printed is replaced.
func text(b []int8) string {
	var s strings.Builder
	for _, c := range b {
		if c == 0 {
			break
		}
		s.WriteByte(byte(c))
	}
	return symbol.Printable(s.String())
}

// fileID says which program file a process runs.
type fileID struct {
	dev, inode uint64
	mtime      int64
	path       string // for messages
}

// platform is what the follower needs from the system.
type platform interface {
	file(pid uint32) (fileID, error)                               // an error: the process is gone, or has none
	probe(pid uint32, id fileID) (gohttp.Server, io.Closer, error) // looks into that file, and puts the probes into it for all who run it
	tell(pid uint32, number uint32, s gohttp.Server) error         // the kernel part about a server
	forget(pid uint32) error                                       // undoes tell
}

// errOther means that a process has just started another program, or ended. That says nothing
// about the file it ran before.
var errOther = errors.New("it runs another program now, or none")

// follower keeps the probes in step with the programs that run. It looks only at processes
// that use the CPU: the others have no energy to split.
type follower struct {
	os     platform
	xray   bool // wants to know when answers are out
	warn   func(string)
	files  map[fileID]*program
	procs  map[uint32]process
	number uint32 // of the newest server
}

type program struct {
	server gohttp.Server
	probe  io.Closer // or two; nil: no Go web server, or one whose requests can't be told apart
	users  int       // processes that run it
}

type process struct {
	file    fileID
	program *program
}

// maxFiles is how many programs without a probe are remembered.
const maxFiles = 1024

func newFollower(os platform, xray bool, warn func(string)) *follower {
	if warn == nil {
		warn = func(string) {}
	}
	return &follower{os: os, xray: xray, warn: warn, files: map[fileID]*program{}, procs: map[uint32]process{}}
}

// update looks at the processes that had samples, and at the servers it knows.
func (f *follower) update(active []uint32) {
	for _, pid := range active {
		f.check(pid)
	}
	for pid, p := range f.procs {
		if slices.Contains(active, pid) {
			continue
		}
		if p.program.probe == nil {
			delete(f.procs, pid) // looking again is cheap: its file is remembered
		} else {
			f.check(pid)
		}
	}
	if len(f.files) > maxFiles {
		maps.DeleteFunc(f.files, func(_ fileID, p *program) bool { return p.probe == nil })
	}
}

// check notices when a process is new, runs another program than before, or is gone.
func (f *follower) check(pid uint32) {
	id, err := f.os.file(pid)
	p, known := f.procs[pid]
	if known && err == nil && p.file == id {
		return
	}
	if known {
		f.leave(pid, p)
	}
	if err != nil {
		return
	}
	if p := f.join(pid, id); p != nil {
		f.procs[pid] = process{id, p}
	}
}

// join returns the program behind a file, nil if the process has left it already.
func (f *follower) join(pid uint32, id fileID) *program {
	p, ok := f.files[id]
	if !ok {
		p = &program{}
		var err error
		p.server, p.probe, err = f.os.probe(pid, id)
		if errors.Is(err, errOther) {
			return nil // the next look finds the other one, if there is one
		}
		f.files[id] = p
		if err != nil {
			p.probe = nil
			if !errors.Is(err, gohttp.ErrNotServer) {
				f.warn(fmt.Sprintf("the requests of %s are not told apart: %v", id.path, err))
			}
		} else if f.xray && len(p.server.Answers) == 0 {
			f.warn(fmt.Sprintf("no X-ray of the requests of %s: it was built with a profile (PGO) that hides when an answer is out", id.path))
		}
	}
	if p.probe != nil {
		p.users++
		f.number++
		if err := f.os.tell(pid, f.number, p.server); err != nil {
			f.warn(fmt.Sprintf("the requests of %s (pid %d) are not told apart: %v", id.path, pid, err))
		}
	}
	return p
}

func (f *follower) leave(pid uint32, p process) {
	delete(f.procs, pid)
	if p.program.probe == nil {
		return
	}
	f.os.forget(pid) // it may be gone from there already
	if p.program.users--; p.program.users == 0 {
		p.program.probe.Close() // while it is open, a deleted file would stay on the disk
		delete(f.files, p.file)
	}
}

// close takes all probes out again.
func (f *follower) close() {
	for pid, p := range f.procs {
		f.leave(pid, p)
	}
}
