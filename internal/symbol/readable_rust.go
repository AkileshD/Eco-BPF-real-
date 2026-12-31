package symbol

import (
	"regexp"
	"strconv"
	"strings"
)

// rustName is what is left of a name that a new Rust compiler has made up: _RNvMNtC4shop4shopNtB2_6Basket3sum
// is the function sum of the type Basket in the module shop of the crate shop. (Old compilers
// used C++'s rules, see readable.go.) What a generic function is used with is left out here too.
//
// The rules: https://doc.rust-lang.org/rustc/symbol-mangling/v0.html.
type rustName struct {
	mangled
	all    string // the name from its start: a part can be the same as an earlier one, at place 12
	inside bool   // of a method that Rust's own library has for any type
	hidden bool   // what is read now is not shown
}

// rustLibrary are the crates that come with Rust.
var rustLibrary = regexp.MustCompile(`^(std|core|alloc)(::|$)`)

func readableRust(name string) (string, bool) {
	m := rustName{mangled: mangled{left: name, steps: len(name)}}
	if !m.next("_R") {
		return "", false
	}
	m.all = m.left
	full := m.path()
	if c := m.peek(0); 'A' <= c && c <= 'Z' {
		m.path() // the crate that needed this version of the function
	}
	if m.bad || m.left != "" && m.left[0] != '.' {
		return "", false
	}
	return full + piece(m.left), true
}

// path reads the name of a function, a type or a trait, with everything that it is in.
func (m *rustName) path() string {
	defer m.deeper()()
	switch kind := m.letter(); kind {
	case 'C': // a crate
		name, _ := m.word()
		return name
	case 'N': // something in something else
		space, in := m.letter(), m.path()
		name, n := m.word()
		if made := rustMade[space]; made != "" {
			name = "{" + strings.TrimSuffix(made+":"+name, ":") + "#" + strconv.Itoa(n) + "}"
		}
		if name == "" { // what makes a value of the type
			return in
		}
		return in + "::" + name
	case 'I': // something that is used with these types and values
		name := m.path()
		m.hide(func() {
			for !m.bad && !m.next("E") {
				switch {
				case m.next("L"):
					m.number62()
				case m.next("K"):
					m.value()
				default:
					m.typ()
				}
			}
		})
		return name
	case 'M', 'X': // the methods of a type, or of a trait for a type
		m.crateNumber()
		defer func(before bool) { m.inside = before }(m.inside)
		m.inside = rustLibrary.MatchString(m.path())
		name := m.typ()
		switch {
		case kind == 'X':
			return "<" + name + " as " + m.path() + ">"
		case !strings.Contains(name, "::") || strings.ContainsAny(name, "&*[( "):
			return "<" + name + ">"
		}
		return name
	case 'Y': // the methods that a trait has for all types, and one of these
		m.hide(func() { m.typ() })
		return m.path()
	case 'B':
		return m.again(m.path)
	}
	m.bad = true
	return ""
}

// hide reads something that is not shown.
func (m *rustName) hide(read func()) {
	before := m.hidden
	m.hidden = true
	read()
	m.hidden = before
}

// rustMade are the kinds of functions without a name.
var rustMade = map[byte]string{'C': "closure", 'K': "const", 'S': "shim"}

// rustTypes are those that are written as one letter.
var rustTypes = map[byte]string{
	'b': "bool", 'c': "char", 'e': "str", 'u': "()", 'a': "i8", 's': "i16", 'l': "i32", 'x': "i64", 'n': "i128", 'i': "isize",
	'h': "u8", 't': "u16", 'm': "u32", 'y': "u64", 'o': "u128", 'j': "usize", 'f': "f32", 'd': "f64", 'z': "!", 'p': "_", 'v': "...",
}

