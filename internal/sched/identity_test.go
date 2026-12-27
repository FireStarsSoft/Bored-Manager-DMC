package sched

import "slices"

// identitySequences are about agents that say the identity of another machine. One step is five seconds.
func identitySequences() []sequence {
	const minute = 12
	everything := func() setup { return office().real() }
	win, wsl, linux := ask{runner: "win"}, ask{runner: "wsl"}, ask{runner: "linux"}

	// as sends a report of the machine name by an agent that runs on the kernel boot.
	as := func(d *desk, name, boot string) Result {
		return d.apply(Report{Machine: name, Readings: []Reading{{Machine: name, Boot: boot, Total: d.sites[name].total}}})
	}
	duplicate := func(d *desk, name string) bool { return regexpMatch("duplicate kernel", d.machine(name).Why) }
	allOpen := func(d *desk, when string) {
		for _, m := range d.s.Machines() {
			d.ok(m.Open, "%s: %s is open: %q", when, m.Name, m.Why)
		}
	}

	return []sequence{
		seq("Identity: two that say the same are closed and end no job, until one says something else", everything, func(d *desk) {
			d.run("J", 1, 1, linux)
			d.run("L", 1, 1, wsl)
			d.sites["linux-1"].boot = "boot-win-1/wsl"
			d.at(20 * minute)
			d.ok(duplicate(d, "linux-1") && duplicate(d, "win-1/wsl") && d.open("win-1"), "both are closed, the machine around is not: %+v", d.s.Machines())
			d.ok(d.has("J", "L") && d.machine("linux-1").Restarts == 0 && d.machine("win-1/wsl").Restarts == 0, "nothing has restarted")
			d.sites["linux-1"].boot = "boot-linux-1"
			d.at(20*minute + 1)
			d.ok(!duplicate(d, "win-1/wsl") && !duplicate(d, "linux-1"), "over at once: %+v", d.s.Machines())
			d.at(21*minute + 1)
			allOpen(d, "after the rest that follows a gap in the readings")
			d.ok(d.has("J", "L"), "the jobs are there")
		}),
		seq("Identity: or until one says nothing for 15 seconds; then it is a restart of the other one", everything, func(d *desk) {
			d.run("J", 1, 1, linux)
			d.run("L", 1, 1, wsl)
			d.sites["win-1"].away = true
			d.sites["linux-1"].boot = "boot-win-1/wsl"
			d.at(3)
			d.ok(duplicate(d, "linux-1") && duplicate(d, "win-1/wsl") && d.has("J"), "after 15 seconds both are closed, J is there")
			d.at(4)
			d.ended("J", CauseLost, 4)
			d.ok(!duplicate(d, "linux-1") && !duplicate(d, "win-1/wsl") && d.has("L"), "after 20 seconds linux-1 has restarted: %+v", d.s.Machines())
			d.at(4 + 5*minute - 1)
			d.ok(!d.open("linux-1"), "it rests")
			d.at(4 + 5*minute)
			d.ok(d.open("linux-1"), "for 5 minutes: %q", d.machine("linux-1").Why)

			d.sites["win-1"].away = false
			d.at(d.t + 1)
			d.ok(duplicate(d, "linux-1") && duplicate(d, "win-1/wsl") && d.has("L"), "both say it again: %+v", d.s.Machines())
			d.sites["linux-1"].boot = "boot-linux-1"
			d.at(d.t + 1 + 5*minute)
			allOpen(d, "with its own name")
			d.ok(d.has("L"), "L was never touched")
		}),
		seq("Identity: a job that a wrong name has ended still runs, and its place is not given away", everything, func(d *desk) {
			d.run("J", 1, 15, ask{runner: "linux", use: 15, work: true})
			d.at(10 * minute)
			d.sites["controller"].away = true
			d.at(11 * minute)
			d.sites["linux-1"].boot = "boot-controller"
			d.sites["linux-1"].room.Mem -= gb(15) // no job any more, so what it uses is outside load
			d.at(11*minute + 1)
			d.ended("J", CauseLost, 11*minute+1)
			d.sub("k", 1, 10, linux)
			d.at(16*minute + 1)
			d.ok(d.open("linux-1"), "open: %q", d.machine("linux-1").Why)
			d.waits("k")
			d.why("k", "outside load leaves 5 GiB, 10 GiB needed")
		}),
		seq("Identity: what was said before a restart of the controller is no reason", everything, func(d *desk) {
			d.sites["linux-1"].away = true
			d.at(minute)
			d.sites["controller"].boot = "boot-linux-1"
			d.at(2 * minute)
			d.ok(d.machine("controller").Restarts == 1, "the identity of linux-1 is stored for the controller")
			d.sites["controller"].away, d.sites["linux-1"].away = true, false
			for range 2 {
				d.restart()
				d.at(d.t + 2*minute)
				d.ok(d.open("linux-1") && !duplicate(d, "controller"), "linux-1 is open, the silent one is only silent: %+v", d.s.Machines())
			}
			d.sites["controller"].away, d.sites["controller"].boot = false, "boot-controller"
			d.at(d.t + 1 + 5*minute)
			allOpen(d, "all with their own names")
		}),
		seq("Identity: two agents with each other's name count as restarted, and again when it is corrected", everything, func(d *desk) {
			d.run("J", 1, 1, linux)
			d.sites["linux-1"].boot, d.sites["controller"].boot = "boot-controller", "boot-linux-1"
			d.at(2)
			d.ended("J", CauseLost, 2)
			d.at(2 + 5*minute)
			allOpen(d, "two agents that say different things are no duplicates")
			d.sites["linux-1"].boot, d.sites["controller"].boot = "boot-linux-1", "boot-controller"
			d.at(d.t + 2 + 5*minute)
			allOpen(d, "corrected")
		}),
		seq("Identity: an inner machine is looked at by itself", everything, func(d *desk) {
			d.run("L", 1, 1, wsl)
			d.run("W", 1, 1, win)
			d.sites["win-1/wsl"].boot = "boot-linux-1"
			d.at(2 * minute)
			d.ok(d.open("win-1") && duplicate(d, "win-1/wsl") && duplicate(d, "linux-1") && d.has("L", "W"), "win-1 is open: %+v", d.s.Machines())
			d.sites["win-1/wsl"].boot = "boot-win-1/wsl"
			d.at(3*minute + 2)
			allOpen(d, "again")
			d.ok(d.has("L", "W"), "the jobs are there")
		}),
		seq("Identity: with the one around it, what is said of the inner one is not used either", everything, func(d *desk) {
			d.run("L", 1, 1, wsl)
			d.sites["win-1"].boot = "boot-linux-1"
			d.at(20 * minute)
			d.ok(d.has("L") && duplicate(d, "win-1") && !d.open("win-1/wsl"), "L stays, both are closed: %+v", d.s.Machines())
			d.sites["win-1"].boot = "boot-win-1"
			d.at(21*minute + 2)
			allOpen(d, "again")
			d.ok(d.has("L"), "L is there")
		}),
		seq("Identity: a machine that restarted while the controller was off has lost its jobs", everything, func(d *desk) {
			d.run("J", 1, 1, linux)
			d.run("L", 1, 1, wsl)
			d.sites["linux-1"].boot = "boot-linux-1-new"
			d.restart()
			d.ended("J", CauseLost, 0)
			d.ok(d.has("L") && d.machine("linux-1").Restarts == 1, "it has restarted: %+v", d.machine("linux-1"))
		}),
		seq("Identity: the agents of a Windows and a Linux machine with each other's name are refused and change nothing", everything, func(d *desk) {
			d.run("J", 1, 1, linux)
			d.run("W", 1, 1, win)
			before := d.s.Machines()
			d.sites["win-1"].away, d.sites["linux-1"].away = true, true
			outer := Reading{Machine: "linux-1", Boot: "boot-win-1", Total: d.sites["win-1"].total}
			inner := Reading{Machine: "win-1/wsl", Boot: "boot-win-1/wsl", Total: d.sites["win-1/wsl"].total}
			swapped := func() {
				for what, r := range map[string]Report{
					"the virtual machine is read":       {Readings: []Reading{outer, inner}},
					"it does not run":                   {Readings: []Reading{outer}, NotRunning: []string{"win-1/wsl"}},
					"it cannot be read":                 {Readings: []Reading{outer}, Troubles: []Trouble{{"win-1/wsl", "it cannot be read"}}},
					"nothing is said about it":          {Readings: []Reading{outer}},
					"nothing, and it is the first time": {Readings: []Reading{outer}, NewConnection: true},
				} {
					r.Machine = "linux-1"
					d.code(d.apply(r), CodeInvalid, "the Windows agent as linux-1, "+what)
				}
				d.code(as(d, "win-1", "boot-linux-1"), CodeInvalid, "the Linux agent as win-1")
			}
			d.sites["win-1"].total.Commit = 0 // what a Linux agent sends
			swapped()
			d.ok(slices.Equal(before, d.s.Machines()) && d.has("J", "W"), "nothing has changed: %+v", d.s.Machines())
			d.at(10 * minute)
			swapped()
			d.ok(d.has("J", "W") && d.machine("linux-1").Restarts == 0 && d.machine("win-1").Restarts == 0, "nor when the right agents are silent")
		}),
		seq("Identity: an unknown name is refused and changes nothing", everything, func(d *desk) {
			before := d.s.Machines()
			r := d.apply(Report{Machine: "stranger", Readings: []Reading{{Machine: "stranger", Boot: "boot-controller", Total: d.sites["controller"].total}}})
			d.code(r, CodeInvalid, "the report")
			d.ok(regexpMatch("stranger is not configured; it runs on the kernel of controller", r.Reason), "%q", r.Reason)
			d.ok(slices.Equal(before, d.s.Machines()), "nothing has changed")
		}),
	}
}
