package view

import (
	"path/filepath"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/golden"
)

// Every file in testdata is an Answer. A change that makes this test fail breaks a reader: give the field another name, or raise
// Version.
func TestTheFormatStays(t *testing.T) {
	files, _ := filepath.Glob("testdata/*.json")
	if len(files) == 0 {
		t.Fatal("there is no file")
	}
	var all []any
	for _, name := range files {
		t.Run(filepath.Base(name), func(t *testing.T) {
			var a Answer
			golden.Trip(t, golden.File(t, name), &a)
			if a.Format != Version {
				t.Errorf("format %d, want %d", a.Format, Version)
			}
			all = append(all, a)
		})
	}
	golden.Full(t, all...)
}

func TestReach(t *testing.T) {
	ms := func(x float64) *float64 { return &x }
	for _, c := range []struct {
		m    Machine
		want string
	}{
		{Machine{Agent: "1", Ping: ms(0.63)}, "0.6 ms"},
		{Machine{Agent: "1", Ping: ms(0.01)}, "0.1 ms"},
		{Machine{Agent: "1", Ping: ms(9.94)}, "9.9 ms"},
		{Machine{Agent: "1", Ping: ms(9.95)}, "10 ms"},
		{Machine{Agent: "1", Ping: ms(999.4)}, "999 ms"},
		{Machine{Agent: "1", Ping: ms(999.5)}, "1 s"},
		{Machine{Agent: "1", Ping: ms(3.6e6)}, "3600 s"},
		{Machine{Agent: "1"}, ""},
		{Machine{}, "Lost"},
		{Machine{Agent: "1", Lost: true, Ping: ms(1)}, "Lost"},
		{Machine{Name: "lab-1", Agent: "1", Ping: ms(1)}, "Here"},
		{Machine{Name: "lab-1"}, "Lost"},
		{Machine{Parent: "win-1"}, ""},
	} {
		a := Answer{Controller: Controller{Machine: "lab-1"}}
		if got := a.Reach(&c.m); got != c.want || len(got) > 6 {
			t.Errorf("%+v: %q, want %q", c.m, got, c.want)
		}
	}
}
