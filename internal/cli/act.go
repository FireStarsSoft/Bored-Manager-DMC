package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/site"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// act sends one line that changes something and says what came of it. What it says is for people, so it goes to stderr.
func act(s streams, kind string, body any, done func(wire.Answer) string) int {
	d, err := newDesk()
	if err != nil {
		return s.fail(err)
	}
	defer d.close()
	return d.act(s, kind, body, done)
}

func (d *desk) act(s streams, kind string, body any, done func(wire.Answer) string) int {
	a, err := d.ask(kind, body)
	var f *failure
	if one, ok := body.(wire.One); ok && d.cut && errors.As(err, &f) && f.code == codeGone {
		s.say("%s is over: %v", one.ID, err) // the line that was cut had arrived
		return codeOK
	}
	if err != nil {
		return s.fail(err)
	}
	s.say("%s", done(a))
	return codeOK
}

func release(c command, args []string, s streams) int {
	return byID(c, args, s, wire.KindRelease, released)
}

func released(id string, a wire.Answer) string {
	if a.Job == nil || a.Job.Phase != view.PhaseClosing {
		return id + " has given its seat back"
	}
	text := id + " is closing: its seat is free when nothing of it runs any more"
	if parts := a.Job.Parts; len(parts) > 0 {
		var names []string
		for _, p := range parts {
			names = append(names, p.Kind+" "+p.Name)
		}
		text += ". Still there: " + strings.Join(names, ", ")
	}
	return text
}

func cancel(c command, args []string, s streams) int {
	return byID(c, args, s, wire.KindCancel, func(id string, _ wire.Answer) string { return id + " is out of the queue" })
}

func drop(c command, args []string, s streams) int {
	return byID(c, args, s, wire.KindDrop, func(id string, a wire.Answer) string {
		if a.Job == nil || a.Job.Machine == "" {
			return id + " is removed"
		}
		return id + " is removed. " + a.Job.Machine + " takes no new job until its load has been measured again; what still runs there counts as other load"
	})
}

func byID(c command, args []string, s streams, kind string, done func(id string, a wire.Answer) string) int {
	id, code, ok := c.parse(newFlags(c.name), args, s)
	if !ok {
		return code
	}
	return act(s, kind, wire.One{ID: id}, func(a wire.Answer) string { return done(id, a) })
}

func pause(c command, args []string, s streams) int {
	f := newFlags(c.name)
	var most time.Duration
	lasting(f, "for", "open it again by itself after this `time`, such as 2h; not given: only dmc resume does", time.Second, &most)
	name, code, ok := c.parse(f, args, s)
	if !ok {
		return code
	}
	return act(s, wire.KindPause, wire.Pause{Machine: name, Paused: true, For: int64(most / time.Second)}, func(a wire.Answer) string {
		text := name + " takes no new job until dmc resume " + name
		if most > 0 {
			text = name + " takes no new job for " + view.Ago(most)
		}
		if len(a.Left) == 0 {
			return text + ". No job has a seat there"
		}
		text += ". Still there:"
		for _, j := range a.Left {
			text += fmt.Sprintf("\n  %s %s of %s on %s, %s", j.ID, j.Name, j.Project, j.Machine, lasted(j))
		}
		return text
	})
}

func resume(c command, args []string, s streams) int {
	name, code, ok := c.parse(newFlags(c.name), args, s)
	if !ok {
		return code
	}
	d, err := newDesk()
	if err != nil {
		return s.fail(err)
	}
	defer d.close()
	return d.act(s, wire.KindPause, wire.Pause{Machine: name}, func(wire.Answer) string { return name + " is no longer paused" + d.stillClosed(name) })
}

// stillClosed says that the end of a pause has not opened a machine, because it is untested. Whoever has typed dmc resume would else take it
// for open. When it cannot be seen nothing is said: the pause is over all the same.
func (d *desk) stillClosed(name string) string {
	a, err := d.look(wire.Read{What: "machines"})
	if err != nil {
		return ""
	}
	for name != "" { // it, then the one around it
		i := slices.IndexFunc(a.Machines, func(m view.Machine) bool { return m.Name == name || m.ID == name })
		if i < 0 {
			break
		}
		if m := a.Machines[i]; m.Untested {
			does := "tests it and opens it"
			if !site.Afar(a, m.Name) { // jobs are only typed there, and there is nothing to test
				does = "opens it"
			}
			return fmt.Sprintf(", but it stays closed: %s is not tested yet. dmc agent add %s %s", m.Name, m.Name, does)
		}
		name = a.Machines[i].Parent
	}
	return ""
}

func allow(c command, args []string, s streams) int {
	f := newFlags(c.name)
	project := f.String("project", "", "the `name` of the project; needed")
	until := f.String("until", "", "the last `day`, such as 2027-01-31; needed. One that is over takes the right back")
	name, code, ok := c.parse(f, args, s)
	if !ok {
		return code
	}
	day, err := time.Parse(time.DateOnly, *until)
	switch {
	case *project == "":
		s.say("allow: say who: --project <name>")
		return codeWrong
	case err != nil:
		s.say("allow: say until when, a day such as --until 2027-01-31")
		return codeWrong
	}
	d, err := newDesk()
	if err != nil {
		return s.fail(err)
	}
	defer d.close()
	// The day ends at midnight where the people are. This computer may have another zone, so the controller is asked.
	now, err := d.look(wire.Read{What: "machines"})
	if err != nil {
		return s.fail(err)
	}
	end := time.Date(day.Year(), day.Month(), day.Day()+1, 0, 0, 0, 0, zone(now))
	return d.act(s, wire.KindAllow, wire.Allow{Machine: name, Project: *project, Until: end}, func(wire.Answer) string {
		if !end.After(now.Made) {
			return *project + " may no longer use " + name
		}
		return fmt.Sprintf("%s may use %s until the end of %s", *project, name, day.Format(time.DateOnly))
	})
}
