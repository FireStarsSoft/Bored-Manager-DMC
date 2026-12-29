package link

import (
	"slices"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
)

// The alias of ssh and the program can be any words, also the same one.
func TestTheWordsForTheController(t *testing.T) {
	for _, l := range []conf.Link{{Controller: "lab-1", Program: "/usr/local/bin/dmc"}, {Controller: "dmc", Program: "dmc"}, {Controller: "gateway", Program: "gateway"}} {
		args, err := commandArgs(l, []string{"agent", "there"})
		if want := []string{l.Controller, l.Program, "agent", "there"}; err != nil || len(args) < 5 || !slices.Equal(args[len(args)-4:], want) || args[len(args)-5] != "ForwardX11=no" {
			t.Errorf("%v: %v, %q", l, err, args)
		}
	}
}
