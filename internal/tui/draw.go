package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// The sizes of the screen. From full on it has all columns; below least it only says what it needs.
const (
	full       = 120
	leastWidth = 80
	leastRows  = 20
)

// Draw makes the picture: height rows of exactly width cells.
func (m Model) Draw(width, height int) Screen {
	width, height = max(width, 0), max(height, 0)
	var rows [][]Span
	switch {
	case width < leastWidth || height < leastRows:
		rows = flow(max(width, 1), say(Text, fmt.Sprintf("The window has %d x %d cells. This screen needs %d x %d. q quits", width, height, leastWidth, leastRows)))
		if len(rows) > height {
			rows = rows[:height]
		}
	case m.Page == Overview:
		rows = m.overview(width, height)
	default:
		rows = m.page(width, height)
	}
	s := make(Screen, height)
	for i := range s {
		var r []Span
		if i < len(rows) {
			r = rows[i]
		}
		s[i] = fill(r, width)
	}
	return s
}

// fit brings what the keys work with in line with a size of the window. Whoever shows pictures calls it before each of them.
func (m Model) fit(width, height int) Model {
	if width < leastWidth || height < leastRows {
		return m
	}
	if m.Page == Overview {
		p := m.plan(width, height)
		m.Rows, m.Top = p.rows, p.top
		return m
	}
	body, _ := m.text(width, height)
	m.Skip, m.Room, _ = window(body, m.Skip, height-2)
	return m
}

// now is the present by the clock of the controller, in the zone of the screen.
func (m Model) now() time.Time {
	if m.Data == nil {
		return m.Now
	}
	return m.Data.Made.Add(max(0, m.Now.Sub(m.Got))).In(zone(m.Data))
}

func (m Model) header(width int) []Span {
	name := say(Text, "Overview")
	if m.Page != Overview {
		name.Tone = Held // Esc leads back there
	}
	now := m.now()
	right := row(say(Text, now.Format("02/01 15:04:05 ")+strings.TrimSuffix(now.Format("-07:00"), ":00")))
	switch {
	case m.Away != nil:
		right = append(row(strong(Bad, "No answer"), space(2)), right...)
	case width >= full:
		right = append(row(say(Dim, fmt.Sprintf("Every %d ms", m.every().Milliseconds())), space(2)), right...)
		right = append(m.connected("agents connected"), right...)
	default:
		right = append(m.connected("connected"), right...)
	}
	left := row(strong(Text, "Dev Machines"), space(2), name)
	return append(fill(left, width-cells(right)), right...)
}

// connected says on how many computers an agent has a connection to the controller.
func (m Model) connected(what string) []Span {
	if m.Data == nil {
		return nil
	}
	up, all := m.Data.Agents()
	tone := Dim
	switch {
	case all == 0:
		return nil
	case up < all:
		tone = Warn
	}
	return row(say(tone, fmt.Sprintf("%d of %d %s", up, all, what)), space(2))
}

// page draws a page of text: the header, what fits of the text, and the keys.
func (m Model) page(width, height int) [][]Span {
	body, keys := m.text(width, height)
	skip, room, body := window(body, m.Skip, height-2)
	if len(body) > room {
		keys = slices.Insert(keys, 1, hint{key: "PgUp PgDn", does: "Scroll"})
	}
	rows := append([][]Span{m.header(width)}, body[skip:min(skip+room, len(body))]...)
	for len(rows) < height-1 {
		rows = append(rows, nil)
	}
	return append(rows, footer(width, keys...))
}

// window says which rows of a text are shown. When there is little room, blank rows go first, as many as are too many: those inside a section, then
// the one below the header, and at last those between the sections, each time from the bottom up.
func window(body [][]Span, skip, room int) (int, int, [][]Span) {
	kind := func(i int) int {
		switch {
		case i == 0:
			return 1
		case i+1 < len(body) && slices.ContainsFunc(body[i+1], func(s Span) bool { return s.Tone == Rule }):
			return 2
		}
		return 0
	}
	body = slices.Clone(body)
	for k := range 3 {
		for i := len(body) - 1; i >= 0 && len(body) > room; i-- {
			if body[i] == nil && kind(i) == k {
				body = slices.Delete(body, i, i+1)
			}
		}
	}
	return min(max(skip, 0), max(0, len(body)-room)), room, body
}

func (m Model) text(width, height int) ([][]Span, []hint) {
	switch m.Page {
	case Help:
		return m.help(width), []hint{{key: "Esc", does: "Back"}, {key: "q", does: "Quit"}}
	case Machine:
		keys := []hint{{key: "Esc", does: "Back"}, {key: "↑ ↓", does: "Other Machines"}, {key: "← →", does: "1 Hour, 6 Hours, 24 Hours, 7 Days"}, {key: "?", does: "Help"}, {key: "q", does: "Quit"}}
		switch {
		case m.NoCurves:
			keys = slices.Delete(keys, 2, 3)
		case width < full:
			keys[2].does = "Time"
		}
		return m.machinePage(width, height), keys
	}
	return m.detail(width), []hint{{key: "Esc", does: "Back"}, {key: "↑ ↓", does: "Other Jobs"}, {key: "?", does: "Help"}, {key: "q", does: "Quit"}}
}
