package tray

import (
	"errors"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

func TestQuestion(t *testing.T) {
	const cut = "A job reaches this computer through this agent. Quit cuts the line."
	const here = "A job runs here. It goes on, but nobody measures it, and this computer takes no new job."
	const off = " Its caller is cut off, and cannot connect again while the agent is off. "
	const stands = "A job is suspended here. Nobody can connect to it again while the agent is off, and this computer takes no new job."
	const other = "; anything else ends with the line."
	const hour, never = time.Hour, time.Duration(-1)
	at := time.Date(2026, 12, 27, 10, 2, 0, 0, time.Local)
	with := func(carried int, jobs ...host.Job) *Status {
		st := &Status{Status: host.Status{Carried: carried, At: at}}
		for _, j := range jobs {
			st.Jobs = append(st.Jobs, Job{j})
		}
		return st
	}
	plain, gone := host.Job{ID: "j1"}, host.Job{ID: "j2", Cut: at.Add(-hour), Suspends: at.Add(hour)}
	soon, stays := host.Job{ID: "j5", Cut: at.Add(-29 * time.Minute), Suspends: at.Add(time.Minute)}, host.Job{ID: "j6", Cut: at.Add(-hour)}
	first := host.Job{ID: "j7", Cut: at.Add(-hour), Suspended: at, Ends: at.Add(hour)}
	sleeps, forever := host.Job{ID: "j3", Cut: at.Add(-hour), Suspended: at, Ends: at.Add(24 * hour)}, host.Job{ID: "j4", Cut: at.Add(-hour), Suspended: at}
	half := int64(1800)
	inBox, usual := host.Job{ID: "j8", Held: &view.Held{}}, host.Job{ID: "j9", Held: &view.Held{Suspend: &half}}
	for _, c := range []struct {
		st           *Status
		suspend, end time.Duration
		want         string
	}{
		{nil, hour, hour, ""},
		{with(0), hour, hour, ""},
		{with(0, plain), hour, hour, here},
		{with(1, plain), 30 * time.Minute, 24 * hour, cut + " A job of dmc run --there goes on for 30 minutes, then it is suspended, and ends if its caller is not back 24 hours after that" + other},
		{with(2), 90 * time.Minute, hour, cut + " A job of dmc run --there goes on for 90 minutes, then it is suspended, and ends if its caller is not back 1 hour after that" + other},
		{with(1, plain), 0, 24 * hour, cut + " A job of dmc run --there is suspended at once, and ends if its caller is not back in 24 hours" + other},
		{with(1, plain), never, 24 * hour, cut + " A job of dmc run --there goes on to its end" + other},
		{with(1, plain), 30 * time.Minute, never, cut + " A job of dmc run --there goes on for 30 minutes, then it is suspended, and waits until its caller is back" + other},
		{with(1, plain), 0, never, cut + " A job of dmc run --there is suspended at once, and waits until its caller is back" + other},
		// The line was cut before, so nothing is carried, and the time of the job already runs.
		{with(0, plain, gone), 30 * time.Minute, 24 * hour, here + off + "It is suspended at 11:02, and ends if its caller is not back 24 hours after that."},
		{with(0, soon), 30 * time.Minute, never, here + off + "It is suspended at 10:03, and waits until its caller is back."},
		{with(0, gone, soon, stays), 30 * time.Minute, hour, here + off + "It is suspended at 10:03, and ends if its caller is not back 1 hour after that."},
		{with(0, stays), 30 * time.Minute, 24 * hour, here + off + "Without it the job goes on to its end."}, // it cannot be suspended
		// The line is there, and what is sent through it is of a kind that is not suspended, whatever agent.toml says.
		{with(1, inBox), 30 * time.Minute, 24 * hour, cut + " A job of dmc run --there goes on to its end" + other},
		{with(1, usual), 30 * time.Minute, never, cut + " A job of dmc run --there goes on for 30 minutes, then it is suspended, and waits until its caller is back" + other},
		{with(1, inBox, usual), 0, never, cut + " A job of dmc run --there is suspended at once, and waits until its caller is back, and one that cannot be suspended goes on to its end" + other},
		{with(1, gone), never, hour, cut + " A job of dmc run --there goes on to its end" + other},
		{with(0, sleeps), hour, hour, stands + " It ends at 10:02 tomorrow."},
		{with(0, sleeps, first), hour, hour, "2 jobs are suspended here. Nobody can connect to them again while the agent is off, and this computer takes no new job. The first ends at 11:02."},
		{with(0, forever), hour, hour, stands},
		{with(0, plain, sleeps), hour, hour, here + " A suspended job here ends at 10:02 tomorrow, and nobody can connect to it while the agent is off."},
		{with(0, plain, forever), hour, hour, here + " Nobody can connect to the suspended job here while the agent is off."},
		{with(0, sleeps, soon, first), hour, hour, here + off + "It is suspended at 10:03, and ends if its caller is not back 1 hour after that." +
			" The first of 2 suspended jobs here ends at 11:02, and nobody can connect to them while the agent is off."},
		{with(0, plain, forever, forever), hour, hour, here + " Nobody can connect to the 2 suspended jobs here while the agent is off."},
		{with(1, plain, sleeps), never, hour, cut + " A job of dmc run --there goes on to its end" + other + " A suspended job here ends at 10:02 tomorrow, and nobody can connect to it while the agent is off."},
	} {
		if got := Question(c.st, func() (time.Duration, time.Duration, error) { return c.suspend, c.end, nil }); got != c.want {
			t.Errorf("%+v, %s, %s:\n%s\nwant\n%s", c.st, c.suspend, c.end, got, c.want)
		}
	}
	wrong := func() (time.Duration, time.Duration, error) { return hour, hour, errors.New("no") }
	for _, times := range []func() (time.Duration, time.Duration, error){nil, wrong} {
		if got := Question(with(1, gone), times); got != cut {
			t.Errorf("without the times: %s", got)
		}
		if got := Question(with(0, gone), times); got != here+off+"It is suspended at 11:02." {
			t.Errorf("without the times: %s", got)
		}
	}
}
