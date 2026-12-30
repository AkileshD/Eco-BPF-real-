package symbol

import (
	"strings"
	"unicode"
)

// Printable replaces what can't be printed. Names come from other programs, and anyone can
// ask a web server for any path. A terminal acts on some of the characters that can be in
// there: they can move the cursor, or change the title of the window.
func Printable(s string) string {
	i := 0
	for i < len(s) && s[i] >= ' ' && s[i] <= '~' {
		i++
	}
	if i == len(s) { // nearly always, so this has to be fast
		return s
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) && r != unicode.ReplacementChar {
			return r
		}
		return '?'
	}, s)
}
