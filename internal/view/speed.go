package view

import (
	"fmt"
	"math"
)

// Mbits writes a measured speed in Mbit/s. A measurement of a second is not more exact than two digits, so no more are shown. What is not
// nothing is not written as nothing.
func Mbits(bits int64) string {
	if bits < 9_950_000 {
		if bits <= 0 {
			return "0.0"
		}
		return fmt.Sprintf("%.1f", max(math.Round(float64(bits)/1e5), 1)/10)
	}
	m, step := float64(bits)/1e6, 1.0
	for m/step >= 99.5 {
		step *= 10
	}
	return fmt.Sprintf("%.0f", math.Round(m/step)*step)
}
