package compare

import (
	"bufio"
	"fmt"
	"html"
	"io"
	"math"
	"unicode/utf8"

	"github.com/AkileshD/Eco-BPF-real-/internal/owner"
)

// Sizes of the picture, in pixels.
const (
	svgWidth    = 1200
	svgMargin   = 16
	svgGraph    = svgWidth - 2*svgMargin // the width of the run that used more
	svgRow      = 18                     // one level of calls
	svgLetter   = 6.7                    // one letter of a function's name
	svgSmallest = 2.0                    // narrower boxes are left out
)

// shade is one color of the picture. The sign says the same as the color, for readers
// who cannot tell red from green.
type shade struct{ color, sign, meaning string }

// label puts the sign in front of a name.
func (s shade) label(name string) string {
	if s.sign == "" {
		return name
	}
	return s.sign + " " + name
}

// The colors keep dark text readable, and each red differs from its green for red-green
// color blindness too (checked with a simulation: at least 8 apart in OKLab x 100).
var (
	gone  = shade{"#5acd6d", "−", "less than half, or gone"}
	less  = shade{"#98e3a0", "−", "uses less"}
	same  = shade{"#e7e7e7", "", "about the same (within 10%, or by chance)"}
	more  = shade{"#f98f87", "+", "uses more"}
	added = shade{"#f05653", "+", "more than double, or new"}
)

// shadeOf picks a function's color. Changes below the smallest count as none, and so do 10%
// of the function and everything that can be chance.
func shadeOf(e Energy, smallest float64) shade {
	kept := min(e.Before, e.After) / max(e.Before, e.After) // 0 if gone or new
	switch {
	case math.Abs(e.Change()) < smallest || kept > 0.9 || e.ByChance():
		return same
	case e.After < e.Before && kept < 0.5:
		return gone
	case e.After < e.Before:
		return less
	case kept < 0.5:
		return added
	}
	return more
}

// WriteSVG draws the two runs as flamegraphs, one under the other and to the same scale:
// a box is as wide as the energy of a function and all it calls, and the functions it
// calls are below it. The colors say how each function changed.
func WriteSVG(w io.Writer, d Diff, before, after string) error {
	unit, size := d.unit()
	p := &picture{Writer: bufio.NewWriter(w), diff: d, unit: unit, size: size}
	beforeRows := p.depth(d.Tree, Energy.before)
	afterRows := p.depth(d.Tree, Energy.after)

	const head, title = 104, 26
	y1 := head + title
	y2 := y1 + beforeRows*svgRow + 24 + title
	height := y2 + afterRows*svgRow + 40

	fmt.Fprintf(p, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" role="img" font-family="system-ui, -apple-system, 'Segoe UI', sans-serif">`+"\n", svgWidth, height)
	fmt.Fprintf(p, "<title>What changed in %s</title>\n", html.EscapeString(d.Name))
	fmt.Fprintf(p, `<rect width="%d" height="%d" fill="#ffffff"/>`+"\n", svgWidth, height)
	p.text(svgMargin, 32, 18, "#191919", d.Summary())
	p.text(svgMargin, 54, 13, "#666666", "Each box is a function, and the boxes under it are the functions it calls. A wider box used more energy. Both runs have the same scale. All numbers are estimates.")
	x := float64(svgMargin)
	for _, s := range []shade{gone, less, same, more, added} {
		fmt.Fprintf(p, `<rect x="%.0f" y="70" width="14" height="14" fill="%s"/>`, x, s.color)
		label := s.label(s.meaning)
		p.text(x+20, 82, 13, "#191919", label)
		x += 48 + svgLetter*float64(utf8.RuneCountInString(label))
	}
	p.run(y1, "Before: "+before, d.Before, Energy.before)
	p.run(y2, "After: "+after, d.After, Energy.after)
	fmt.Fprintln(p, "</svg>")
	return p.Flush()
}

func (e Energy) before() float64 { return e.Before }
func (e Energy) after() float64  { return e.After }

type picture struct {
	*bufio.Writer
	diff Diff
	unit string
	size float64
}

// width is how wide a box for this much energy is.
func (p *picture) width(energy float64) float64 {
	return svgGraph * energy / max(p.diff.Before, p.diff.After)
}

// depth counts the rows a run's graph needs.
func (p *picture) depth(n *Node, of func(Energy) float64) int {
	if p.width(of(n.Energy)) < svgSmallest {
		return 0
	}
	deepest := 0
	for _, c := range n.Callees {
		deepest = max(deepest, p.depth(c, of))
	}
	return 1 + deepest
}

// run draws one run's heading and graph.
func (p *picture) run(y int, name string, total float64, of func(Energy) float64) {
	p.text(svgMargin, y-8, 14, "#191919", fmt.Sprintf("%s (%.2f %s)", name, total/p.size, p.unit))
	p.box(p.diff.Tree, svgMargin, y, of)
}

// box draws a function and everything it calls. Its tooltip has the whole name and both
// numbers.
func (p *picture) box(n *Node, x float64, y int, of func(Energy) float64) {
	width := p.width(of(n.Energy))
	if width < svgSmallest {
		return
	}
	s := shadeOf(n.Energy, p.diff.smallest())
	change := signed(n.Change() / p.size)
	if n.Margin > 0 {
		change += fmt.Sprintf(" ± %.2f", n.Margin/p.size)
	}
	fmt.Fprintf(p, `<g><title>%s&#10;%s before, %s after (%s %s)</title><rect x="%.1f" y="%d" width="%.1f" height="%d" fill="%s"/>`,
		html.EscapeString(n.Name), amount(n.Before/p.size), amount(n.After/p.size), change, p.unit,
		x, y, max(width-1, 0.5), svgRow-1, s.color)
	if label := fit(s.label(owner.Short(n.Name)), width-8); label != "" {
		fmt.Fprintf(p, `<text x="%.1f" y="%d" font-size="11" font-family="ui-monospace, Menlo, Consolas, monospace" fill="#191919">%s</text>`,
			x+4, y+svgRow-6, html.EscapeString(label))
	}
	fmt.Fprintln(p, "</g>")
	for _, c := range n.Callees {
		p.box(c, x, y+svgRow, of)
		x += p.width(of(c.Energy))
	}
}

// fit shortens a name to the width of its box, or leaves it out.
func fit(name string, width float64) string {
	letters := []rune(name)
	room := int(width / svgLetter)
	if len(letters) <= room {
		return name
	}
	if room < 6 {
		return ""
	}
	return string(letters[:room-1]) + "…"
}

func (p *picture) text(x float64, y, size int, color, s string) {
	fmt.Fprintf(p, `<text x="%.0f" y="%d" font-size="%d" fill="%s">%s</text>`+"\n", x, y, size, color, html.EscapeString(s))
}
