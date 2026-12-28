package host

import (
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
)

// How much may be measured follows the file, and the connections stay.
func TestHowMuchMayBeMeasured(t *testing.T) {
	s, _ := looks(t)
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	c := conf.OwnAgent{Machine: "win-2", Address: "127.0.0.1:1", Door: []pin.Fingerprint{k.Fingerprint()}}
	s.sees(t, c)
	first := s.line
	if first == nil || first.carrier.Meter == nil || first.perDay.Load() != 10_000_000_000 {
		t.Fatalf("without an entry: %+v", first)
	}
	for _, gb := range []int64{0, 3, 1_000_000} {
		c.Speed = &gb
		if s.sees(t, c); s.line != first || first.perDay.Load() != gb*1_000_000_000 {
			t.Errorf("%d GB: the same line: %v, %d bytes", gb, s.line == first, s.line.perDay.Load())
		}
	}
	// The next line begins with what the file says, not with what is usual.
	c.Address = "127.0.0.1:2"
	if s.sees(t, c); s.line == first || s.line.perDay.Load() != 1_000_000_000_000_000 {
		t.Errorf("another door: the same line: %v, %d bytes", s.line == first, s.line.perDay.Load())
	}
}
