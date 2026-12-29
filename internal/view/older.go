package view

import (
	"slices"
	"strconv"
	"strings"
)

// Older tells whether version a comes before b: 0.3.1-pre, 0.3.1, 0.4.0. A version that cannot be read, such as dev, is neither older
// nor newer than another.
func Older(a, b string) bool {
	x, known := release(a)
	y, too := release(b)
	return known && too && slices.Compare(x, y) < 0
}

// release reads the version of a program: its three numbers, and then 0 with -pre behind them or 1 without.
func release(version string) (parts []int, ok bool) {
	numbers, pre := strings.CutSuffix(version, "-pre")
	for part := range strings.SplitSeq(numbers, ".") {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || strconv.Itoa(n) != part { // +4, 04
			return nil, false
		}
		parts = append(parts, n)
	}
	last := 1
	if pre {
		last = 0
	}
	return append(parts, last), len(parts) == 3
}
