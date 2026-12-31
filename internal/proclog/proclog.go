// Package proclog knows which programs ran, also after they have ended. When the agent
// names the functions of an interval, a compiler or a shell command is often gone already,
// and with it /proc/<pid>, which had its name and the files that its code came from. So the
// kernel reports each program that starts, each file with code that one loads, and its end.
// perf uses the same records.
//
// This file and parse.go are plain Go and tested everywhere. Only the part that gets the
// records from the kernel needs Linux.
package proclog

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"sync"
	"unique"

	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
	"github.com/AkileshD/Eco-BPF-real-/internal/top"
)

// ErrUnsupported means that this system has no such records.
var ErrUnsupported = errors.New("proclog: needs Linux")

// Kind says what a program did.
type Kind uint8

const (
	Fork Kind = iota + 1 // it is new, a copy of its parent
	Exec                 // it became another program, called Comm
	Comm                 // it changed its name to Comm
	Load                 // it loaded a file with code
	Exit                 // it ended
)

// Event is one thing that a program did.
type Event struct {
	Kind   Kind
	Time   uint64 // in ns, to put the events of all CPUs in order
	PID    uint32
	Parent uint32         // Fork
	Comm   string         // Exec, Comm
	Map    symbol.Mapping // Load: the file, and where it is in the memory
}

// maxPrograms is how many programs a Log can hold. More than that do not run on one machine,
// so the limit only matters if the ends of programs are not reported.
const maxPrograms = 100_000

// maxCode is how many pieces of code are noted for one program. Large ones have some hundreds.
// Every new piece is compared with all that are there, so without a limit one program could
// keep the agent busy.
const maxCode = 4096

// maxBefore is how many programs are noted that ran before in the same process. A script that
// starts others has a few, and a loop of them must not fill the memory.
const maxBefore = 16

// Log is what all programs have done so far. The zero value works, but knows nothing.
type Log struct {
	mu       sync.Mutex
	programs map[uint32]*program // by pid
	early    []Event             // not in programs yet: what came before them on other CPUs can still be missing
	reading  int                 // how many times Read was called
	lost     uint64

	records func() (events []Event, until, lost uint64) // since the last call, and complete up to this time
	stop    func()
}

type program struct {
	comm  string
	file  string // what it runs; "" for the kernel's own threads
	code  []mapping
	ended int // the reading before which it ended, 0 while it runs

	before *program // the one that became this one (Exec), as long as its last samples can come
}

// over reports whether no more samples of the program can come. The last ones can come one
// reading later than the report of its end.
func (p *program) over(reading int) bool { return p.ended > 0 && p.ended < reading-1 }

// mapping is a piece of a program's memory with code in it. Most programs use the same few
// libraries, so unique keeps the name of each file once.
type mapping struct {
	start, end, offset uint64
	file               unique.Handle[file]
}

type file struct {
	path, dev string
	inode     uint64
}

// Read brings the Log up to date. Call it after the samples were read: then it knows every
// program that they are from. A program is forgotten two readings after its end.
func (l *Log) Read() {
	l.collect()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reading++
	for pid, p := range l.programs {
		if p.over(l.reading) {
			delete(l.programs, pid)
		}
		for n := 0; p.before != nil; p, n = p.before, n+1 { // the newest first
			if n == maxBefore || p.before.over(l.reading) {
				p.before = nil
				break
			}
		}
	}
}

// collect takes in what the kernel has reported since the last time.
func (l *Log) collect() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.records == nil {
		return
	}
	events, until, lost := l.records()
	l.lost += lost
	l.add(events, until)
}

// Lost is how many reports the kernel had no room for. Programs in them may have no name.
func (l *Log) Lost() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lost
}

// Close stops the reports.
func (l *Log) Close() {
	if l.stop != nil {
		l.stop()
		l.stop = nil
	}
}

