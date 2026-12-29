package tui

import (
	"slices"
	"strings"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// longest is more than any row has. Text beyond it is cut before it is measured.
const longest = 2000

// Every span is made by say or strong: they are the place where text from somewhere else loses what a terminal would obey.

func say(t Tone, text string) Span { return Span{Text: view.Clean(text, longest), Tone: t} }

func strong(t Tone, text string) Span {
	s := say(t, text)
	s.Bold = true
	return s
}

func space(n int) Span { return Span{Text: strings.Repeat(" ", max(n, 0))} }

// row puts spans together. A nil row is a blank one, which may be left out when there is little room.
func row(spans ...Span) []Span { return spans }

func cells(r []Span) int {
	n := 0
	for _, s := range r {
		n += view.Cells(s.Text)
	}
	return n
}

// cut shortens a row to at most n cells.
func cut(r []Span, n int) []Span {
	if cells(r) <= n {
		return r
	}
	var out []Span
	for _, s := range r {
		w := view.Cells(s.Text)
		if w > n {
			s.Text = view.Cut(s.Text, n)
			return append(out, s)
		}
		out, n = append(out, s), n-w
	}
	return out
}

// fill makes a row exactly n cells wide. A wide character that is cut in the middle leaves a space.
func fill(r []Span, n int) []Span {
	r = cut(r, n)
	if d := n - cells(r); d > 0 {
		r = append(slices.Clip(r), space(d))
	}
	return r
}

// flow breaks text into rows of at most n cells, between words where that is possible.
func flow(n int, spans ...Span) [][]Span {
	type char struct {
		r     rune
		cells int
		of    int // its span
	}
	var all []char
	for i, s := range spans {
		for _, r := range s.Text {
			all = append(all, char{r, view.Cells(string(r)), i})
		}
	}
	var out [][]Span
	for len(all) > 0 {
		end, width, gap := 0, 0, -1
		for ; end < len(all) && width+all[end].cells <= n; end++ {
			if width += all[end].cells; all[end].r == ' ' {
				gap = end
			}
		}
		switch {
		case end == len(all) || all[end].r == ' ':
		case gap > 0:
			end = gap
		default:
			end = max(end, 1) // a word that is longer than the row
		}
		var line []Span
		for i := 0; i < end; {
			s, from := spans[all[i].of], i
			var text strings.Builder
			for ; i < end && all[i].of == all[from].of; i++ {
				text.WriteRune(all[i].r)
			}
			s.Text = text.String()
			line = append(line, s)
		}
		out = append(out, line)
		for all = all[end:]; len(all) > 0 && all[0].r == ' '; {
			all = all[1:]
		}
	}
	return out
}

// clip leaves out all but the first n rows, and says so in the last one of them. That one is shortened between words when it has no room for it,
// so rows get their indent afterwards.
func clip(rows [][]Span, n, width int) [][]Span {
	if len(rows) <= n {
		return rows
	}
	rows = slices.Clone(rows[:n])
	last := rows[n-1]
	if cells(last) > width-2 {
		last = flow(width-2, last...)[0]
	}
	rows[n-1] = append(slices.Clip(last), say(Text, " …"))
	return rows
}

// indent puts n spaces before each row.
func indent(n int, rows [][]Span) [][]Span {
	for i, r := range rows {
		rows[i] = append(row(space(n)), r...)
	}
	return rows
}

// column is one of a table. Text has one empty cell behind it, and two when it was cut; in the last column it may use all cells.
type column struct {
	head  string
	width int
	right bool // for numbers
	wrap  bool // long text goes on in the next row; at most one column has it
}

type line struct {
	cells    [][]Span
	selected bool
	faint    bool // nothing in it counts now
}

// table draws the heading and the lines. The columns together are as wide as the screen.
func table(cols []column, lines []line) [][]Span {
	head := make([][]Span, len(cols))
	for i, c := range cols {
		head[i] = row(say(Dim, c.head))
	}
	out := [][]Span{across(cols, head)}
	for _, l := range lines {
		first, more := l.cells, [][]Span(nil)
		w := slices.IndexFunc(cols, func(c column) bool { return c.wrap })
		if w >= 0 && cells(l.cells[w]) >= cols[w].width {
			parts := flow(cols[w].width-1, l.cells[w]...)
			first = slices.Clone(l.cells)
			first[w], more = parts[0], parts[1:]
		}
		out = append(out, paint(across(cols, first), l))
		for _, p := range more {
			next := make([][]Span, len(cols))
			next[w] = p
			out = append(out, paint(across(cols, next), l))
		}
	}
	return out
}

func across(cols []column, content [][]Span) []Span {
	var out []Span
	for i, c := range cols {
		r := content[i]
		n := cells(r)
		switch {
		case c.right && n <= c.width: // a long number may use the empty cell
			out = append(out, space(c.width-n-1))
			out = append(append(out, r...), space(min(1, c.width-n)))
		case n < c.width || n == c.width && i == len(cols)-1:
			out = append(out, fill(r, c.width)...)
		default:
			out = append(out, fill(cut(r, c.width-2), c.width)...)
		}
	}
	return out
}

func paint(r []Span, l line) []Span {
	for i := range r {
		r[i].Back = l.selected
		if l.faint && r[i].Tone == Text {
			r[i].Tone = Dim
		}
	}
	return r
}

// title is the name of a section, a line, and what there is to say about it.
func title(width int, name string, right ...Span) []Span {
	right = cut(right, width*3/4)
	n := cells(right)
	if n > 0 {
		n++
	}
	left := cut(row(strong(Text, name)), width-n-1)
	r := append(left, space(1), Span{Text: strings.Repeat("─", max(0, width-n-1-cells(left))), Tone: Rule})
	if n > 0 {
		r = append(append(r, space(1)), right...)
	}
	return r
}

// fact is a name and what is said about it, beside it.
func fact(width, name int, what string, value ...Span) [][]Span {
	rows := flow(width-name, value...)
	if rows == nil {
		rows = [][]Span{nil}
	}
	for i, r := range rows {
		first := space(name)
		if i == 0 {
			first = say(Dim, what)
		}
		rows[i] = append(fill(row(first), name), r...)
	}
	return rows
}

// hint is a key in the last row, and what it does.
type hint struct {
	key, does string
	least     bool // left out first when the row is too narrow
}

func footer(width int, hints ...hint) []Span {
	gap := 3
	if width < full {
		gap = 2
	}
	for {
		var r []Span
		for i, h := range hints {
			if i > 0 {
				r = append(r, space(gap))
			}
			r = append(r, strong(Held, h.key), say(Text, " "+h.does))
		}
		i := slices.IndexFunc(hints, func(h hint) bool { return h.least })
		if cells(r) <= width || i < 0 {
			return r
		}
		hints = slices.Delete(slices.Clone(hints), i, i+1)
	}
}
