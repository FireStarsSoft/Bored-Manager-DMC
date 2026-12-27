package sched

import (
	"slices"
	"time"
)

// restartSequences are about what goes on over a restart of the controller.
func restartSequences() []sequence {
	real := func(cpu, mem float64) func() setup { return func() setup { return one(cpu, mem).real() } }
	const small = 0.1
	const lost = 18 // steps of five seconds until a silent command counts as gone
	win, wsl := ask{runner: "win"}, ask{runner: "wsl"}

	return []sequence{
		seq("Release: after a restart of the controller the command from before still counts as the holder", func() setup { return desktop().real() }, func(d *desk) {
			d.run("a", 1, 6, win)
			d.at(12)
			d.restart()
			d.code(d.release("a"), CodeHeld, "before it could come back")
			d.at(15)
			d.code(d.hold("a", ""), CodeOK, "it comes back")
			d.at(20)
			d.ok(d.job("a").Phase == PhaseRunning, "it runs: %s", d.job("a").Phase)
			d.restart()
			d.at(20 + lost - 1)
			d.code(d.release("a"), CodeHeld, "after 85 seconds")
			d.at(20 + lost)
			d.code(d.release("a"), CodeOK, "after 90 seconds")
		}),
		seq("Release: so does a step", func() setup { return desktop().real() }, func(d *desk) {
			d.run("a", 1, 6, ask{runner: "win", seatOnly: true})
			d.hold("a", "s1")
			d.restart()
			d.code(d.release("a"), CodeHeld, "before the step could come back")
			d.at(lost - 1)
			d.code(d.release("a"), CodeHeld, "after 85 seconds")
			d.at(lost)
			d.code(d.release("a"), CodeOK, "after 90 seconds")
			d.at(lost + 2)
			d.ended("a", CauseReleased, lost+1)
		}),
		seq("Release: so does a step in a seat that is closing", real(10, 10), func(d *desk) {
			d.run("a", small, 6, ask{})
			d.hold("a", "s1")
			d.done("a", "")
			d.restart()
			d.code(d.release("a"), CodeHeld, "before the step could come back")
			d.at(lost - 1)
			d.code(d.release("a"), CodeHeld, "after 85 seconds")
			d.at(lost)
			d.code(d.release("a"), CodeOK, "after 90 seconds")
		}),
		seq("Release: a seat that is closing stays closing, also after a restart", real(10, 10), func(d *desk) {
			d.run("a", small, 6, ask{work: true})
			d.done("a", "")
			d.restart()
			d.code(d.release("a"), CodeOK, "its first command has ended, so nobody holds it")
			d.ok(d.job("a").Phase == PhaseClosing, "its work goes on: %s", d.job("a").Phase)
		}),
		seq("Release: a seat that nobody has ever held can be given back at once after a restart", real(10, 10), func(d *desk) {
			d.run("a", small, 6, ask{seatOnly: true})
			d.restart()
			d.code(d.release("a"), CodeOK, "release")
		}),
		seq("Steps: after a restart of the controller the command from before comes first", real(10, 10), func(d *desk) {
			d.run("a", small, 6, ask{})
			id := d.tasks["a"].id
			hold := func(who string) Result { return d.apply(Hold{ID: id, Who: who, Step: "s", From: "m"}) }
			done := func(who string) Result { return d.apply(Done{ID: id, Who: who, Step: "s"}) }
			d.code(hold("one"), CodeOK, "the first one")
			d.restart()
			d.code(hold("two"), CodeHeld, "another one, before the first could come back")
			d.code(done("two"), CodeHeld, "and its end")
			d.code(hold("one"), CodeOK, "the first one comes back")
			d.restart()
			d.at(lost - 1)
			d.code(hold("two"), CodeHeld, "after 85 seconds")
			d.at(lost)
			d.code(done("two"), CodeOK, "after 90 seconds the end of another one")
			d.finish("a")
			d.at(lost + 5)
			d.ok(d.job("a").Phase == PhaseClosing, "which does not mean that the first one has ended: %s", d.job("a").Phase)
			d.code(hold("two"), CodeOK, "now another one may take its place")
			d.code(hold("one"), CodeHeld, "and the first is too late")
			d.at(3 * lost) // two says nothing any more and is cut off
			d.restart()
			d.code(hold("one"), CodeOK, "a restart gives a step that was cut off before no further protection")
			d.code(done("one"), CodeOK, "the end")
			d.at(3*lost + 2)
			d.ended("a", CauseReleased, 3*lost+2)
		}),
		seq("Restart: a commit limit that counts from now on is not known before the first reading", func() setup {
			c := desktop().real()
			c.cfg.Machines[0].CountCommit = false
			c.sites["win-1"].total.Commit, c.sites["win-1"].room.Commit = 0, -gb(8)
			return c
		}, func(d *desk) {
			d.run("W", 1, 1, win)
			d.cfg.Machines = slices.Clone(d.cfg.Machines)
			d.cfg.Machines[0].CountCommit = true
			s, err := Restore(d.cfg, d.s.Snapshot())
			if err != nil {
				d.ok(false, "restore: %v", err)
				return
			}
			d.s = s
			for _, k := range d.tasks {
				k.waits, k.holders = false, map[string]bool{}
			}
			d.code(d.sub("k", 1, 5, win), CodeOK, "a request before the first reading")
			d.code(d.sub("l", 1, 5, wsl), CodeOK, "one for the machine inside")
			d.why("k", "no contact")
			d.sites["win-1"].total.Commit, d.sites["win-1"].room.Commit = gb(72), gb(13.5)
			d.at(1)
			d.ok(d.has("W") && d.machine("win-1").Restarts == 0, "the job stays, the machine is the same")
			d.code(d.sub("n", 1, 65, win), CodeImpossible, "more than the limit, once it is known")
			d.at(12)
			d.waits("k", "l")
			d.at(13)
			d.granted("k", 13, "win")
			d.granted("l", 13, "wsl")
		}),
		seq("Restart: another head start puts the queue in its order", func() setup { return one(10, 10) }, func(d *desk) {
			d.run("J", small, 10, ask{})
			d.sub("n", small, 5, ask{})
			d.at(30)
			d.sub("i", small, 5, ask{important: true})
			d.ok(d.queue() == "i,n", "an hour ahead: %s", d.queue())
			d.cfg.Times.HeadStart = 10 * time.Minute
			d.restart()
			d.ok(d.queue() == "n,i" && d.job("n").Position == 1, "ten minutes ahead: %s", d.queue())
			d.cfg.Times.HeadStart = time.Hour
			d.restart()
			d.ok(d.queue() == "i,n", "an hour ahead: %s", d.queue())
		}),
		seq("Restart: the 4 hours of a job and the 72 hours of a ticket go on where they were", func() setup { return one(10, 10) }, func(d *desk) {
			again := func() {
				d.restart()
				d.hold("S", "")
				d.back("p")
			}
			d.run("S", small, 4, ask{})
			d.sub("p", small, 8, ask{})
			d.at(180)
			again()
			d.at(239)
			d.sub("k", small, 3, ask{})
			d.waits("k")
			d.at(240)
			d.granted("k", 240, "")
			d.finish("k")
			d.at(70 * 60)
			again()
			d.at(72*60 - 1)
			d.run("k1", small, 3, ask{})
			d.finish("k1")
			d.at(72 * 60)
			d.sub("k2", small, 3, ask{})
			d.waits("k2")
			d.why("k2", "would delay p")
		}),
	}
}
