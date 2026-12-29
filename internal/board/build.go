package board

import (
	"fmt"
	"slices"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Refused is an error of [Build] about the question itself: answer it with this code. Any other error means that the history could
// not be read.
type Refused struct {
	Code   sched.Code
	Reason string
}

func (r *Refused) Error() string { return r.Reason }

const (
	kept      = 90 * 24 * time.Hour // the history goes back so far
	mineSince = 7 * 24 * time.Hour  // dmc mine shows jobs that ended since then
	loadSince = 24 * time.Hour      // the lines over time without a From
)

// Build answers one read command. from is the machine that asked: it decides which runners a project can reach.
func Build(n *Now, p Past, q wire.Read, from string) (*view.Answer, error) {
	a := &view.Answer{Format: view.Version, Made: day(n.Made), Controller: controller(n)}
	switch q.What {
	case "machines", "queue", "job":
		a.Machines, a.Runners, a.Strays = machines(n), runners(n, q.Project, from), list(n.Live.Strays)
		a.Speeds = speeds(n)
	}
	switch q.What {
	case "queue", "job", "mine":
		a.Running, a.Waiting = live(n, p)
	}
	var err error
	switch q.What {
	case "machines", "queue":
	case "job":
		err = detail(a, n, p, q)
	case "mine":
		err = mine(a, n, p, q)
	case "history":
		err = history(a, n, p, q)
	case "curves":
		a.Curves, err = courses(n, p, q)
	default:
		err = &Refused{sched.CodeInvalid, fmt.Sprintf("there is nothing to read with the name %q", q.What)}
	}
	if err != nil {
		return nil, err
	}
	return a, nil
}

func mine(a *view.Answer, n *Now, p Past, q wire.Read) error {
	if q.Project == "" {
		return &Refused{sched.CodeInvalid, "say whose jobs: --project <name>"}
	}
	other := func(j view.Job) bool { return j.Project != q.Project }
	a.Running, a.Waiting = slices.DeleteFunc(a.Running, other), slices.DeleteFunc(a.Waiting, other)
	all, err := ended(n, p, n.Made.Add(-mineSince), "")
	if err != nil {
		return err
	}
	return page(a, n, slices.DeleteFunc(all, func(r record) bool { return r.Project != q.Project }), q)
}

// detail fills in the one job that was asked for: from the state, or from the history when it is over.
func detail(a *view.Answer, n *Now, p Past, q wire.Read) error {
	if q.ID == "" {
		return &Refused{sched.CodeInvalid, "say which job: its ID"}
	}
	for _, j := range slices.Concat(a.Running, a.Waiting) {
		if j.ID == q.ID {
			a.Job = &j
		}
	}
	if a.Job == nil {
		found, err := ended(n, p, n.Made.Add(-kept), q.ID)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return &Refused{sched.CodeGone, fmt.Sprintf("there is no job %q", q.ID)}
		}
		j, err := found[0].job(n)
		if err != nil {
			return fmt.Errorf("the history of %s is damaged: %w", q.ID, err)
		}
		a.Job = &j
	}
	j := a.Job
	if j.Position > mostChoices {
		j.Choices = n.choices(j.ID)
	}
	if w, known := p.Work(j.Project, j.Name); known {
		j.Earlier = &w
	}
	var err error
	if j.Moments, err = moments(n, p, j); err != nil || !q.Load {
		return err
	}
	a.Load, err = jobLoad(n, p, j)
	return err
}

func history(a *view.Answer, n *Now, p Past, q wire.Read) error {
	from, to := n.Made.Add(-kept), n.Made
	if q.From.After(from) {
		from = q.From
	}
	if !q.To.IsZero() && q.To.Before(to) {
		to = q.To
	}
	all, err := ended(n, p, from, "")
	if err != nil {
		return err
	}
	all = slices.DeleteFunc(all, func(r record) bool {
		return r.Ended.After(to) || q.Project != "" && r.Project != q.Project || q.Name != "" && r.Name != q.Name
	})
	a.Works = works(p, all)
	if err := page(a, n, all, q); err != nil || !q.Load {
		return err
	}
	if q.From.IsZero() {
		from = to.Add(-loadSince)
	}
	a.Load, err = machineLoad(n, p, from, to)
	return err
}

func controller(n *Now) view.Controller {
	return view.Controller{Version: n.Version, Started: day(n.Started), Machine: n.Conf.Here, Trouble: n.Trouble, Offset: n.Conf.Offset, Refresh: n.Conf.Timing.Refresh.Milliseconds(), Times: times(n)}
}

// times lists every limit of [times] under its name in machines.toml.
func times(n *Now) map[string]int64 {
	s, t, out := n.Conf.Sched.Times, n.Conf.Timing, map[string]int64{}
	for name, d := range map[string]time.Duration{
		"stale": s.Stale, "warm_agent": s.WarmAgent, "warm_boot": s.WarmBoot, "warm_drop": s.WarmDrop, "load_window": s.LoadWindow,
		"holder_lost": s.HolderLost, "idle": s.Idle, "grace": s.Grace, "keep_parked": s.KeepParked, "door_window": s.DoorWindow,
		"head_start": s.HeadStart, "long_run": s.LongRun, "long_wait": s.LongWait, "closed_door": s.ClosedDoor, "keep_finished": s.KeepFinished,
		"beat": t.Beat, "answer": t.Answer, "tick": t.Tick, "late": t.Late,
	} {
		out[name] = seconds(d)
	}
	return out
}

// day is a time of day as it is given out: in UTC and in whole seconds.
func day(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

// wall is the time of day of a point. For one from before the start of the controller it is too late, see [sched.Clock.Wall].
func (n *Now) wall(p sched.Point) time.Time { return day(n.Clock.Wall(p, n.Made)) }

func seconds(d time.Duration) int64 { return int64(d / time.Second) }

// list makes [] of a list with nothing in it: null would mean that the command does not give it.
func list[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}
