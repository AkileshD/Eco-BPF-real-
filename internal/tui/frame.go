package tui

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

const (
	keep      = 300 // intervals to keep for the graph, as many as the agent has
	maxRows   = 60  // rows to ask for: more than fit into most windows
	graphRows = 4
	axis      = 9 // columns left of the graph
	minWidth  = 44
	minHeight = 8
)

// view is what the picture shows.
type view struct {
	o      Options
	last   news // the last good answer
	past   []api.Interval
	newAt  time.Time // when there was last something new
	err    error     // why the last question got no answer
	paused bool      // only for the last line: Run doesn't bring anything new then
	kind   int       // which list: functions, services or pages
}

// press shows the list that a key stands for.
func (v *view) press(key string) {
	for kind, w := range words {
		if key == w.key || key == strings.ToUpper(w.key) {
			v.kind = kind
		}
	}
}

// take adds what the agent said.
func (v *view) take(n news) {
	if v.err = n.err; n.err != nil {
		return
	}
	if n.again {
		v.past = nil
	}
	if len(n.intervals) > 0 || v.newAt.IsZero() {
		v.newAt = n.at
	}
	v.past = append(v.past, n.intervals...)
	v.past = v.past[max(0, len(v.past)-keep):]
	v.last = n
}

// Styles are the numbers of an escape code. The terminal's own theme picks the colors.
const (
	normal = ""
	bold   = "1"
	dim    = "2"
	energy = "33"
	alarm  = "1;31"
)

// line is one line of the picture. It counts what can be seen, because escape codes take
// no room, and cuts what doesn't fit.
type line struct {
	strings.Builder
	o    *Options
	used int
	max  int
}

func (l *line) put(style, format string, args ...any) *line {
	s := fmt.Sprintf(format, args...)
	if l.o.ASCII {
		s = ascii.Replace(s)
	}
	if r := []rune(s); len(r) > l.max-l.used {
		s = string(r[:l.max-l.used])
	}
	l.used += utf8.RuneCountInString(s)
	switch {
	case l.o.Plain && style == energy:
		style = normal
	case l.o.Plain && style == alarm:
		style = bold
	}
	if style == normal || s == "" {
		l.WriteString(s)
	} else {
		l.WriteString("\x1b[" + style + "m" + s + "\x1b[0m")
	}
	return l
}

// at goes on at a column.
func (l *line) at(column int) *line {
	return l.put(normal, "%s", strings.Repeat(" ", max(0, column-l.used)))
}

// fit puts the text only if there is room for all of it.
func (l *line) fit(style, format string, args ...any) *line {
	if s := fmt.Sprintf(format, args...); l.used+utf8.RuneCountInString(s) <= l.max {
		l.put(style, "%s", s)
	}
	return l
}

// right puts the text at the end of the line, if there is room for it.
func (l *line) right(style, format string, args ...any) *line {
	s := fmt.Sprintf(format, args...)
	if at := l.max - 1 - utf8.RuneCountInString(s); at > l.used {
		l.at(at).put(style, "%s", s)
	}
	return l
}

var ascii = strings.NewReplacer("±", "+-", "…", "~",
	"▁", ".", "▂", ".", "▃", ":", "▄", ":", "▅", "#", "▆", "#", "▇", "#", "█", "#", // the graph
	"▏", ".", "▎", ".", "▍", ".", "▌", "#", "▋", "#", "▊", "#", "▉", "#") // the bars

// name makes the name of a program or function safe for a terminal, which acts on some
// characters. Letters that take two columns are replaced too, so that the columns fit.
func name(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r >= 0x300 && (r < 0x370 || r >= 0x590) {
			return '?'
		}
		return r
	}, symbol.Printable(s))
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// wrap breaks a text into lines of at most n characters, between two words if it can.
func wrap(text string, n int) (lines []string) {
	last := ""
	for _, word := range strings.Fields(text) {
		if last != "" && utf8.RuneCountInString(last+" "+word) > n {
			lines, last = append(lines, last), ""
		}
		last = strings.TrimSpace(last + " " + word)
	}
	return append(lines, last)
}