// add applies the events up to a time, in their order. The others wait for the next call.
func (l *Log) add(events []Event, until uint64) {
	events = append(l.early, events...)
	slices.SortStableFunc(events, func(a, b Event) int { return cmp.Compare(a.Time, b.Time) })
	n, _ := slices.BinarySearchFunc(events, until+1, func(e Event, t uint64) int { return cmp.Compare(e.Time, t) })
	l.early = slices.Clone(events[n:])
	for _, e := range events[:n] {
		p := l.programs[e.PID]
		if e.Kind == Fork || p == nil {
			if len(l.programs) >= maxPrograms && p == nil {
				continue
			}
			if l.programs == nil {
				l.programs = map[uint32]*program{}
			}
			p = &program{file: "?"}
			l.programs[e.PID] = p
		}
		switch e.Kind {
		case Fork:
			if parent := l.programs[e.Parent]; parent != nil {
				*p = program{comm: parent.comm, file: parent.file, code: slices.Clip(parent.code)}
			}
		case Exec:
			p.ended = l.reading + 1
			l.programs[e.PID] = &program{comm: e.Comm, file: "?", before: p}
		case Comm:
			p.comm = e.Comm
		case Load:
			p.load(e.Map)
		case Exit:
			p.ended = l.reading + 1
		}
	}
}

// load notes a piece of memory with code. What was there before is gone. The first file
// that a program loads is the one it runs.
func (p *program) load(m symbol.Mapping) {
	if p.file == "?" && m.FileBacked() {
		p.file = symbol.Printable(m.Path)
	}
	covered := func(old mapping) bool { return old.start < m.End && m.Start < old.end }
	if slices.ContainsFunc(p.code, covered) {
		p.code = slices.DeleteFunc(slices.Clone(p.code), covered) // a child can share it
	}
	if len(p.code) >= maxCode {
		return
	}
	p.code = append(p.code, mapping{m.Start, m.End, m.Offset, unique.Make(file{m.Path, m.Dev, m.Inode})})
}

// Comm returns the name of a program, or "" if it is not known.
func (l *Log) Comm(pid uint32) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if p := l.programs[pid]; p != nil {
		return p.comm
	}
	return ""
}

// File returns the file that a program ran. Like top.ProcFile it is "" for the kernel's own
// threads and for a program that is not known, and "?" if only the file is not known.
func (l *Log) File(pid uint32) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if p := l.programs[pid]; p != nil {
		return p.file
	}
	return ""
}

// Code returns where a program had code in its memory, sorted by address. A process can have
// run another program a moment ago, for example a shell script that has become a server. That
// one's code is there too, except where the newer one has some.
func (l *Log) Code(pid uint32) []symbol.Mapping {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []symbol.Mapping
	for p := l.programs[pid]; p != nil; p = p.before {
		code := make([]symbol.Mapping, len(p.code))
		for i, m := range p.code {
			f := m.file.Value()
			code[i] = symbol.Mapping{Start: m.start, End: m.end, Perms: "r-xp", Offset: m.offset, Dev: f.dev, Inode: f.inode, Path: f.path}
		}
		slices.SortFunc(code, func(a, b symbol.Mapping) int { return cmp.Compare(a.Start, b.Start) })
		out = fill(out, code)
	}
	return out
}

// fill adds older code to newer code where the newer one leaves room. Both are sorted.
func fill(code, older []symbol.Mapping) []symbol.Mapping {
	if len(code) == 0 {
		return older
	}
	var out []symbol.Mapping
	for _, m := range older {
		for len(code) > 0 && code[0].End <= m.Start {
			out, code = append(out, code[0]), code[1:]
		}
		if len(code) == 0 || m.End <= code[0].Start {
			out = append(out, m)
		}
	}
	return append(out, code...)
}

// addRunning adds the programs that run already. fsys is rooted at "/".
func (l *Log) addRunning(fsys fs.FS) error {
	entries, err := fs.ReadDir(fsys, "proc")
	if err != nil {
		return err
	}
	comm, file := top.ProcComm(fsys), top.ProcFile(fsys)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.programs = map[uint32]*program{}
	for _, e := range entries {
		n, err := strconv.ParseUint(e.Name(), 10, 32)
		if err != nil {
			continue
		}
		pid := uint32(n)
		p := &program{comm: comm(pid), file: file(pid)}
		if p.comm == "?" {
			continue // it has just ended
		}
		code, _ := symbol.ReadCode(fsys, pid)
		for _, m := range code {
			p.load(m)
		}
		l.programs[pid] = p
	}
	return nil
}

func (l *Log) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return fmt.Sprintf("proclog{%d programs, %d reports lost}", len(l.programs), l.lost)
}
