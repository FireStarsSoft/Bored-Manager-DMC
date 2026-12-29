package tui

import (
	"math"
	"strings"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// eighths fill a cell of a chart from below.
var eighths = [9]string{" ", "▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"}

// point is what one cell of a chart shows: a mean, where something is known.
type point struct {
	outside, held float64
	known         bool
}

// points gives a chart n cells. A cell is the mean of the steps that begin in it; where there are more cells than steps, it is the step in
// which it lies.
func points(n int, t *view.Taken) []point {
	steps := len(t.Outside)
	out := make([]point, max(n, 0))
	if steps == 0 {
		return out
	}
	for i := range out {
		from, to := (i*steps+n-1)/n, ((i+1)*steps+n-1)/n
		if from == to {
			from = i * steps / n
			to = from + 1
		}
		var p point
		sum := 0.0
		for s := from; s < min(to, steps); s++ {
			if t.Outside[s] < 0 {
				continue
			}
			p.outside += float64(t.Outside[s])
			if s < len(t.Held) {
				p.held += float64(max(t.Held[s], 0))
			}
			sum++
		}
		if sum > 0 {
			out[i] = point{p.outside / sum, p.held / sum, true}
		}
	}
	return out
}

// height is that of a value in eighths of a cell. Whatever is above zero is seen.
func height(v, total float64, rows int) int {
	if v <= 0 || total <= 0 {
		return 0
	}
	return int(max(1, min(float64(rows*8), math.Round(v/total*float64(rows)*8))))
}

// chart draws the points in so many rows. With two colours the other load is below and what jobs hold above it; a cell has only one colour beside
// its ground, so where both end in one cell the larger part takes it.
func (m Model) chart(all []point, total int64, rows int, two bool) [][]Span {
	whole := m.coarse(two)
	out := make([][]Span, rows)
	put := func(r int, s Span) {
		if n := len(out[r]); n > 0 && out[r][n-1].Tone == s.Tone && out[r][n-1].Under == s.Under {
			out[r][n-1].Text += s.Text
			return
		}
		out[r] = append(out[r], s)
	}
	for _, p := range all {
		low, top := 0, 0
		if p.known {
			top = height(p.outside+p.held, float64(total), rows)
			if low = top; two {
				low = height(p.outside, float64(total), rows)
			}
		}
		if cell := low / 8 * 8; two && !whole && low > cell && top > low && top < cell+8 {
			if low-cell < top-low {
				low = cell
			} else {
				low = top
			}
		}
		for r := range rows {
			base := (rows - 1 - r) * 8
			a, b := min(max(low-base, 0), 8), min(max(top-base, 0), 8)
			s := Span{Text: eighths[b], Tone: Dim}
			switch {
			case whole:
				s = coarse(a, b, base == 0)
			case two && b > 0 && a == b:
				s.Tone = Chart
			case two && b > 0 && a == 0:
				s.Tone = Held
			case two && b > 0: // the held part goes on to the top of the cell
				s = Span{Text: eighths[a], Tone: Chart, Under: Held}
			}
			if two && s.Under == Text {
				s.Under = Plot
			}
			put(r, s)
		}
	}
	return out
}

// coarse tells whether a chart, with two colours or with one, has no eighths.
func (m Model) coarse(two bool) bool { return m.Whole || two && m.Mono }

// coarse is a cell of a chart without eighths, of which a are other load and b all load. The lowest one shows any load.
func coarse(a, b int, lowest bool) Span {
	switch {
	case b < 4 && !(lowest && b > 0):
		return Span{Text: " ", Tone: Dim}
	case a >= b-a:
		return Span{Text: parts[1].char, Tone: Chart}
	}
	return Span{Text: parts[2].char, Tone: Held}
}

// flat tells whether a chart would show nothing.
func flat(t *view.Taken) bool {
	if t == nil || t.Total <= 0 {
		return true
	}
	for _, v := range t.Outside {
		if v >= 0 {
			return false
		}
	}
	return true
}

func curve(a *view.Answer, name string) *view.Curve {
	if a == nil {
		return nil
	}
	for i := range a.Curves {
		if a.Curves[i].Machine == name {
			return &a.Curves[i]
		}
	}
	return nil
}

// hour is the CPU of a machine over the last hour in two rows of n cells. When the numbers have not come for a while, the end is empty: what
// was then does not move to now.
func (m Model) hour(name string, n int) [][]Span {
	c := curve(m.Hour, name)
	if c == nil || c.Step <= 0 || flat(c.CPU) {
		return [][]Span{nil, nil}
	}
	t := *c.CPU
	steps := len(t.Outside)
	if late := int64(m.newest(0).Sub(c.From).Seconds())/c.Step - int64(steps); late > 1 {
		gone := int(min(late, int64(steps)))
		t.Outside, t.Held = append([]int64(nil), t.Outside[gone:]...), append([]int64(nil), t.Held[min(gone, len(t.Held)):]...)
		for range gone {
			t.Outside, t.Held = append(t.Outside, -1), append(t.Held, -1)
		}
	}
	return m.chart(points(n, &t), t.Total, 2, false)
}

// scale writes what a line of a chart stands for in at most 5 cells.
func scale(n, unit float64) string {
	v := n / unit
	switch text := round(v); {
	case v < 10 && v != math.Trunc(v):
		return strings.TrimSuffix(tenth(v), ".0")
	case len(text) <= 5:
		return text
	}
	return round(v/1024) + "T" // only disks are that large
}