// frame is the whole picture, for a window of this size.
func (v *view) frame(width, height int) string {
	var lines []*line
	add := func() *line {
		l := &line{o: &v.o, max: width}
		lines = append(lines, l)
		return l
	}
	if width < minWidth || height < minHeight {
		add().put(normal, "Make this window")
		add().put(normal, "bigger, please.")
		return draw(lines, height)
	}

	h, from := v.last.health, "MOCK watts, not real"
	style := alarm
	if h.Source != "mock" {
		style, from = dim, "watts from RAPL, "+name(h.Source, 12)
	}
	add().put(bold, " EcoBPF").put(normal, "  %s", name(h.Node, width-12-utf8.RuneCountInString(from))).right(style, "%s", from)
	v.now(add())
	v.trouble(add())

	if height >= 18 {
		v.graph(add, width)
		add()
	}

	// The list gets what is left, without the last line.
	list := v.last.lists[v.kind]
	seconds := list.window.To.Sub(list.window.From).Seconds()
	title := add().put(bold, " ESTIMATED watts per %s", words[v.kind].one)
	switch {
	case list.note != "":
		add()
		for _, text := range wrap(name(list.note, 400), width-2) {
			add().put(normal, " %s", text)
		}
	case len(v.past) > 0 && seconds > 0:
		title.put(normal, ", last %.0f s", seconds)
		if v.o.Comm != "" {
			title.put(normal, ", only %s", name(v.o.Comm, 15))
		}
		title.right(normal, "%.1f W", list.window.ShownJ/seconds)
		v.list(add, height-len(lines)-1, seconds)
	}

	for len(lines) < height-1 {
		add()
	}
	foot := add()
	if v.paused {
		foot.put(alarm, " paused").put(normal, "  space goes on   q quits")
	} else {
		foot.put(dim, " q quits   space pauses")
	}
	for kind, w := range words {
		if kind != v.kind {
			foot.fit(dim, "   %s %s", w.key, w.many)
		}
	}
	foot.right(dim, "%s", v.newAt.Format("15:04:05"))
	return draw(lines, height)
}

// draw writes the lines over the old picture, so that nothing flickers.
func draw(lines []*line, height int) string {
	var b strings.Builder
	b.WriteString("\x1b[H")
	for i, l := range lines[:min(len(lines), height)] {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString(l.String() + "\x1b[K")
	}
	return b.String() + "\x1b[J"
}

// now is the line with the watts of the newest interval.
func (v *view) now(l *line) {
	if len(v.past) == 0 {
		l.put(normal, " The agent has just started. The first numbers come in a moment.")
		return
	}
	i := v.past[len(v.past)-1]
	seconds := float64(i.IntervalMS) / 1000
	if i.IdleWatts == 0 {
		l.put(bold, " %.1f W", i.PackageJ/seconds).put(normal, " %s", v.when())
		l.fit(dim, "   with idle, which is not known: ecobpf calibrate")
		return
	}
	l.put(bold, " %.1f W", i.ActiveJ/seconds).put(normal, " above idle %s", v.when())
	l.fit(dim, "   %.1f W in all, idle is %.1f W", i.PackageJ/seconds, i.IdleWatts)
}

// when is the time of the newest watts.
func (v *view) when() string {
	if v.err != nil || v.paused || v.stale() {
		return "at " + v.newAt.Format("15:04:05")
	}
	return "now"
}

// stale says that the agent answers but has nothing new.
func (v *view) stale() bool {
	limit := 5*time.Second + 3*time.Duration(v.last.health.IntervalMS)*time.Millisecond
	return len(v.past) > 0 && v.last.at.Sub(v.newAt) > limit
}

// trouble is empty when all is well.
func (v *view) trouble(l *line) {
	switch since := v.newAt.Format("15:04:05"); {
	case v.err != nil:
		l.put(alarm, " THE AGENT DOES NOT ANSWER").put(normal, " since %s. Trying again: %s", since, name(v.o.Agent, 60))
	case v.stale():
		l.put(alarm, " NOTHING NEW").put(normal, " since %s, but the agent answers. Look at its messages.", since)
	}
}

