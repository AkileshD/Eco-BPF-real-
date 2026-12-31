package sampler

import (
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AkileshD/Eco-BPF-real-/internal/attrib"
	"github.com/AkileshD/Eco-BPF-real-/internal/gohttp"
)

func chars(s string, size int) []int8 {
	out := make([]int8, size)
	for i := range min(len(s), size) {
		out[i] = int8(s[i])
	}
	return out
}

func TestText(t *testing.T) {
	for in, want := range map[string]string{
		"/cart":                "/cart",
		"/கல்லூரி":             "/கல்லூரி",
		"/a\x00rest":           "/a",
		"/\x1b[31mred\r\n\xff": "/?[31mred???",
		"":                     "",
	} {
		if got := text(chars(in, 32)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if got := text(chars("GET", 3)); got != "GET" { // no zero at the end
		t.Error(got)
	}
}

func TestNames(t *testing.T) {
	n := names{}
	sample := func(tgid, tag uint32) Record { return Record{Sample: attrib.Sample{TGID: tgid, Tag: tag, Weight: 1}} }
	cart := gohttp.Request{TGID: 7, Tag: 50, Method: "GET", Host: "shop", Path: "/cart", Count: 3}
	login := gohttp.Request{TGID: 7, Tag: 60, Method: "POST", Host: "shop", Path: "/login", Count: 1}
	got := n.requests([]Record{sample(7, 50), sample(7, 50), sample(7, 0), sample(9, 0)}, []gohttp.Request{login, cart})
	if want := []gohttp.Request{cart, login}; !reflect.DeepEqual(got, want) {
		t.Errorf("first interval: %+v", got)
	}

	// The next interval still has samples of the cart, but no new request for it.
	cart.Count = 0
	got = n.requests([]Record{sample(7, 50), sample(7, tagOther), sample(8, tagOther), sample(7, 99)}, nil)
	want := []gohttp.Request{cart, {TGID: 7, Tag: tagOther, Other: true}, {TGID: 7, Tag: 99, Other: true}, {TGID: 8, Tag: tagOther, Other: true}}
	slices.SortFunc(got[:3], func(a, b gohttp.Request) int { return int(a.TGID*1000+a.Tag) - int(b.TGID*1000+b.Tag) })
	slices.SortFunc(want[1:], func(a, b gohttp.Request) int { return int(a.TGID*1000+a.Tag) - int(b.TGID*1000+b.Tag) })
	if len(got) != 4 || !slices.Contains(got, cart) || !slices.Contains(got, want[1]) || !slices.Contains(got, want[2]) || !slices.Contains(got, want[3]) {
		t.Errorf("second interval: %+v", got)
	}

	// Many different requests don't stay in memory for good.
	for i := range uint32(3 * maxNames) {
		n.requests([]Record{sample(7, 50)}, []gohttp.Request{{TGID: 7, Tag: 1000 + i, Path: fmt.Sprint(i)}})
	}
	if len(n) > maxNames+1 {
		t.Errorf("%d names are kept, want at most %d", len(n), maxNames)
	}
	if got := n.requests([]Record{sample(7, 0)}, nil); got == nil || len(got) != 0 {
		t.Errorf("nobody asked for anything: %#v, want an empty list", got)
	}
	if got := n.requests([]Record{sample(7, 50)}, nil); len(got) != 1 || got[0].Path != "/cart" {
		t.Errorf("a request in use was forgotten: %+v", got)
	}
}

// fakeOS runs made-up programs.
type fakeOS struct {
	runs    map[uint32]string // pid -> program
	becomes map[uint32]string // what it runs as soon as somebody looks into its file
	log     []string
	probes  map[string]int
	servers map[uint32]uint32 // what the kernel part knows: pid -> number
}

func (f *fakeOS) file(pid uint32) (fileID, error) {
	name, ok := f.runs[pid]
	if !ok {
		return fileID{}, errors.New("no such process")
	}
	return fileID{path: name}, nil
}

func (f *fakeOS) probe(pid uint32, id fileID) (gohttp.Server, io.Closer, error) {
	if next, ok := f.becomes[pid]; ok { // right now
		f.runs[pid] = next
		delete(f.becomes, pid)
	}
	name := f.runs[pid]
	if name != id.path {
		return gohttp.Server{}, nil, errOther
	}
	f.log = append(f.log, "probe "+name)
	var s gohttp.Server
	switch {
	case strings.HasPrefix(name, "future"):
		return s, nil, errors.New("built with go9.9")
	case strings.HasPrefix(name, "server"):
		s = gohttp.Server{Entry: 0x100, Answers: []uint64{0x200}}
	case name == "locked":
		return s, nil, errors.New("operation not permitted")
	case name == "profiled":
		s = gohttp.Server{Entry: 0x100}
	default:
		return s, nil, gohttp.ErrNotServer
	}
	f.probes[name]++
	return s, fakeProbe{f, name}, nil
}

type fakeProbe struct {
	os   *fakeOS
	name string
}

func (p fakeProbe) Close() error { p.os.probes[p.name]--; return nil }

func (f *fakeOS) tell(pid, number uint32, _ gohttp.Server) error { f.servers[pid] = number; return nil }
func (f *fakeOS) forget(pid uint32) error                        { delete(f.servers, pid); return nil }

func TestFollower(t *testing.T) {
	sys := &fakeOS{runs: map[uint32]string{1: "init", 7: "server", 8: "server", 9: "future", 10: "locked"}, probes: map[string]int{}, servers: map[uint32]uint32{}}
	var warnings []string
	f := newFollower(sys, false, func(s string) { warnings = append(warnings, s) })
	check := func(what string, active []uint32, probes, otherProbes, servers int) {
		t.Helper()
		f.update(active)
		if sys.probes["server"] != probes || sys.probes["server2"] != otherProbes || len(sys.servers) != servers {
			t.Errorf("%s: probes %v, servers %v", what, sys.probes, sys.servers)
		}
	}

	check("two processes of one program share a probe", []uint32{1, 7, 8, 9, 10, 99}, 1, 0, 2)
	check("nothing is looked at twice", []uint32{1, 7, 8, 9, 10}, 1, 0, 2)
	if len(sys.log) != 4 {
		t.Errorf("looked into %v, want each of the four programs once", sys.log)
	}
	if len(warnings) != 2 || !strings.Contains(warnings[0], "future are not told apart: built with go9.9") || !strings.Contains(warnings[1], "not permitted") {
		t.Errorf("warnings: %q", warnings)
	}
	if sys.servers[7] == sys.servers[8] {
		t.Errorf("two processes have the same number: %v", sys.servers)
	}

	first := sys.servers[7]
	sys.runs[7] = "server2" // the same pid runs a new version
	check("a new version", []uint32{7}, 1, 1, 2)
	if sys.servers[7] == first {
		t.Error("the new version has the old number, so it would inherit old goroutines")
	}
	delete(sys.runs, 8)
	check("the last process of a program ends without another sample", []uint32{7}, 0, 1, 1)
	sys.runs[1] = "server" // a shell that turns into the server
	check("a process becomes a server", []uint32{1}, 1, 1, 2)
	// One that starts another program between two looks gets no probe for the first one, and
	// nobody remembers that the first one is no server.
	sys.runs[20], sys.becomes = "server3", map[uint32]string{20: "init"}
	check("a process is quicker", []uint32{1, 20}, 1, 1, 2)
	sys.runs[21] = "server3"
	check("another one runs that program", []uint32{1, 20, 21}, 1, 1, 3)
	if sys.probes["server3"] != 1 {
		t.Errorf("no probe in a server that somebody has left before: %v", sys.probes)
	}
	// The same for one that ends in that moment. It gets no warning either.
	sys.runs[22], sys.becomes = "server4", map[uint32]string{22: ""}
	check("a process ends right away", []uint32{1, 20, 21, 22}, 1, 1, 3)
	sys.runs[23] = "server4"
	check("the next one of that program", []uint32{1, 20, 21, 23}, 1, 1, 4)
	if sys.probes["server4"] != 1 || len(warnings) != 2 {
		t.Errorf("no probe in a server whose first process was quick: %v, warnings %q", sys.probes, warnings)
	}
	f.close()
	if sys.probes["server"] != 0 || sys.probes["server2"] != 0 || len(sys.servers) != 0 {
		t.Errorf("after close: probes %v, servers %v", sys.probes, sys.servers)
	}
}

// Only who asks for an X-ray is told that a server can't have one.
func TestFollowerXray(t *testing.T) {
	for _, xray := range []bool{false, true} {
		sys := &fakeOS{runs: map[uint32]string{7: "server", 8: "profiled", 9: "profiled"}, probes: map[string]int{}, servers: map[uint32]uint32{}}
		var warnings []string
		f := newFollower(sys, xray, func(s string) { warnings = append(warnings, s) })
		f.update([]uint32{7, 8, 9})
		if len(sys.servers) != 3 || sys.probes["profiled"] != 1 {
			t.Errorf("xray %v: its requests can still be told apart: probes %v, servers %v", xray, sys.probes, sys.servers)
		}
		if want := map[bool]int{true: 1}[xray]; len(warnings) != want || want == 1 && !strings.Contains(warnings[0], "no X-ray of the requests of profiled") {
			t.Errorf("xray %v: warnings %q", xray, warnings)
		}
	}
}
