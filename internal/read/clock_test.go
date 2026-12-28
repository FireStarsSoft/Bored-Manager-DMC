package read

import (
	"testing"
	"time"
)

// A ping in one room takes a fifth of a millisecond.
func TestTheClockIsFine(t *testing.T) {
	least := time.Hour
	for range 20 {
		a := Clock()
		b := Clock()
		for b == a {
			b = Clock()
		}
		least = min(least, b-a)
	}
	if least <= 0 || least > 50*time.Microsecond {
		t.Errorf("its steps are %s", least)
	}
	a, at := Clock(), time.Now()
	time.Sleep(100 * time.Millisecond)
	if d := Clock() - a - time.Since(at); d.Abs() > 40*time.Millisecond {
		t.Errorf("it is wrong by %s", d)
	}
}
