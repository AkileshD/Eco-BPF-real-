package symbol

import "testing"

func TestPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"net/http.(*conn).serve":     "net/http.(*conn).serve",
		"größe µ 漢":                  "größe µ 漢",
		"\x1b]0;title\x07\x1b[2J":    "?]0;title??[2J",
		"a\r\nb\tc\u009b\u202e\xff.": "a??b?c???.",
	} {
		if got := Printable(in); got != want {
			t.Errorf("%q becomes %q, want %q", in, got, want)
		}
	}
}
