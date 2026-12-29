package host

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/agent"
	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// How a job stands to which nobody is connected comes from this computer, so the menu says it also while the controller is not there.
func TestHowAJobStandsInTheStatus(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 12, 28, 3, m, 15, 0, time.UTC) }
	h := Held{Project: "demo", Job: "j1", Machine: "win-2", Unit: "dmc-demo-j1", Working: true, Since: at(1), Cut: at(1), Suspends: at(31)}
	l := &line{shown: agent.Shown{Seats: []wire.Watch{{ID: "j2", Project: "shop", Machine: "win-2"}, {ID: "j1", Project: "demo", Machine: "win-2", Started: at(0)}}}}
	l.held = func() []Held { return []Held{h} }
	status := func() (n Status) {
		l.into(&n)
		return n
	}
	was := status()
	job := Job{ID: "j1", Project: "demo", Machine: "win-2", Started: at(0), Cut: at(1), Suspends: at(31)}
	if want := []Job{{ID: "j2", Project: "shop", Machine: "win-2"}, job}; !reflect.DeepEqual(was.Jobs, want) {
		t.Errorf("cut off: %+v, want %+v", was.Jobs, want)
	}
	h.Suspended, h.Suspends, h.Ends = at(31), time.Time{}, at(59)
	is := status()
	job.Suspended, job.Suspends, job.Ends = at(31), time.Time{}, at(59)
	if is.Jobs[1] != job || sameNews(was, is) {
		t.Errorf("suspended: %+v, want %+v; no news: %v", is.Jobs[1], job, sameNews(was, is))
	}
	h.Working, h.Over = false, true
	if n := status(); n.Jobs[1].Suspended != (time.Time{}) || n.Jobs[1].Cut != (time.Time{}) {
		t.Errorf("ended: %+v", n.Jobs[1])
	}
}

// A command that waits in Windows for one of WSL is no work of Windows itself.
func TestTheObjectsOfAMachine(t *testing.T) {
	held := func() []Held {
		return []Held{{Unit: "a", Machine: "win-2", Working: true}, {Unit: "b", Machine: "win-2/wsl", Working: true}, {Unit: "c", Machine: "win-2"}, {Unit: "d", Machine: "win-2", Working: true}}
	}
	if got := objects("win-2", held)(); !slices.Equal(got, []string{"a", "d"}) {
		t.Errorf("win-2: %q", got)
	}
	if objects("win-2", nil) != nil {
		t.Error("an agent through SSH has none")
	}
	if o := options(func() conf.Agent { return conf.Agent{} }, nil, nil); o.Jobs != nil {
		t.Error("they are asked for without an agent, too")
	}
}
