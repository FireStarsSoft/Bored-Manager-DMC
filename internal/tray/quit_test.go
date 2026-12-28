package tray

import (
	"errors"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

func TestQuestion(t *testing.T) {
	const cut = "A job reaches this computer through this agent. Quit cuts the line."
	const hour, never = time.Hour, time.Duration(-1)
	with := func(jobs, carried int) *Status {
		return &Status{Status: host.Status{Carried: carried}, Jobs: make([]Job, jobs)}
	}
	for _, c := range []struct {
		st           *Status
		suspend, end time.Duration
		want         string
	}{
		{nil, hour, hour, ""},
		{with(0, 0), hour, hour, ""},
		{with(1, 0), hour, hour, "A job runs here. It goes on, but nobody measures it, and this computer takes no new job."},
		{with(1, 1), 30 * time.Minute, 24 * hour, cut + " The job goes on for 30 minutes, then it is suspended. If its caller is not back 24 hours after that, it ends."},
		{with(0, 2), 90 * time.Minute, hour, cut + " The job goes on for 90 minutes, then it is suspended. If its caller is not back 1 hour after that, it ends."},
		{with(1, 1), 0, 24 * hour, cut + " The job is suspended at once. If its caller is not back in 24 hours, it ends."},
		{with(1, 1), never, 24 * hour, cut + " The job goes on."},
		{with(1, 1), 30 * time.Minute, never, cut + " The job goes on for 30 minutes, then it is suspended. It waits until its caller is back."},
		{with(1, 1), 0, never, cut + " The job is suspended at once. It waits until its caller is back."},
	} {
		if got := Question(c.st, func() (time.Duration, time.Duration, error) { return c.suspend, c.end, nil }); got != c.want {
			t.Errorf("%+v, %s, %s:\n%s\nwant\n%s", c.st, c.suspend, c.end, got, c.want)
		}
	}
	if got := Question(with(1, 1), nil); got != cut {
		t.Errorf("without the times: %s", got)
	}
	if got := Question(with(1, 1), func() (time.Duration, time.Duration, error) { return hour, hour, errors.New("no") }); got != cut {
		t.Errorf("when they cannot be read: %s", got)
	}
}
