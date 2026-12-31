package symbol

import (
	"strconv"
	"strings"
)

// readable turns a name that a C++ or Rust compiler has made up into the one in the source.
// Compilers write everything into it that tells two functions apart: _ZN4shop6BasketIiE3sumEi
// is sum(int) of the class Basket<int> in the namespace shop. The types are left out here:
// shop::Basket::sum. So all versions of a template count as one function, the one that somebody
// wrote. It is false for other names, and for those with a rule that isn't here (calculations in
// types, for example).
//
// The rules: https://itanium-cxx-abi.github.io/cxx-abi/abi.html#mangling. Each method of mangled
// reads one thing from the front of what is left of a name.
func readable(name string) (string, bool) {
	if strings.HasPrefix(name, "_R") {
		return readableRust(name)
	}
	m := mangled{left: name, steps: len(name)}
	if !m.next("_Z") {
		return "", false
	}
	if m.next("Th") || m.next("Tv") { // a small step on the way to a method: numbers, then the method
		m.left = m.left[strings.LastIndexByte(m.left[:m.run("0123456789n_")], '_')+1:]
	}
	full := m.name()
	if m.bad || full == "" || strings.Contains(full, earlier) {
		return "", false
	}
	if i := len(full) - len("::h0123456789abcdef"); i > 0 && strings.HasPrefix(full[i:], "::h") && strings.Trim(full[i+3:], "0123456789abcdef") == "" {
		// Rust: the last part is a number for the version, and signs are written as words.
		full = signs.Replace(strings.ReplaceAll("::"+full[:i], "::_$", "::$")[2:])
	}
	if i := strings.IndexByte(m.left, '.'); i >= 0 {
		full += piece(m.left[i:])
	}
	return full, true
}

// piece is what the compiler has added to a name because it has cut the function into pieces:
// .cold, .isra.0. Just a number is the linker's, and it is another one in each build.
func piece(ending string) string {
	if strings.Trim(ending, ".0123456789") == "" {
		return ""
	}
	return ending
}

var signs = strings.NewReplacer("$LT$", "<", "$GT$", ">", "$LP$", "(", "$RP$", ")", "$RF$", "&", "$BP$", "*", "$C$", ",", "$u20$", " ", "$u27$", "'",
	"$u5b$", "[", "$u5d$", "]", "$u7b$", "{", "$u7d$", "}", "..", "::")

// mangled is what is left of a name.
type mangled struct {
	left  string
	bad   bool // it doesn't follow the rules here
	depth int  // of types in types
	steps int  // that may still be taken
}

const (
	earlier  = "?" // a part that is said to be the same as an earlier one
	maxDepth = 100
)

// deeper is for a part that can have parts of its own; call what it returns when it is over. A
// file can be made to do harm, so a name can't go very deep, nor take more steps than it has
// letters. Real ones take half as many.
func (m *mangled) deeper() func() {
	m.depth++
	m.steps--
	m.bad = m.bad || m.depth > maxDepth || m.steps < 0
	return func() { m.depth-- }
}

// next reads s, if that comes next.
func (m *mangled) next(s string) bool {
	if m.bad || !strings.HasPrefix(m.left, s) {
		return false
	}
	m.left = m.left[len(s):]
	return true
}

// peek returns what comes after the next i characters, 0 at the end.
func (m *mangled) peek(i int) byte {
	if m.bad || i >= len(m.left) {
		return 0
	}
	return m.left[i]
}

func (m *mangled) skip(n int) {
	if m.bad = m.bad || n > len(m.left); !m.bad {
		m.left = m.left[n:]
	}
}

// run is how many of these characters come next.
func (m *mangled) run(of string) int { return len(m.left) - len(strings.TrimLeft(m.left, of)) }

// number reads an optional number and a _: none is the first one, 0 the second, and so on.
func (m *mangled) number() string {
	n, err := strconv.Atoi(m.left[:m.run("0123456789")])
	if m.skip(m.run("0123456789")); err != nil {
		n = -1
	}
	m.bad = !m.next("_")
	return strconv.Itoa(n + 2)
}

// text reads a word from the source with its length in front: 4shop.
func (m *mangled) text() string {
	digits := m.run("0123456789")
	n, err := strconv.Atoi(m.left[:digits])
	if err != nil || n > len(m.left)-digits {
		m.bad = true
		return ""
	}
	s := m.left[digits : digits+n]
	m.skip(digits + n)
	if strings.HasPrefix(s, "_GLOBAL__N") {
		return "(anonymous namespace)"
	}
	return s
}

// name reads the name of a function or a type, with everything that it is in.
func (m *mangled) name() string {
	defer m.deeper()()
	var parts []string
	switch {
	case m.next("N"):
		m.skip(m.run("rVKROH")) // const and the like
		for !m.bad && !m.next("E") {
			parts = m.part(parts)
		}
	case m.next("Z"): // it is in a function: that one's name and types come first
		parts = append(parts, m.name())
		m.list()
		if m.next("d") { // and there in a value that can be left out
			m.number()
		}
		parts = append(parts, m.name())
		if m.next("__") {
			m.number()
		} else if m.next("_") {
			m.skip(1)
		}
	default:
		if parts = m.part(parts); len(parts) == 1 && parts[0] == "std" {
			parts = m.part(parts)
		}
		if m.next("I") {
			m.list()
		}
	}
	return strings.Join(parts, "::")
}

