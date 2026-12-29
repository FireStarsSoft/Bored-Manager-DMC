package controller

import (
	"strings"
	"testing"
	"testing/synctest"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// An older agent hears which file the door has for its system, with every answer to a report. Nobody else does.
func TestAnOlderAgentIsOfferedTheOneAtTheDoor(t *testing.T) {
	windows, linux := strings.Repeat("a", 64), strings.Repeat("b", 64)
	sizes := map[string]int64{view.KindWindows: 15, view.KindLinux: 14}
	sums := map[string]string{view.KindWindows: windows, view.KindLinux: linux}
	asked := 0
	program := func(o *Options) {
		o.Program = func(kind string) (int64, string) { asked++; return sizes[kind], sums[kind] }
	}
	synctest.Test(t, func(t *testing.T) {
		d := start(t, &folder{}, program)
		defer d.close()
		hear := func(machine, version string, reports ...string) *wire.Offer {
			t.Helper()
			h := hello(machine)
			h.Version = version
			a := d.enter(wire.Gate{Role: wire.Agent, Machine: machine}, h)
			a.expect(wire.KindWelcome)
			a.expect(wire.KindSeats)
			got := a.good(wire.KindReport, round(reports...))
			if again := a.good(wire.KindReport, round(reports...)); (again.Offer == nil) != (got.Offer == nil) || got.Offer != nil && *again.Offer != *got.Offer {
				t.Errorf("the second answer says %+v, the first one %+v", again.Offer, got.Offer)
			}
			return got.Offer
		}
		// The controller of these tests is 0.2.0.
		if got := hear("win-1", "0.1.0", "win-1", "win-1/wsl"); got == nil || *got != (wire.Offer{Version: "0.2.0", Size: 15, Sum: windows}) {
			t.Errorf("an older one on Windows: %+v", got)
		}
		if got := hear("linux-1", "0.2.0-pre", "linux-1"); got == nil || *got != (wire.Offer{Version: "0.2.0", Size: 14, Sum: linux}) {
			t.Errorf("an older one on Linux: %+v", got)
		}
		asked = 0
		for _, v := range []string{"0.2.0", "0.2.1", "0.10.0", "dev", ""} {
			if got := hear("linux-1", v, "linux-1"); got != nil {
				t.Errorf("%q: %+v", v, got)
			}
		}
		if asked != 0 {
			t.Errorf("asked %d times for the file of an agent that is not older", asked)
		}
		// What the folder of the door has can be anything: nothing of it is offered then.
		for _, c := range []struct {
			size int64
			sum  string
		}{{14, ""}, {0, linux}, {wire.MostProgram + 1, linux}, {14, linux[1:]}, {14, strings.ToUpper(linux)}} {
			sizes[view.KindLinux], sums[view.KindLinux] = c.size, c.sum
			if got := hear("linux-1", "0.1.0", "linux-1"); got != nil {
				t.Errorf("%+v: %+v", c, got)
			}
		}
		if o := d.owner().good(wire.KindPause, wire.Pause{Machine: "lab-1", Paused: true}); o.Offer != nil {
			t.Errorf("a command hears of it: %+v", o.Offer)
		}
	})
}

// A controller without a door offers nothing, and an old agent works as before.
func TestNothingToOffer(t *testing.T) {
	work(t, nil, func(d *desk) {
		if got := d.agent("linux-1").good(wire.KindReport, round("linux-1")); got.Offer != nil {
			t.Errorf("%+v", got.Offer)
		}
	})
}
