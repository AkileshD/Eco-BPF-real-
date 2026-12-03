package symbol

import (
	"errors"
	"strings"
	"testing"
)

const sampleKallsyms = "ffffffff81000000 T _stext\n" +
	"ffffffff81001000 t do_one_initcall\n" +
	"ffffffff81002000 D some_data\n" + // data: skipped
	"ffffffff81003000 T schedule\n" +
	"ffffffff81004000 W weak_func\n" +
	"garbage line\n" +
	"nothex T bad_addr\n" +
	"ffffffffc0a00100 t e1000_clean\t[e1000e]\n" +
	"ffffffffc0a00000 t e1000_xmit_frame\t[e1000e]\n" // out of order on purpose

func TestKallsyms(t *testing.T) {
	k, err := ParseKallsyms(strings.NewReader(sampleKallsyms))
	if err != nil {
		t.Fatal(err)
	}
	if k.Len() != 6 {
		t.Fatalf("Len = %d, want 6 (%v)", k.Len(), k)
	}
	cases := []struct {
		addr      uint64
		name, mod string
		ok        bool
	}{
		{0xffffffff80ffffff, "", "", false},
		{0xffffffff81000000, "_stext", KernelModule, true},
		{0xffffffff81002010, "do_one_initcall", KernelModule, true}, // data symbol was dropped
		{0xffffffff81003abc, "schedule", KernelModule, true},
		{0xffffffff81004000, "weak_func", KernelModule, true},
		{0xffffffffc0a00050, "e1000_xmit_frame", "e1000e", true},
		{0xffffffffc0a00100, "e1000_clean", "e1000e", true},
	}
	for _, c := range cases {
		name, mod, ok := k.Lookup(c.addr)
		if name != c.name || mod != c.mod || ok != c.ok {
			t.Errorf("Lookup(%#x) = %q %q %v; want %q %q %v", c.addr, name, mod, ok, c.name, c.mod, c.ok)
		}
	}
}

func TestKallsymsRestricted(t *testing.T) {
	hidden := "0000000000000000 T _stext\n0000000000000000 t schedule\n"
	if _, err := ParseKallsyms(strings.NewReader(hidden)); !errors.Is(err, ErrKallsymsRestricted) {
		t.Errorf("err = %v, want ErrKallsymsRestricted", err)
	}
	k, err := ParseKallsyms(strings.NewReader(""))
	if err != nil || k.Len() != 0 {
		t.Errorf("empty: %v, %v", k, err)
	}
}
