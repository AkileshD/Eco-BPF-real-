package proclog

import (
	"encoding/binary"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

func code(start uint64, path string, inode uint64) symbol.Mapping {
	return symbol.Mapping{Start: start, End: start + 0x1000, Perms: "r-xp", Dev: "08:01", Inode: inode, Path: path}
}

// A shell starts a compiler: first a copy of itself, then the compiler. The records of the two
// CPUs come one after the other, so only their time says what was first.
func TestLog(t *testing.T) {
	sh, cc, libc := code(0x1000, "/bin/sh", 1), code(0x1000, "/usr/bin/cc", 2), code(0x7000, "/lib/libc.so", 3)
	var l Log
	read := func(until uint64, events ...Event) {
		l.records = func() ([]Event, uint64, uint64) { return events, until, 0 }
		l.Read()
	}
	read(100, []Event{
		{Kind: Exec, Time: 1, PID: 10, Comm: "sh"}, {Kind: Load, Time: 2, PID: 10, Map: sh}, {Kind: Load, Time: 3, PID: 10, Map: libc},
		{Kind: Exit, Time: 9, PID: 11}, // CPU 0 ends here
		{Kind: Fork, Time: 4, PID: 11, Parent: 10}, {Kind: Exec, Time: 5, PID: 11, Comm: "cc"},
		{Kind: Load, Time: 6, PID: 11, Map: cc}, {Kind: Load, Time: 7, PID: 11, Map: libc},
		{Kind: Fork, Time: 8, PID: 12, Parent: 10}, // this one stays a shell
	}...)
	check := func(when string, pid uint32, comm, file string, maps ...symbol.Mapping) {
		t.Helper()
		if len(maps) == 0 {
			maps = []symbol.Mapping{}
		}
		if got := l.Code(pid); l.Comm(pid) != comm || l.File(pid) != file || (len(got) != len(maps) || len(got) > 0 && !reflect.DeepEqual(got, maps)) {
			t.Errorf("%s, %d = %q %q %v, want %q %q %v", when, pid, l.Comm(pid), l.File(pid), got, comm, file, maps)
		}
	}
	check("the shell", 10, "sh", "/bin/sh", sh, libc)
	check("the compiler, after its end", 11, "cc", "/usr/bin/cc", cc, libc)
	check("a copy of the shell", 12, "sh", "/bin/sh", sh, libc)
	check("nobody", 99, "", "")

	// The copy loads something where the shell's own code was, and the shell loads a library.
	other, more := code(0x1800, "/lib/other.so", 4), code(0x3000, "/lib/more.so", 5)
	read(200, Event{Kind: Load, Time: 110, PID: 12, Map: other}, Event{Kind: Load, Time: 111, PID: 10, Map: more}, Event{Kind: Comm, Time: 112, PID: 12, Comm: "worker"})
	check("the shell", 10, "sh", "/bin/sh", sh, more, libc)
	check("the copy", 12, "worker", "/bin/sh", other, libc)
	check("one reading after its end", 11, "cc", "/usr/bin/cc", cc, libc) // its last samples can come now
	read(300)
	check("two readings after its end", 11, "", "")
	check("the shell", 10, "sh", "/bin/sh", sh, more, libc)

	// One CPU was read a moment before the other: a program has loaded its file, but the report
	// that it is new comes with the next reading.
	read(400, Event{Kind: Exec, Time: 402, PID: 13, Comm: "ls"}, Event{Kind: Load, Time: 403, PID: 13, Map: cc})
	check("too early to say", 13, "", "")
	read(500, Event{Kind: Fork, Time: 401, PID: 13, Parent: 10})
	check("in the right order, and what it was before", 13, "ls", "/usr/bin/cc", cc, more, libc)
	read(600) // the last samples of the time before can come now
	check("one reading later", 13, "ls", "/usr/bin/cc", cc, more, libc)
	read(700)
	check("two readings later", 13, "ls", "/usr/bin/cc", cc)
}

// A process can run any number of programs one after another. The newest ones count.
func TestLogBefore(t *testing.T) {
	var l Log
	const all = 5 * maxBefore
	var events []Event
	for i := range uint64(all) {
		events = append(events, Event{Kind: Exec, Time: 10 * i, PID: 7, Comm: "x"}, Event{Kind: Load, Time: 10*i + 1, PID: 7, Map: code(0x10000*i, "/bin/x", i+1)})
	}
	l.records = func() ([]Event, uint64, uint64) { return events, 10 * all, 0 }
	l.Read()
	got := l.Code(7)
	if len(got) != 1+maxBefore || got[0].Inode != all-maxBefore || got[maxBefore].Inode != all {
		t.Errorf("%d pieces of code: %+v", len(got), got)
	}
	// What is older only counts where there is nothing newer.
	from := func(start, end uint64) symbol.Mapping { return symbol.Mapping{Start: start, End: end} }
	newer, older := []symbol.Mapping{from(10, 20), from(40, 50), from(60, 70)}, []symbol.Mapping{from(0, 10), from(12, 14), from(20, 30), from(30, 41), from(50, 60), from(65, 80), from(80, 90)}
	if got, want := fill(newer, older), []symbol.Mapping{from(0, 10), from(10, 20), from(20, 30), from(40, 50), from(50, 60), from(60, 70), from(80, 90)}; !reflect.DeepEqual(got, want) {
		t.Errorf("fill = %v, want %v", got, want)
	}
}

// One program can have any number of files, with any names. The agent keeps a part of them.
func TestLogLimits(t *testing.T) {
	var l Log
	events := []Event{{Kind: Exec, Time: 1, PID: 7, Comm: "x"}, {Kind: Load, Time: 1, PID: 7, Map: code(0x1000, "/tmp/\x1b[2Jx", 1)}}
	for i := range uint64(3 * maxCode) {
		events = append(events, Event{Kind: Load, Time: 2, PID: 7, Map: code(0x10000*(i+1), "/tmp/lib.so", 2)})
	}
	l.add(events, 3)
	if n := len(l.Code(7)); n != maxCode || l.File(7) != "/tmp/?[2Jx" {
		t.Errorf("%d pieces of code of %q", n, l.File(7))
	}
	l.add([]Event{{Kind: Load, Time: 4, PID: 7, Map: code(0x10000, "/tmp/new.so", 3)}}, 5) // in place of another one
	if got := l.Code(7)[1]; got.Path != "/tmp/new.so" {
		t.Errorf("what it loads where something was is not noted: %+v", got)
	}
}

func TestReadWithoutKernel(t *testing.T) {
	var l Log
	l.Read()
	l.Close()
	if l.Lost() != 0 || l.Comm(1) != "" {
		t.Error("the zero value knows something")
	}
	stopped := false
	l = Log{records: func() ([]Event, uint64, uint64) { return []Event{{Kind: Exec, PID: 5, Comm: "x"}}, 1, 3 }, stop: func() { stopped = true }}
	l.Read()
	l.Read()
	l.Close()
	if l.Lost() != 6 || l.Comm(5) != "x" || !stopped {
		t.Errorf("%v, stopped %v", &l, stopped)
	}
}

func TestAddRunning(t *testing.T) {
	const maps = "00400000-00401000 r-xp 00000000 08:01 7    /usr/bin/postgres\n00600000-00601000 rw-p 00000000 08:01 7    /usr/bin/postgres\n"
	var l Log
	err := l.addRunning(fstest.MapFS{
		"proc/20/comm": {Data: []byte("postgres\n")}, "proc/20/maps": {Data: []byte(maps)},
		"proc/20/exe": {Data: []byte("/usr/bin/postgres"), Mode: fs.ModeSymlink},
		"proc/2/comm": {Data: []byte("kthreadd\n")}, "proc/2/maps": {}, // the kernel's own, without a file
		"proc/21/maps": {}, // it has just ended
		"proc/uptime":  {}, "proc/sys/x": {},
	})
	if err != nil || len(l.programs) != 2 {
		t.Fatalf("%v, %v", &l, err)
	}
	l.add([]Event{{Kind: Fork, PID: 22, Parent: 20}, {Kind: Exit, PID: 22}, {Kind: Fork, PID: 23, Parent: 2}, {Kind: Comm, PID: 23, Comm: "kworker/1:0"}}, 1)
	if got := l.Code(22); l.Comm(22) != "postgres" || l.File(22) != "/usr/bin/postgres" || len(got) != 1 || got[0].End != 0x401000 || got[0].Path != "/usr/bin/postgres" {
		t.Errorf("a short copy of a running program: %q %q %v", l.Comm(22), l.File(22), got)
	}
	if l.Comm(23) != "kworker/1:0" || l.File(23) != "" {
		t.Errorf("a thread of the kernel: %q %q", l.Comm(23), l.File(23))
	}
	if err := l.addRunning(fstest.MapFS{}); err == nil {
		t.Error("no /proc and no error")
	}
}

// record builds one as the kernel does. The fields are uint32 and uint64, and a name.
func record(kind uint32, misc uint16, time uint64, fields ...any) []byte {
	var body []byte
	for _, f := range fields {
		switch f := f.(type) {
		case int:
			body = binary.LittleEndian.AppendUint32(body, uint32(f))
		case uint64:
			body = binary.LittleEndian.AppendUint64(body, f)
		case string:
			body = append(body, f...)
			body = append(body, make([]byte, 8-len(f)%8)...)
		}
	}
	b := binary.LittleEndian.AppendUint32(nil, kind)
	b = binary.LittleEndian.AppendUint16(b, misc)
	b = binary.LittleEndian.AppendUint16(b, uint16(16+len(body)))
	return binary.LittleEndian.AppendUint64(append(b, body...), time)
}

func records() []byte {
	b := record(recordFork, 0, 100, 41, 40, 41, 40, uint64(99))
	b = append(b, record(recordFork, 0, 101, 40, 40, 42, 40, uint64(99))...) // a thread
	b = append(b, record(recordComm, commExec, 102, 41, 41, "sha256sum")...)
	b = append(b, record(recordMap, 0, 103, 41, 41, uint64(0x5000), uint64(0x800), uint64(0x2000), 8, 17, uint64(1234), uint64(1), 5, 2, "/usr/bin/sha256sum")...)
	b = append(b, record(recordMap, 0, 104, 41, 41, uint64(0x9000), uint64(0x1000), uint64(0x9000), 0, 0, uint64(0), uint64(0), 5, 2, "//anon")...)
	b = append(b, record(recordComm, 0, 105, 40, 42, "io-thread")...)
	b = append(b, record(recordComm, 0, 106, 40, 40, "main\nname")...)
	b = append(b, record(recordLost, 0, 107, uint64(7), uint64(12))...)
	b = append(b, record(9, 0, 108, 1, 2, 3, 4)...) // not used here
	b = append(b, record(recordExit, 0, 109, 40, 1, 42, 40, uint64(99))...)
	return append(b, record(recordExit, 0, 110, 41, 40, 41, 40, uint64(99))...)
}

func TestParse(t *testing.T) {
	want := []Event{
		{Kind: Fork, Time: 100, PID: 41, Parent: 40},
		{Kind: Exec, Time: 102, PID: 41, Comm: "sha256sum"},
		{Kind: Load, Time: 103, PID: 41, Map: symbol.Mapping{Start: 0x5000, End: 0x5800, Perms: "r-xp", Offset: 0x2000, Dev: "08:11", Inode: 1234, Path: "/usr/bin/sha256sum"}},
		{Kind: Load, Time: 104, PID: 41, Map: symbol.Mapping{Start: 0x9000, End: 0xa000, Perms: "r-xp", Offset: 0x9000, Dev: "00:00"}},
		{Kind: Comm, Time: 106, PID: 40, Comm: symbol.Printable("main\nname")},
		{Kind: Exit, Time: 110, PID: 41},
	}
	got, lost := parse(records())
	if !reflect.DeepEqual(got, want) || lost != 12 {
		t.Errorf("lost %d, got\n%+v\nwant\n%+v", lost, got, want)
	}
	if strings.Contains(got[4].Comm, "\n") {
		t.Error("a name can break the line")
	}
}

func FuzzParse(f *testing.F) {
	all := records()
	f.Add(all)
	for _, n := range []int{0, 7, 15, 40, len(all) - 1} {
		f.Add(all[:n])
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		events, _ := parse(b)
		var l Log
		l.add(events, 1<<40)
		for _, e := range events {
			l.Code(e.PID)
		}
	})
}
