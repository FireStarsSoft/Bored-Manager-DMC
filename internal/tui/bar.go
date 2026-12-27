package tui

import (
	"math"
	"strings"
)

// The parts of a bar, in their order. Each has its own character, so it can be read without colours.
var parts = [4]struct {
	name, char string
	tone       Tone
}{
	{"Reserved", "/", Reserve}, {"Other Load", "▒", Outside}, {"Held by Jobs", "█", Held}, {"Free", "·", Dim},
}

const free = 3 // its place in parts

// bar shows how a resource is shared. Every part above zero has at least one cell, and the largest takes what rounding leaves. When
// more is given away than there is, the bar shows how that is shared.
func bar(width int, reserve, outside, held, total int64) []Span {
	size := [4]int64{max(reserve, 0), max(outside, 0), max(held, 0)}
	sum := size[0] + size[1] + size[2]
	size[free] = max(total-sum, 0)
	sum += size[free]
	var n [4]int
	largest, rest := free, width
	for i, v := range size {
		if v > 0 {
			n[i] = max(1, int(math.Round(float64(v)/float64(sum)*float64(width))))
		}
		rest -= n[i]
		if v > size[largest] {
			largest = i
		}
	}
	n[largest] += rest
	var r []Span
	for i, p := range parts {
		if n[i] > 0 {
			r = append(r, Span{Text: strings.Repeat(p.char, n[i]), Tone: p.tone})
		}
	}
	return r
}

func legend() []Span {
	var r []Span
	for i, p := range parts {
		if i > 0 {
			r = append(r, space(2))
		}
		r = append(r, Span{Text: strings.Repeat(p.char, 3), Tone: p.tone}, say(Dim, " "+p.name))
	}
	return r
}

// gauge shows the use of what a job holds, with a mark at the highest use so far.
func gauge(width int, held, now, peak int64) []Span {
	at := func(v int64) int {
		if held <= 0 {
			return 0
		}
		return min(width-1, max(0, int(math.Round(float64(v)/float64(held)*float64(width)))))
	}
	used := at(now)
	mark := max(used, at(peak))
	return row(Span{Text: strings.Repeat("█", used), Tone: Held}, Span{Text: strings.Repeat("·", mark-used), Tone: Dim},
		Span{Text: "|"}, Span{Text: strings.Repeat("·", width-mark-1), Tone: Dim})
}
