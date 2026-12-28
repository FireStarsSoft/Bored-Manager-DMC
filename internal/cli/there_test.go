package cli

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// farAway is a controller with one machine of each sort. Everything but a read is answered with code 3.
func farAway(jobs map[string]*view.Job) func(string, []byte) (wire.Answer, error) {
	drives, now := []view.Drive{{Name: "c"}}, time.Now()
	a := &view.Answer{
		Machines: []view.Machine{
			{Name: "win-1", Kind: view.KindWindows, Open: true, Read: now}, // with an agent of the old sort
			{Name: "win-2", Kind: view.KindWindows, Open: true, Read: now, Drives: drives},
			{Name: "win-2/wsl", Kind: view.KindWSL, Parent: "win-2", Open: true, Read: now},
			{Name: "win-3", Kind: view.KindWindows, Lost: true, Read: now},
			{Name: "linux-1", Kind: "linux", Read: now, Closed: &view.Block{Kind: "trouble"}},
		},
		Runners: []view.Runner{{Name: "old", Machine: "win-1", SSH: "win-1"}, {Name: "win-2", Machine: "win-2", SSH: "win-2"}, {Name: "win-2-wsl", Machine: "win-2/wsl", SSH: "win-2"},
			{Name: "win-3", Machine: "win-3", SSH: "win-3"}, {Name: "linux-1", Machine: "linux-1", SSH: "linux-1"}, {Name: "no-ssh", Machine: "win-2"}},
	}
	return func(kind string, body []byte) (wire.Answer, error) {
		if kind != wire.KindRead {
			return wire.Answer{Code: 3, Reason: "it was asked for a seat"}, nil
		}
		b := *a
		for id, j := range jobs {
			if strings.Contains(string(body), `"`+id+`"`) {
				b.Job = j
			}
		}
		return pack(&b), nil
	}
}

func TestThere(t *testing.T) {
	outside(t)
	jobs := map[string]*view.Job{"j1": {ID: "j1", Only: "win-2"}, "j2": {ID: "j2"}, "j3": {ID: "j3", Only: "old"}, "j4": {ID: "j4", Runner: "win-2-wsl"}}
	for _, c := range []struct {
		args, inside string
		code         string
		says         string
		seat         bool // it comes so far that it asks for one
	}{
		{good + "--there -- x", "", "2", "--there needs --runner", false},
		{good + "--there --runner auto -- x", "", "2", "--there needs --runner", false},
		{good + "--there --runner win-2 --", "", "2", "there is no command", false},
		{good + "--there --runner old -- x", "", "3", "--there needs dmc-agent on win-1, and there is none. Leave --there out", false},
		{good + "--there --runner no-ssh -- x", "", "3", "no ssh in the configuration", false},
		{good + "--there --runner win-2 -- no-such-program-here", "", "3", "it was asked for a seat", true},
		{good + "--there --runner win-2-wsl -- x", "", "3", "it was asked for a seat", true},
		{good + "--there --runner win-3 -- x", "", "3", "it was asked for a seat", true},   // away: nobody knows what is there
		{good + "--there --runner linux-1 -- x", "", "3", "it was asked for a seat", true}, // likewise
		{good + "--there --runner nobody -- x", "", "3", "it was asked for a seat", true},  // the controller names those that there are
		{"--ticket j1 --there -- x", "", "3", "it was asked for a seat", true},
		{"--ticket j2 --there -- x", "", "2", "j2 was queued without --runner", false},
		{"--ticket j3 --there -- x", "", "3", "Leave --there out", false},
		{"--lease j4 --there -- x", "", "3", "it was asked for a seat", true},
		{good + "--there -- x", "win-2", "3", "it was asked for a seat", true},
		{good + "--there -- x", "old", "3", "Leave --there out", false},
	} {
		outside(t)
		if c.inside != "" {
			os.Setenv("DMC_JOB", "j9") // outside puts the old one back
			os.Setenv("DMC_RUNNER", c.inside)
		}
		l := with(t, farAway(jobs))
		out, errs, code := main(append([]string{"run"}, strings.Fields(c.args)...)...)
		if code != 125 || !strings.Contains(out, "started=no") || !strings.Contains(out, "code="+c.code+"\n") && !strings.Contains(out, "code="+c.code+" ") || !strings.Contains(errs, c.says) {
			t.Errorf("%s: code %d, %q, %q", c.args, code, out, errs)
		}
		seat := false
		for _, q := range l.asked {
			seat = seat || !strings.HasPrefix(q, wire.KindRead+" ")
		}
		if seat != c.seat {
			t.Errorf("%s: asked %q", c.args, l.asked)
		}
	}
}
