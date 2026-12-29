package view

import (
	"strings"
	"testing"
)

func TestOlder(t *testing.T) {
	order := []string{"0.0.9", "0.3.0", "0.3.1-pre", "0.3.1", "0.3.10-pre", "0.3.10", "0.4.0-pre", "0.4.0", "0.10.0", "1.0.0-pre", "1.0.0", "10.0.0"}
	for i, a := range order {
		for k, b := range order {
			if got := Older(a, b); got != (i < k) {
				t.Errorf("Older(%q, %q) is %v", a, b, got)
			}
		}
	}
	// What cannot be read is neither older nor newer, whatever stands on the other side.
	for _, x := range []string{"", "dev", "dev-pre", "0.4", "0.4.0.1", "v0.4.0", "0.4.0-", "0.4.0-pre2", "0.4.0-rc1", "0.4.0-pre-pre", "0.4.0+1", "0.-4.0", "0.+4.0", "0. 4.0", " 0.4.0",
		"0..0", "0.4.x", "0.04.0", "0.4.0\n", "0.4.٣", "0.4." + strings.Repeat("9", 40)} {
		for _, y := range []string{"0.0.0", "0.4.0", "99.0.0", "dev", x} {
			if Older(x, y) || Older(y, x) {
				t.Errorf("%q and %q: one is said to be older", x, y)
			}
		}
	}
}
