package sched

// examples are the worked examples of the rules, with the usual limits and a report every five seconds.
func examples() []sequence {
	box := func(cpu, mem float64) func() setup { return func() setup { return one(cpu, mem).real() } }
	const small = 0.1
	const minute, hour = 12, 720 // steps
	return []sequence{
		seq("Example 1 one important job and small ones around it", box(20, 30), func(d *desk) {
			d.run("J1", 8, 6, ask{})
			d.run("J2", 4, 4, ask{})
			d.sub("I", 10, 10, ask{important: true})
			d.waits("I")
			d.ok(d.machine("m").Free.near(8, 20), "8/20 free")
			d.sub("J3", 2, 2, ask{})
			d.granted("J3", 0, "")
			d.ok(d.machine("m").Free.near(6, 18), "6/18 free")
			d.sub("J4", 1, 1, ask{})
			d.waits("J4")
			d.at(minute)
			d.finish("J2")
			d.at(minute + 1) // the second reading without work
			d.granted("I", minute+1, "")
			d.ok(d.machine("m").Free.near(0, 12), "0/12 free")
			d.waits("J4")
		}),
		seq("Example 2 Windows and its virtual machine never give the same memory twice", func() setup { return desktop().real() }, func(d *desk) {
			d.sub("W", 8, 11, ask{need: []string{"windows"}})
			d.granted("W", 0, "win")
			d.ok(d.machine("win-1").Free.Commit == gb(2.5), "2.5 GiB of commit left")
			d.sub("L", 8, 11, ask{runner: "wsl"})
			d.ok(d.machine("win-1/wsl").Free.near(22, 36), "the inner machine looks empty")
			d.waits("L")
			d.why("L", `^wsl: win-1 commit: 2\.5 GiB free, 11 GiB needed$`)
		}),
		seq("Example 3 free places, and still a small job waits", box(10, 10), func(d *desk) {
			d.run("A", 4, 4, ask{})
			d.run("B", 4, 4, ask{})
			d.sub("P", 6, 6, ask{})
			d.sub("K", 2, 2, ask{})
			d.ok(d.machine("m").Free.near(2, 2), "2/2 free")
			d.waits("P", "K")
			d.why("K", "would delay P")
		}),
		seq("Example 4 the tickets ahead count too", box(10, 10), func(d *desk) {
			d.run("R", small, 7, ask{})
			d.sub("P1", small, 4, ask{})
			d.sub("P2", small, 4, ask{})
			d.sub("K", small, 3, ask{})
			d.waits("P1", "P2", "K")
			d.finish("R")
			d.at(1)
			d.granted("P1", 1, "")
			d.granted("P2", 1, "")
			d.waits("K")
		}),
		seq("Example 5 a job that runs for days", box(10, 10), func(d *desk) {
			d.run("S", small, 4, ask{})
			d.at(4*hour - minute)
			d.sub("P", small, 8, ask{})
			d.sub("K", small, 3, ask{})
			d.waits("P", "K")
			d.at(4*hour - 1)
			d.waits("K")
			d.at(4 * hour)
			d.granted("K", 4*hour, "")
			d.finish("K")
			d.at(76*hour - minute - 1)
			d.sub("K2", small, 3, ask{})
			d.granted("K2", 76*hour-minute-1, "")
			d.at(76*hour - minute)
			d.finish("K2")
			d.at(76 * hour)
			d.sub("K3", small, 3, ask{})
			d.waits("K3")
			d.why("K3", "would delay P")
			d.waits("P")
		}),
		seq("Example 6 two sessions see the same free machine", func() setup { return office().real() }, func(d *desk) {
			d.sub("a", 14, 11, ask{runner: "linux"})
			d.sub("b", 14, 11, ask{runner: "linux"})
			d.granted("a", 0, "linux")
			d.waits("b")
			d.ok(d.machine("linux-1").Free.near(26, 9), "26/9 left")
			d.sub("c", 14, 11, ask{})
			d.granted("c", 0, "wsl")
		}),
		seq("Example 7 forty minutes without contact", box(40, 21), func(d *desk) {
			d.run("J", 1, 13, ask{use: 6, work: true})
			d.agent("m", false)
			d.at(40 * minute)
			d.sub("K", 1, 13, ask{})
			d.waits("K")
			d.ok(d.has("J"), "the seat is kept")
			d.ok(d.machine("m").Held.Mem == gb(13), "at the full amount")
		}),
	}
}
