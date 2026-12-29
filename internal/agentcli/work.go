package agentcli

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/hold"
	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// lookNow measures drives for a command that is about to start on one of them.
func lookNow(list []conf.Drive) (all []hold.Seen) {
	var ask []read.Drive
	for _, d := range list {
		ask = append(ask, read.Drive(d))
	}
	for _, s := range read.Look(ask) {
		all = append(all, hold.Seen{Drive: conf.Drive(s.Drive), Size: s.Size, Free: s.Free, Gone: s.Gone})
	}
	return all
}

// jobsOn says which jobs of dmc run --there work on a drive, or nothing. Another job was given no drive, so it does not matter here. On a drive
// that is away nobody can look: then it says which ones were sent there.
func (c *driveCommand) jobsOn(u usedDrive) string {
	var names []string
	if u.Gone != "" {
		for _, n := range hold.Placed(hold.Options{Config: c.files.Config}, u.Folder) {
			if name := n.Job + " of " + n.Project; !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		if len(names) == 0 {
			return ""
		}
		return fmt.Sprintf("%s is not there, and nobody can tell whether these jobs have ended on it: %s.", u.Name, strings.Join(names, ", "))
	}
	list, err := c.held(u.Folder)
	if err != nil {
		return fmt.Sprintf("Nobody can tell whether a job works on %s: %v.", u.Name, err)
	}
	for _, h := range list {
		of := slices.DeleteFunc(slices.Clone(list), func(o hold.Held) bool { return o.Project != h.Project || o.Job != h.Job })
		if name := named(h.Job, h.Project, together(of)); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("At work on %s: %s.", u.Name, strings.Join(names, ", "))
}

// together is how the commands of one job stand. Nobody is connected to it when that is so for all of them, and what comes for it is what comes
// for the last one.
func together(list []hold.Held) (j view.Job) {
	later := func(all ...time.Time) time.Time { return slices.MaxFunc(all, time.Time.Compare) }
	still, stays, never := true, false, false
	for _, h := range list {
		switch {
		case !h.Suspended.IsZero():
			j.Suspended, j.Ends = later(j.Suspended, h.Suspended), later(j.Ends, h.Ends)
			never = never || h.Ends.IsZero()
		case h.Cut.IsZero():
			return view.Job{}
		default:
			still, stays = false, stays || h.Suspends.IsZero()
			j.Suspends = later(j.Suspends, h.Suspends)
		}
		j.Cut = later(j.Cut, h.Cut)
	}
	switch {
	case !still:
		j.Suspended, j.Ends = time.Time{}, time.Time{}
		if stays {
			j.Suspends = time.Time{}
		}
	case never:
		j.Ends = time.Time{}
	}
	return j
}
