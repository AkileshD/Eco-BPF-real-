package proclog

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"

	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// The records that are used here, from the kernel's include/uapi/linux/perf_event.h. The
// comments say what a record holds after its header of 8 bytes. A name is filled up with
// zeros to a multiple of 8 bytes, and the time comes last in every record (PERF_SAMPLE_TIME).
const (
	recordLost = 2  // id, lost u64
	recordComm = 3  // pid, tid u32; comm
	recordExit = 4  // pid, ppid, tid, ptid u32; time u64
	recordFork = 7  // as in recordExit
	recordMap  = 10 // pid, tid u32; addr, len, pgoff u64; maj, min u32; ino, generation u64; prot, flags u32; filename

	commExec = 1 << 13 // in the header of a recordComm: the program became another one
)

// parse reads the records of one CPU. Those about single threads are left out: a program's
// memory and its name belong to all of its threads, or to the first one.
func parse(b []byte) (events []Event, lost uint64) {
	const header, clock = 8, 8
	u32, u64 := binary.LittleEndian.Uint32, binary.LittleEndian.Uint64
	for len(b) >= header+clock {
		kind, misc, size := u32(b), binary.LittleEndian.Uint16(b[4:]), int(binary.LittleEndian.Uint16(b[6:]))
		if size < header+clock || size > len(b) {
			return events, lost // not what a kernel writes
		}
		r, e := b[header:size-clock], Event{Time: u64(b[size-clock:])}
		b = b[size:]
		if len(r) < 8 {
			continue
		}
		e.PID = u32(r)
		switch second := u32(r[4:]); { // the thread, or the parent's pid
		case kind == recordLost && len(r) >= 16:
			lost += u64(r[8:])
			continue
		case kind == recordComm && second == e.PID:
			e.Kind, e.Comm = Comm, symbol.Printable(text(r[8:]))
			if misc&commExec != 0 {
				e.Kind = Exec
			}
		case kind == recordFork && second != e.PID:
			e.Kind, e.Parent = Fork, second
		case kind == recordExit && len(r) >= 12 && u32(r[8:]) == e.PID:
			e.Kind = Exit
		case kind == recordMap && len(r) >= 64:
			start := u64(r[8:])
			e.Kind, e.Map = Load, symbol.Mapping{
				Start: start, End: start + u64(r[16:]), Perms: "r-xp", Offset: u64(r[24:]),
				Dev: fmt.Sprintf("%02x:%02x", u32(r[32:]), u32(r[36:])), Inode: u64(r[40:]), Path: text(r[64:]),
			}
			if strings.HasPrefix(e.Map.Path, "//") { // "//anon": /proc/<pid>/maps has no name there
				e.Map.Path = ""
			}
		default:
			continue
		}
		events = append(events, e)
	}
	return events, lost
}

// text is a name up to its first zero.
func text(b []byte) string {
	name, _, _ := bytes.Cut(b, []byte{0})
	return string(name)
}
