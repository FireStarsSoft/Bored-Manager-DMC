package agent

import (
	"slices"
	"strings"

	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// Match finds the work of each job in one round of one machine. seats are all that the agent knows, in the order in which they were
// given. What belongs to no seat here is a stray: it counts as load from outside. Stopped containers are neither.
//
// The first of these decides:
//
//  1. The label dmc.job. A container that has one belongs to that job or to nobody, whatever its other names say.
//  2. The compose project is the name of the project, "-" and the ID of the job.
//  3. The compose project or the name of the container was given with the job, and the container is not older than the seat.
//  4. A unit is named after the project and the ID, see unitOwner.
func Match(machine string, seats []wire.Watch, r read.Round) Found {
	seats = on(machine, seats)
	works := make([]wire.Work, len(seats))
	f := Found{Works: []wire.Work{}, Strays: []view.Stray{}}

	add := func(seat int, p view.Part) {
		w := &works[seat]
		w.Use.CPU += p.Use.CPU
		w.Use.Mem += p.Use.Mem
		w.Parts = append(w.Parts, p)
	}
	stray := func(name, job string, containers int, use view.Amount) {
		i := slices.IndexFunc(f.Strays, func(s view.Stray) bool { return s.Name == name && s.Job == job })
		if i < 0 {
			i = len(f.Strays)
			f.Strays = append(f.Strays, view.Stray{Machine: machine, Name: name, Job: job})
		}
		s := &f.Strays[i]
		s.Containers += containers
		s.Use.CPU += use.CPU
		s.Use.Mem += use.Mem
	}

	for _, c := range r.Containers {
		if !c.Running {
			continue
		}
		seat, bound := containerOwner(seats, c)
		if seat < 0 {
			name := c.Compose
			if name == "" {
				name = c.Name
			}
			stray(name, c.Job, 1, c.Use)
			continue
		}
		p := view.Part{Kind: "container", Name: c.Name, Use: c.Use, OOM: c.OOM}
		if c.Measured {
			p.Limit = &c.Limit
		}
		add(seat, p)
		if bound && c.Measured { // otherwise it may have limits of its own that nobody has seen
			f.Bound = append(f.Bound, c.ID)
		}
	}
	for _, u := range r.Units {
		if seat := unitOwner(seats, u.Name); seat >= 0 {
			add(seat, view.Part{Kind: "unit", Name: u.Name, Use: u.Use})
		} else {
			stray(u.Name, "", 0, u.Use)
		}
	}
	for i, w := range works {
		if len(w.Parts) > 0 {
			w.ID = seats[i].ID
			f.Works = append(f.Works, w)
		}
	}
	return f
}

// on returns the seats on one machine. One without a project or without a real ID would match names that have nothing to do with
// it, such as an empty one, so it is left out.
func on(machine string, seats []wire.Watch) []wire.Watch {
	var here []wire.Watch
	for _, w := range seats {
		if w.Machine == machine && w.Project != "" && isID(w.ID) {
			here = append(here, w)
		}
	}
	return here
}

// containerOwner returns the place of the seat that a container belongs to, or -1, and whether dmc may limit the container.
//
// The second is a protection for the containers of other projects, so it asks for more than the first: the container must be known
// to be newer than the seat, and a fixed name must begin with the name of the project.
func containerOwner(seats []wire.Watch, c read.Container) (seat int, bound bool) {
	fresh := func(w wire.Watch) bool { return !w.Look && !slices.Contains(w.Old, c.ID) }
	if c.Job != "" {
		i := slices.IndexFunc(seats, func(w wire.Watch) bool { return w.ID == c.Job })
		return i, i >= 0 && fresh(seats[i])
	}
	if i := slices.IndexFunc(seats, func(w wire.Watch) bool { return c.Compose == prefix(w) }); i >= 0 {
		return i, fresh(seats[i])
	}
	for i, w := range seats {
		if names := fixedNames(w, c); len(names) > 0 && fresh(w) {
			return i, slices.ContainsFunc(names, func(n string) bool { return ofProject(n, w.Project) })
		}
	}
	return -1, false
}

// fixedNames returns the names of a container that were given with the job.
func fixedNames(w wire.Watch, c read.Container) []string {
	var names []string
	if c.Compose != "" && c.Compose == w.Compose {
		names = append(names, c.Compose)
	}
	if c.Name != "" && slices.Contains(w.Containers, c.Name) {
		names = append(names, c.Name)
	}
	return names
}

// ofProject tells whether a name begins with that of the project, as a whole word: shop-db and shop_db, but not shopping-db.
func ofProject(name, project string) bool {
	rest, ok := strings.CutPrefix(name, project)
	return ok && (rest == "" || strings.ContainsRune("-_.", rune(rest[0])))
}

// unitOwner returns the place of the seat that a unit belongs to, or -1. Its name is dmc-, the project, "-" and the ID, and then
// nothing, or more after a "-" or ".". The longest one that fits decides.
//
// The project demo-j14 with the job j5 gives the same name as a part j5 of the job j14 of demo. So a name with a further ID in it
// belongs to nobody when the longer one has no seat. Taken for outside load by mistake it only makes the machine look fuller.
func unitOwner(seats []wire.Watch, unit string) int {
	name, ok := strings.CutPrefix(unit, "dmc-")
	if !ok {
		return -1
	}
	name = strings.TrimSuffix(strings.TrimSuffix(name, ".service"), ".scope")
	best, rest := -1, ""
	for i, w := range seats {
		after, ok := strings.CutPrefix(name, prefix(w))
		if ok && (after == "" || after[0] == '-' || after[0] == '.') && (best < 0 || len(after) < len(rest)) {
			best, rest = i, after
		}
	}
	more, _, _ := strings.Cut(rest, ".") // no project has a dot in its name
	if slices.ContainsFunc(strings.Split(more, "-"), isID) {
		return -1
	}
	return best
}

func prefix(w wire.Watch) string { return w.Project + "-" + w.ID }

// isID tells whether a text has the form of the ID of a job: j142.
func isID(s string) bool {
	digits, ok := strings.CutPrefix(s, "j")
	return ok && digits != "" && strings.Trim(digits, "0123456789") == ""
}
