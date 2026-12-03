package symbol

import (
	"strings"
	"testing"
)

const sampleMaps = `00400000-0047e000 r-xp 00000000 fd:01 1234                               /opt/app/server
0047e000-00523000 r--p 0007e000 fd:01 1234                               /opt/app/server
55d0c3a00000-55d0c3a22000 r-xp 00002000 08:02 393218                     /usr/bin/my app
7f1e2c000000-7f1e2c001000 rwxp 00000000 00:00 0
7f1e2d000000-7f1e2d100000 r-xp 00010000 08:02 777                        /usr/lib/libold.so (deleted)
7ffd5b5f0000-7ffd5b5f2000 r-xp 00000000 00:00 0                          [vdso]
ffffffffff600000-ffffffffff601000 --xp 00000000 00:00 0                  [vsyscall]
`

func TestParseMaps(t *testing.T) {
	ms, err := ParseMaps(strings.NewReader(sampleMaps + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 7 {
		t.Fatalf("got %d mappings, want 7", len(ms))
	}
	first := Mapping{Start: 0x400000, End: 0x47e000, Perms: "r-xp", Offset: 0, Dev: "fd:01", Inode: 1234, Path: "/opt/app/server"}
	if ms[0] != first {
		t.Errorf("ms[0] = %+v, want %+v", ms[0], first)
	}
	if ms[2].Path != "/usr/bin/my app" || ms[2].Offset != 0x2000 {
		t.Errorf("path with space: %+v", ms[2])
	}
	if ms[3].Path != "" || ms[3].FileBacked() || !ms[3].Exec() {
		t.Errorf("anonymous: %+v", ms[3])
	}
	if !ms[4].Deleted() || ms[4].File() != "/usr/lib/libold.so" || !ms[4].FileBacked() {
		t.Errorf("deleted: %+v", ms[4])
	}
	if ms[5].FileBacked() || ms[5].Path != "[vdso]" {
		t.Errorf("vdso: %+v", ms[5])
	}
	if got := ms[2].FileOffset(0x55d0c3a00010); got != 0x2010 {
		t.Errorf("FileOffset = %#x, want 0x2010", got)
	}

	ex := ExecMappings(ms)
	if len(ex) != 6 { // drops the r--p data mapping only
		t.Fatalf("ExecMappings: got %d, want 6", len(ex))
	}
	for _, c := range []struct {
		addr  uint64
		start uint64
		ok    bool
	}{
		{0x400000, 0x400000, true},
		{0x47dfff, 0x400000, true},
		{0x47e000, 0, false}, // in the non-exec mapping, which was dropped
		{0x55d0c3a21fff, 0x55d0c3a00000, true},
		{0x3fffff, 0, false},
		{0x7fffffffffff, 0, false},
	} {
		m, ok := findMapping(ex, c.addr)
		if ok != c.ok || (ok && m.Start != c.start) {
			t.Errorf("findMapping(%#x) = %#x, %v; want %#x, %v", c.addr, m.Start, ok, c.start, c.ok)
		}
	}
}

func TestParseMapsErrors(t *testing.T) {
	bad := []string{
		"00400000-0047e000 r-xp 00000000 fd:01",          // too few fields
		"004000000047e000 r-xp 00000000 fd:01 1 /a",      // no dash
		"zz-0047e000 r-xp 00000000 fd:01 1 /a",           // bad start
		"00400000-zz r-xp 00000000 fd:01 1 /a",           // bad end
		"0047e000-00400000 r-xp 00000000 fd:01 1 /a",     // end before start
		"00400000-0047e000 r-xp offset fd:01 1 /a",       // bad offset
		"00400000-0047e000 r-xp 00000000 fd:01 inode /a", // bad inode
	}
	for _, line := range bad {
		if _, err := ParseMaps(strings.NewReader(line + "\n")); err == nil {
			t.Errorf("ParseMaps(%q): want error", line)
		}
	}
}
