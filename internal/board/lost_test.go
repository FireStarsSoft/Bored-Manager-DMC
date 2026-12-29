package board

import (
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/tui"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// A computer is lost, and with it the machine inside it. From what package sched decides to the rows of the screen: the inner one is closed with
// the outer one, and a job that waits for it is told of that one.
func TestALostMachineOnTheScreen(t *testing.T) {
	d := opened(t)
	now := morning.Add(4 * time.Minute)
	for at := morning.Add(5 * time.Second); !at.After(now); at = at.Add(5 * time.Second) {
		for _, r := range d.reports() {
			if r.Machine != "win-1" {
				d.do(at, r)
			}
		}
	}
	d.do(now, sched.Submit{Who: "anna", From: "win-1", Runs: true, Project: "shop", Name: "unit", Description: "A test", CPU: 1000, Mem: 1 << 30, Runner: "wsl"})
	a := d.build(past{}, wire.Read{What: "queue"})
	for i := range a.Machines[:2] {
		if c := a.Machines[i].Closed; c == nil || c.Kind != "silent" || c.Machine != "win-1" || c.Why != "no contact with win-1" {
			t.Errorf("%s: %+v", a.Machines[i].Name, c)
		}
	}
	if len(a.Waiting) != 1 || len(a.Waiting[0].Choices) != 1 || a.Waiting[0].Why != "wsl: no contact with win-1" {
		t.Fatalf("%+v", a.Waiting)
	}
	text := tui.Model{Data: a, Got: now, Now: now, NoCurves: true}.Draw(140, 40).Text()
	for _, want := range []string{"Closed: lost 4 min\n", "Numbers of ", "Closed with win-1\n", "Not on win-1/wsl: win-1 has not reported for 4 min\n"} {
		if strings.Count(text, want) != 1 {
			t.Errorf("%q is not there once", want)
		}
	}
	if t.Failed() {
		t.Log("\n" + text)
	}
}