// graph shows the watts above idle, a column for each second.
func (v *view) graph(add func() *line, width int) {
	columns := min(width-axis-1, keep)
	watts := make([]float64, columns)
	most := 0.0
	for c := range watts {
		watts[c] = v.watts(columns - c)
		most = max(most, watts[c])
	}
	top := scale(most)
	for r := graphRows - 1; r >= 0; r-- {
		l := add()
		switch r {
		case graphRows - 1:
			l.put(dim, "%5g W", top)
		case 0:
			l.put(dim, "    0 W")
		}
		l.at(axis)
		var b strings.Builder
		for _, w := range watts {
			b.WriteRune(block(w/top*graphRows - float64(r)))
		}
		l.put(energy, "%s", b.String())
	}
	add().at(axis).put(dim, "%d s before", columns).right(dim, "%s", v.when())
}

// watts is the average above idle of one second. The newest second is 1.
func (v *view) watts(ago int) float64 {
	if len(v.past) == 0 {
		return 0
	}
	from := v.past[len(v.past)-1].Time.Add(-time.Duration(ago) * time.Second)
	to := from.Add(time.Second)
	joules, seconds := 0.0, 0.0
	for _, i := range v.past {
		length := time.Duration(i.IntervalMS) * time.Millisecond
		begin, end := i.Time.Add(-length), i.Time
		if begin.Before(from) {
			begin = from
		}
		if end.After(to) {
			end = to
		}
		if part := end.Sub(begin); part > 0 && length > 0 {
			joules += i.ActiveJ * float64(part) / float64(length)
			seconds += part.Seconds()
		}
	}
	if seconds == 0 {
		return 0
	}
	return joules / seconds
}

// scale is a round number that is at least w.
func scale(w float64) float64 {
	if w <= 0 {
		return 1
	}
	ten := math.Pow(10, math.Floor(math.Log10(w)))
	for _, n := range []float64{1, 1.5, 2, 3, 4, 5, 6, 8} {
		if w <= n*ten {
			return n * ten
		}
	}
	return 10 * ten
}

// block is the character that fills this part of its place from below.
func block(part float64) rune {
	return []rune(" ▁▂▃▄▅▆▇█")[int(math.Round(8*max(0, min(1, part))))]
}

// bar is as long as this part of n characters.
func bar(part float64, n int) string {
	eighths := int(math.Round(8 * max(0, min(1, part)) * float64(n)))
	s := strings.Repeat("█", eighths/8)
	if rest := eighths % 8; rest > 0 {
		s += string([]rune(" ▏▎▍▌▋▊▉")[rest])
	}
	return s
}

// list writes what uses the most, and one line for all the rest.
func (v *view) list(add func() *line, room int, seconds float64) {
	const share = 14
	bars, before, names := 22, 32, 48
	list, words := v.last.lists[v.kind], words[v.kind]
	rows := list.rows
	for i, r := range rows {
		if r.energyJ/seconds < 0.005 { // it would say 0.00
			rows = rows[:i]
			break
		}
	}
	head := add().put(dim, "     W").at(share).put(dim, " share")
	wide := head.max >= 72
	if wide {
		head.at(before).put(dim, "%s", words.before)
	} else {
		names = bars
	}
	head.at(names).put(dim, "%s", words.one)
	room = max(0, room-1)
	if list.rest != "" || list.count > min(len(rows), room) {
		room = max(0, room-1) // for the rest
	}
	rest := list.window.ShownJ
	rows = rows[:min(len(rows), room)]
	for _, r := range rows {
		rest -= r.energyJ
		l := add().put(normal, "%6.2f", r.energyJ/seconds)
		if r.marginJ > 0 {
			l.put(dim, " ± %.2f", r.marginJ/seconds)
		}
		l.at(share).put(normal, "%5.1f%%", 100*r.energyJ/list.window.ShownJ)
		if wide {
			l.at(bars).put(energy, "%s", bar(r.energyJ/rows[0].energyJ, before-bars-2)).at(before).put(normal, "%s", name(r.before, names-before-1))
		}
		l.at(names).put(normal, "%s", name(r.name, l.max-names-1))
	}
	var others []string
	switch n := list.count - len(rows); {
	case n == 1:
		others = append(others, "1 more "+words.one)
	case n > 1:
		others = append(others, fmt.Sprintf("%d more %s", n, words.many))
	}
	if list.rest != "" {
		others = append(others, list.rest)
	}
	if len(others) > 0 {
		add().put(dim, "%6.2f", max(0, rest)/seconds).at(names).put(dim, "%s", strings.Join(others, ", and "))
	}
}
