package agent

import (
	"errors"
	"testing"
	"testing/synctest"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

func TestTrouble(t *testing.T) {
	for want, sources := range map[string][]string{"": {"", ""}, "a": {"", "a", ""}, "a; b": {"a", "", "b"}} {
		if got := trouble(sources...); got != want {
			t.Errorf("%q: %q, want %q", sources, got, want)
		}
	}
}

// A computer that can be read and shall get no job: the numbers go on, and what is inside it has no trouble of its own. With a second
// source it is still one trouble, or the controller would refuse the report.
func TestAComputerThatShallGetNoJob(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		one := func(what string, readings int, want ...wire.Trouble) {
			t.Helper()
			pass(1)
			r := d.reports(1)[0]
			if len(r.Readings) != readings || len(r.Troubles) != len(want) {
				t.Fatalf("%s: %d readings, troubles %+v", what, len(r.Readings), r.Troubles)
			}
			for i := range want {
				if r.Troubles[i] != want[i] {
					t.Errorf("%s: %+v, want %+v", what, r.Troubles[i], want[i])
				}
			}
		}
		d.link.connect(windows...)
		d.link.seats()
		synctest.Wait()
		one("nothing wrong", 2)
		d.why = "no way to it"
		one("one source", 2, wire.Trouble{Machine: "win-1", Reason: "no way to it"})
		d.readers["win-1"].err = errors.New("broken")
		one("two sources", 1, wire.Trouble{Machine: "win-1", Reason: "cannot be read: broken; no way to it"})
		d.why = ""
		one("the other source", 1, wire.Trouble{Machine: "win-1", Reason: "cannot be read: broken"})
		d.readers["win-1"].err = nil
		one("nothing wrong again", 2)
	})
	inBubble(t, func(t *testing.T, d *desk) { // a Linux with Docker is a computer of its own
		d.why = "no way to it"
		d.start()
		d.readers["linux-1"].round.NoDocker = errors.New("off")
		pass(1)
		r := d.reports(1)[0]
		if len(r.Troubles) != 1 || r.Troubles[0].Reason != "Docker does not answer: off; no way to it" || linux1.Kind != view.KindLinux {
			t.Errorf("%+v", r.Troubles)
		}
	})
}
