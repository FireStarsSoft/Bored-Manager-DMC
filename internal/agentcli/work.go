package agentcli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/hold"
	"github.com/FireStarsSoft/DevMachinesController/internal/read"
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
	add := func(n hold.Name) {
		if name := n.Job + " of " + n.Project; !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if u.Gone != "" {
		for _, n := range hold.Placed(hold.Options{Config: c.files.Config}, u.Folder) {
			add(n)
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
		add(h.Name)
	}
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("At work on %s: %s.", u.Name, strings.Join(names, ", "))
}
