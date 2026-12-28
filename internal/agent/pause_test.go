package agent

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// An agent that starts on a paused computer says so with its first report. That one may only be about a machine inside: the CPU of the
// computer itself needs two rounds, and until then it would count as open.
func TestTheFirstReportOfAPausedComputer(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		d.why = "paused"
		d.link.connect(windows...)
		d.readers["win-1/wsl"].err, d.readers["win-1/wsl"].reads = read.ErrOff, 1 // it does not run: that takes one round
		d.link.seats()
		synctest.Wait()
		for n, readings := range []int{0, 1} {
			if n > 0 {
				pass(1)
			}
			r := d.reports(1)[0]
			if len(r.Readings) != readings || !slices.Equal(r.NotRunning, []string{"win-1/wsl"}) || !slices.Equal(r.Troubles, []wire.Trouble{{Machine: "win-1", Reason: "paused"}}) {
				t.Errorf("report %d: %+v", n+1, r)
			}
		}
		d.readers["win-1"].err = errors.New("broken") // each source has its own word, and the report one trouble
		pass(1)
		if r := d.reports(1)[0]; !slices.Equal(r.Troubles, []wire.Trouble{{Machine: "win-1", Reason: "cannot be read: broken; paused"}}) {
			t.Errorf("%+v", r.Troubles)
		}
	})
}
