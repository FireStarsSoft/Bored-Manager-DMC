package cli

import (
	"strings"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// table is rows of cells; the first row is the heading.
type table [][]string

const (
	gap       = 2  // cells between two columns
	leastLast = 20 // the last column is not made narrower than this: another one is cut then
	leastCell = 4
)

// fit lays the columns out by their width in a terminal. When they need more than width, the last one goes on in the next row, and
// if that is not enough the widest of the others is cut. width 0: there is no limit. It cleans every cell, so what comes from
// another computer can go in as it is.
func (t table) fit(width int) string {
	var wide []int
	clean := make(table, len(t))
	for i, row := range t {
		for j, cell := range row {
			cell = view.Clean(cell, 400)
			clean[i] = append(clean[i], cell)
			if j == len(wide) {
				wide = append(wide, 0)
			}
			wide[j] = max(wide[j], view.Cells(cell))
		}
	}
	over := -width - gap
	for _, w := range wide {
		over += w + gap
	}
	if last := len(wide) - 1; width > 0 && over > 0 && last >= 0 {
		less := min(over, max(0, wide[last]-leastLast))
		wide[last] -= less
		for over -= less; over > 0; over-- {
			widest := 0
			for j, w := range wide[:last] {
				if w > wide[widest] {
					widest = j
				}
			}
			if wide[widest] <= leastCell {
				break
			}
			wide[widest]--
		}
	}

	var b strings.Builder
	for _, row := range clean {
		if len(row) == 0 {
			b.WriteString("\n")
			continue
		}
		last := len(row) - 1
		for k, more := range wrap(row[last], wide[last]) {
			var line strings.Builder
			for j, cell := range row[:last] {
				if k > 0 {
					cell = ""
				}
				cell = view.Cut(cell, wide[j])
				line.WriteString(cell + strings.Repeat(" ", wide[j]-view.Cells(cell)+gap))
			}
			b.WriteString(strings.TrimRight(line.String()+more, " ") + "\n")
		}
	}
	return b.String()
}

// wrap breaks a clean text into lines of at most width cells, between words where that is possible. There is always one line.
func wrap(text string, width int) []string {
	var out []string
	line := ""
	for _, word := range strings.Fields(text) {
		if line != "" && view.Cells(line)+1+view.Cells(word) <= width {
			line += " " + word
			continue
		}
		if line != "" {
			out = append(out, line)
		}
		line = ""
		for _, r := range word { // a word that is longer than the line is broken
			if line != "" && view.Cells(line+string(r)) > width {
				out, line = append(out, line), ""
			}
			line += string(r)
		}
	}
	return append(out, line)
}