// typ reads a type.
func (m *rustName) typ() string {
	defer m.deeper()()
	c := m.peek(0)
	if name := rustTypes[c]; name != "" {
		m.skip(1)
		return name
	}
	switch {
	case m.next("R"), m.next("Q"), m.next("P"), m.next("O"):
		if m.next("L") { // how long it lives
			m.number62()
		}
		return map[byte]string{'R': "&", 'Q': "&mut ", 'P': "*const ", 'O': "*mut "}[c] + m.typ()
	case m.next("S"):
		return "[" + m.typ() + "]"
	case m.next("A"):
		return "[" + m.typ() + "; " + m.value() + "]"
	case m.next("T"):
		return "(" + m.types() + ")"
	case m.next("F"):
		m.binder()
		m.next("U")
		if m.next("K") && !m.next("C") { // called like a function of another language
			m.word()
		}
		name := "fn(" + m.types() + ")"
		if result := m.typ(); result != "()" {
			name += " -> " + result
		}
		return name
	case m.next("D"): // anything that has these traits
		m.binder()
		var traits []string
		for !m.bad && !m.next("E") {
			traits = append(traits, m.path())
			for m.next("p") {
				m.word()
				m.typ()
			}
		}
		m.bad = !m.next("L")
		m.number62()
		return "dyn " + strings.Join(traits, " + ")
	case m.next("B"):
		return m.again(m.typ)
	}
	name := m.path()
	if m.inside && !rustLibrary.MatchString(strings.TrimPrefix(name, "<")) {
		return "_" // Rust's library can't know it, so the method is one for any type
	}
	return name
}

func (m *rustName) types() string {
	var all []string
	for !m.bad && !m.next("E") {
		all = append(all, m.typ())
	}
	return strings.Join(all, ", ")
}

// value reads a value, and returns it if it is a length.
func (m *rustName) value() string {
	defer m.deeper()()
	switch c := m.letter(); c {
	case 'p': // any
	case 'B':
		return m.again(m.value)
	case 'R', 'Q':
		m.value()
	case 'A', 'T':
		for !m.bad && !m.next("E") {
			m.value()
		}
	case 'V': // of a type of its own, with or without values in it
		m.path()
		if m.next("U") {
			break
		}
		named := m.next("S")
		m.bad = !named && !m.next("T")
		for !m.bad && !m.next("E") {
			if named {
				m.word()
			}
			m.value()
		}
	default: // its type, and the value with digits up to f
		m.next("n")
		digits := m.run("0123456789abcdef")
		n, err := strconv.ParseUint(m.left[:digits], 16, 64)
		m.skip(digits)
		m.bad = !m.next("_") || rustTypes[c] == ""
		if c == 'j' && err == nil {
			return strconv.FormatUint(n, 10)
		}
	}
	return "_"
}

// again reads a part that is the same as an earlier one, by its place.
func (m *rustName) again(read func() string) string {
	here := len(m.all) - len(m.left) - 1
	place := m.number62()
	after := m.left
	if m.bad = m.bad || place >= here; m.bad || m.hidden {
		return ""
	}
	m.left = m.all[place:]
	name := read()
	m.left = after
	return name
}

// word reads a word from the source, and which one it is of those with the same name.
func (m *rustName) word() (word string, n int) {
	n = m.crateNumber()
	m.next("u") // with letters that are not in ASCII, written in a way of its own
	size := 0
	if !m.next("0") { // digits after a 0 belong to the next word
		digits := m.run("0123456789")
		size, _ = strconv.Atoi(m.left[:digits])
		m.bad = m.bad || size == 0
		m.skip(digits)
	}
	m.next("_")
	if m.bad = m.bad || size > len(m.left); m.bad {
		return "", 0
	}
	word = m.left[:size]
	m.skip(size)
	return word, n
}

func (m *rustName) crateNumber() int {
	if m.next("s") {
		return m.number62() + 1
	}
	return 0
}

func (m *rustName) binder() {
	if m.next("G") {
		m.number62()
	}
}

// number62 reads a number in the digits 0-9, a-z and A-Z, up to a _: none is 0, 0 is 1, and so on.
func (m *rustName) number62() int {
	n, digits := 0, m.run("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
	for _, c := range []byte(m.left[:digits]) {
		switch {
		case c <= '9':
			c -= '0'
		case c >= 'a':
			c -= 'a' - 10
		default:
			c -= 'A' - 36
		}
		n = min(n, 1<<40)*62 + int(c)
	}
	m.skip(digits)
	m.bad = !m.next("_")
	return n + min(digits, 1)
}

func (m *mangled) letter() byte {
	c := m.peek(0)
	m.skip(1)
	return c
}
