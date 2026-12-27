package sched

import "strconv"

// gapSequences are about a machine that is read again after a while. Its first reading may be a low one, so it rests first. One
// step is five seconds.
func gapSequences() []sequence {
	const minute = 12
	wsl := ask{runner: "wsl"}
	roomy := func() setup { return flatNested(100, 100, 100, 100, 44).real() }
	inner := func(d *desk, mem float64) { d.sites["win-1/wsl"].room.Mem = gb(mem) }
	rests := func(d *desk, name, left string) {
		d.ok(d.machine(name).Why == name+" rests for "+left+" after a restart, a gap in its readings or a dropped job", "%s rests for %s: %q", name, left, d.machine(name).Why)
	}
	// lowFirst reads the inner machine again. Its containers come back after the first reading. K must not get what they need.
	lowFirst := func(d *desk) {
		d.sites["win-1/wsl"].unread = false
		inner(d, 44)
		d.at(d.t + 1)
		first := d.t
		d.waits("K")
		rests(d, "win-1/wsl", "1 min")
		inner(d, 30)
		d.at(first + minute - 1)
		rests(d, "win-1/wsl", "5 s")
		d.at(first + minute)
		d.ok(d.open("win-1/wsl"), "open after a minute: %q", d.machine("win-1/wsl").Why)
		d.waits("K")
		d.why("K", "win-1/wsl memory: outside load leaves 30 GiB, 40 GiB needed")
		inner(d, 44)
		d.at(first + 7*minute)
		d.ok(d.has("K"), "once the load is gone for good K gets its seat: %q", d.reason("K"))
	}

	var out []sequence
	for _, gap := range []int{6, 20} {
		out = append(out, seq("Gap: an inner machine that was not read for "+strconv.Itoa(gap)+" minutes while its agent went on", roomy, func(d *desk) {
			inner(d, 30)
			d.at(6 * minute)
			d.sub("K", 1, 40, wsl)
			d.waits("K")
			d.sites["win-1/wsl"].unread = true
			d.at((6 + gap) * minute)
			d.ok(d.open("win-1") && !d.open("win-1/wsl"), "only the inner one is closed: %+v", d.s.Machines())
			d.waits("K")
			lowFirst(d)
			d.ok(d.open("win-1"), "the machine around was read all the time")
		}))
	}
	return append(out,
		seq("Gap: an inner machine that is read again only after the controller and its agent are back", roomy, func(d *desk) {
			inner(d, 30)
			d.at(6 * minute)
			d.sub("K", 1, 40, wsl)
			d.sites["win-1/wsl"].unread = true
			d.at(d.t + 1)
			d.restart()
			d.back("K")
			d.at(d.t + minute)
			d.ok(d.open("win-1") && !d.open("win-1/wsl"), "the agent is back: %+v", d.s.Machines())
			lowFirst(d)
		}),
		seq("Gap: two machines that were duplicates for longer than 15 seconds both rest", func() setup { return office().real() }, func(d *desk) {
			d.sites["linux-1"].boot = "boot-win-1/wsl"
			d.at(2)
			d.ok(!d.open("linux-1") && !d.open("win-1/wsl"), "both are closed: %+v", d.s.Machines())
			d.sites["linux-1"].boot = "boot-linux-1"
			d.at(3)
			d.ok(d.open("linux-1") && d.open("win-1/wsl"), "15 seconds without a reading are no gap: %+v", d.s.Machines())
			d.sites["linux-1"].boot = "boot-win-1/wsl"
			d.at(6)
			d.sites["linux-1"].boot = "boot-linux-1"
			d.at(7)
			rests(d, "linux-1", "1 min")
			rests(d, "win-1/wsl", "1 min")
			d.ok(d.open("win-1"), "the machine around was read all the time: %q", d.machine("win-1").Why)
			d.at(7 + minute - 1)
			d.ok(!d.open("linux-1") && !d.open("win-1/wsl"), "for a minute: %+v", d.s.Machines())
			d.at(7 + minute)
			d.ok(d.open("linux-1") && d.open("win-1/wsl"), "and not longer: %+v", d.s.Machines())
		}),
		seq("Gap: a new connection without one brings no rest", roomy, func(d *desk) {
			for _, silent := range []int{0, 2} { // steps without a report: the next one comes 5 and 15 seconds after the last
				d.agent("win-1", false)
				d.at(d.t + silent)
				d.t++
				d.agent("win-1", true)
				d.ok(d.open("win-1") && d.open("win-1/wsl"), "after %d silent steps: %+v", silent, d.s.Machines())
			}
			d.agent("win-1", false)
			d.at(d.t + 3)
			d.t++
			d.agent("win-1", true)
			rests(d, "win-1", "1 min")
		}),
		seq("Gap: the longest rest counts", roomy, func(d *desk) {
			d.sites["win-1/wsl"].unread = true
			d.at(minute)
			d.sites["win-1/wsl"].unread = false
			d.newBoot("win-1/wsl")
			d.at(minute + 1)
			rests(d, "win-1/wsl", "5 min")
			d.sites["win-1/wsl"].unread = true
			d.at(5 * minute)
			d.sites["win-1/wsl"].unread = false
			d.at(5*minute + 1)
			rests(d, "win-1/wsl", "1 min") // the same moment as that of the restart
			d.at(5*minute + 2)
			d.sites["win-1/wsl"].unread = true
			d.at(5*minute + 8)
			d.sites["win-1/wsl"].unread = false
			d.at(5*minute + 9)
			rests(d, "win-1/wsl", "1 min") // later than that
		}),
	)
}