// part reads one step of a name, and adds it to the steps before.
func (m *mangled) part(parts []string) []string {
	s, class := "", ""
	if len(parts) > 0 {
		class = parts[len(parts)-1]
		class = class[strings.LastIndexByte(class, ':')+1:] // std::string has two
	}
	m.next("L") // only its own file can use it
	switch c := m.peek(0); {
	case '0' <= c && c <= '9':
		s = m.text()
	case m.next("I"):
		m.list()
		return parts
	case m.next("M"): // in the value of a field
		return parts
	case m.next("St"):
		s = "std"
	case c == 'S' || c == 'T':
		s = m.typ()
	case m.next("CI"): // a constructor that it has from another class
		m.skip(1)
		m.typ()
		s = class
	case c == 'C':
		m.skip(2)
		s = class
	case c == 'D' && m.peek(1) <= '9':
		m.skip(2)
		s = "~" + class
	case m.next("Ul"):
		m.list()
		s = "{lambda#" + m.number() + "}"
	case m.next("Ut"):
		s = "{unnamed#" + m.number() + "}"
	case m.next("cv"):
		if s = m.typ(); strings.Contains(s, earlier) {
			s = "type"
		}
		s = "operator " + s[strings.LastIndexByte(s, ':')+1:]
	case m.next("li"):
		s = `operator""` + m.text()
	default:
		op := operators[m.left[:min(2, len(m.left))]]
		m.bad = m.bad || op == ""
		m.skip(2)
		s = "operator" + op
	}
	for m.next("B") { // a mark for a version of the library, such as cxx11
		m.text()
	}
	return append(parts, s)
}

var operators = map[string]string{
	"nw": " new", "na": " new[]", "dl": " delete", "da": " delete[]", "aw": " co_await", "cl": "()", "ix": "[]", "pt": "->", "pm": "->*", "cm": ",",
	"ps": "+", "ng": "-", "ad": "&", "de": "*", "co": "~", "pl": "+", "mi": "-", "ml": "*", "dv": "/", "rm": "%", "an": "&", "or": "|", "eo": "^", "ls": "<<", "rs": ">>",
	"aS": "=", "pL": "+=", "mI": "-=", "mL": "*=", "dV": "/=", "rM": "%=", "aN": "&=", "oR": "|=", "eO": "^=", "lS": "<<=", "rS": ">>=", "pp": "++", "mm": "--",
	"eq": "==", "ne": "!=", "lt": "<", "gt": ">", "le": "<=", "ge": ">=", "ss": "<=>", "nt": "!", "aa": "&&", "oo": "||",
}

// types are those that are written as one letter.
var types = map[byte]string{
	'v': "void", 'b': "bool", 'c': "char", 'a': "signed char", 'h': "unsigned char", 's': "short", 't': "unsigned short", 'i': "int", 'j': "unsigned int", 'l': "long",
	'm': "unsigned long", 'x': "long long", 'y': "unsigned long long", 'n': "__int128", 'o': "unsigned __int128", 'f': "float", 'd': "double", 'e': "long double",
	'g': "__float128", 'w': "wchar_t", 'z': "...",
}

// std are the types of C++ itself that have a short form.
var std = map[byte]string{'a': "std::allocator", 'b': "std::basic_string", 's': "std::string", 'i': "std::istream", 'o': "std::ostream", 'd': "std::iostream"}

// typ reads a type and returns its name, if that is a simple one.
func (m *mangled) typ() string {
	defer m.deeper()()
	c, name := m.peek(0), ""
	switch {
	case types[c] != "":
		m.skip(1)
		return types[c]
	case m.next("P"):
		return m.typ() + "*"
	case m.next("K"), m.next("V"), m.next("Dp"), m.next("Do"): // const and the like
		return m.typ()
	case m.next("R"), m.next("O"):
		if m.peek(0) == 'E' { // at the end of a function's types: which objects it is for
			return ""
		}
		return m.typ() + "&"
	case m.next("F"): // a function
		m.list()
		return earlier
	case m.next("M"): // a member of a class
		m.typ()
		return m.typ()
	case m.next("A"), m.next("Dv"): // so many of them
		m.number()
		return m.typ()
	case m.next("u"):
		return m.text()
	case c == 'S' && std[m.peek(1)] != "":
		name = std[m.peek(1)]
		m.skip(2)
	case m.next("T"), c == 'S' && m.peek(1) != 't' && m.next("S"): // T0_, S1A_
		name = earlier
		m.skip(m.run("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"))
		m.bad = !m.next("_")
	case c == 'D' && strings.IndexByte("nacdefhisu", m.peek(1)) >= 0: // rare ones, such as char8_t
		m.skip(2)
		return earlier
	default:
		return m.name()
	}
	if m.next("I") {
		m.list()
	}
	return name
}

// list reads the types of a function, or what a template is used with, up to the E after them.
func (m *mangled) list() {
	for open := 1; open > 0 && !m.bad; {
		switch {
		case m.next("E"):
			open--
		case m.next("J"): // any number of them, with an E of their own
			open++
		case m.next("L_Z"): // a function: its name, its types and an E
			m.name()
			open++
		case m.next("L"): // a value: its type and digits
			m.typ()
			m.skip(m.run("0123456789abcdefn"))
			m.bad = !m.next("E")
		case m.next("Tn"), m.next("Ty"): // what kind of thing comes next
		default:
			m.typ()
		}
	}
}
