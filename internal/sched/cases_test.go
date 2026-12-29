package sched

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// caseSequences are cases that a careful reader found by hand: each of them was wrong once, or was right without any test
// that would have noticed the opposite.
func caseSequences() []sequence {
	wide := func(cpu, mem float64) func() setup { return func() setup { return one(cpu, mem) } }
	real := func(cpu, mem float64) func() setup { return func() setup { return one(cpu, mem).real() } }
	win, wsl := ask{runner: "win"}, ask{runner: "wsl"}
	const small = 0.1
	const minute = 12 // steps of five seconds
	allow := func(projects ...string) func(*Config) {
		return func(c *Config) { c.Runners[len(c.Runners)-1].Allow = projects }
	}
	lab := func(project string) ask { return ask{runner: "lab", project: project} }

	return []sequence{
		// Which runners a waiting ticket may still get.
		seq("Approval: withdrawn while a ticket waits, it gets no seat there and holds no door", func() setup { return office("demo", "shop") }, func(d *desk) {
			d.run("full", 0.5, 3, lab("demo"))
			d.sub("k", 0.5, 5, lab("demo"))
			d.sub("s", 0.5, 2, lab("shop"))
			d.waits("k", "s")
			d.why("s", "would delay k")
			d.at(1)
			d.reconfigure(allow("shop"))
			d.granted("s", 1, "lab")
			d.why("k", "^lab: demo is not approved for it$")
			d.ok(d.has("full"), "the running job stays")
			d.finish("full")
			d.finish("s")
			d.at(3)
			d.waits("k")
			d.reconfigure(allow("shop", "demo"))
			d.granted("k", 3, "lab")
		}),
		seq("Approval: withdrawn while the controller was away", func() setup { return office("demo") }, func(d *desk) {
			d.run("full", 0.5, 3, lab("demo"))
			d.sub("k", 0.5, 5, lab("demo"))
			d.cfg.Runners = slices.Clone(d.cfg.Runners)
			allow()(&d.cfg)
			d.restart()
			d.back("k")
			d.hold("full", "")
			d.at(2)
			d.finish("full")
			d.at(3)
			d.waits("k")
			d.why("k", "^lab: demo is not approved for it$")
		}),
		seq("Labels: a runner that loses one, or is gone, takes no ticket that needs it", func() setup { return office() }, func(d *desk) {
			d.run("J", 1, 18, ask{runner: "linux"})
			d.sub("k", 1, 10, ask{need: []string{"kvm"}})
			d.sub("n", 1, 10, ask{runner: "linux"})
			d.reconfigure(func(c *Config) { c.Runners[0].Labels = []string{"linux", "x64"} })
			d.finish("J")
			d.waits("k")
			d.why("k", "^linux: it lacks the label kvm$")
			d.granted("n", 0, "linux")
			d.at(1)
			d.reconfigure(func(c *Config) { c.Runners = c.Runners[1:] })
			d.waits("k")
			d.why("k", "^linux: it is no longer configured$")
			d.ok(d.has("n"), "the job on it goes on")
		}),
		seq("Size: a ticket from before the first reading that can never fit stays, and says why", func() setup {
			c := one(20, 20)
			c.sites["m"].unread = true
			return c
		}, func(d *desk) {
			d.code(d.sub("big", 1, 50, ask{important: true, project: "demo"}), CodeOK, "50 GiB on an unknown machine")
			d.why("big", "no contact")
			d.sites["m"].unread = false
			d.at(10)
			d.waits("big")
			d.why("big", "^r-m: m has 20 GiB of memory for jobs, 50 GiB are asked for$")
			d.sub("k", 1, 20, ask{})
			d.granted("k", 10, "")
			d.code(d.sub("other", 1, 1, ask{important: true, project: "demo"}), CodeInvalid, "it still is the important ticket of its project")
		}),
		seq("Size: a machine that comes back smaller", wide(20, 20), func(d *desk) {
			d.run("J", 1, 10, ask{})
			d.sub("k", 1, 15, ask{})
			d.sites["m"].total.Mem, d.sites["m"].room.Mem = gb(12), gb(10)
			d.reboot("m")
			d.at(10)
			d.waits("k")
			d.why("k", "^r-m: m has 10 GiB of memory for jobs, 15 GiB are asked for$")
			d.sites["m"].total.Mem, d.sites["m"].room.Mem = gb(22), gb(20)
			d.reboot("m")
			d.at(15)
			d.granted("k", 15, "")
		}),

		// The door.
		seq("Door: a ticket on a machine that stays closed does not count at the doors of others", desktop, func(d *desk) {
			d.inner(false)
			d.sub("L", 1, 5, wsl)
			d.at(60)
			d.run("R", 1, 6, win)
			d.sub("P", 1, 8, win)
			d.waits("P")
			d.sub("K", 1, 2, win)
			d.granted("K", 60, "")
			d.waits("L", "P")
		}),
		seq("Door: nor do such tickets count towards the 16", func() setup {
			return nested([3]float64{40, 56, 64}, [3]float64{40, 40, 40}, [2]float64{40, 44}, [2]float64{40, 44})
		}, func(d *desk) {
			d.inner(false)
			for i := range 17 {
				d.sub("l"+strconv.Itoa(i), 1, 1, wsl)
			}
			d.at(60)
			d.run("R", 1, 25, win)
			d.sub("P", 1, 38, win)
			d.waits("P")
			d.sub("K", 1, 1, win)
			d.granted("K", 60, "")
		}),
		seq("Door: eleven others are looked at as exactly as two", wide(30, 30), func(d *desk) {
			d.run("big", 1, 9, ask{})
			for i := range 10 {
				d.run("j"+strconv.Itoa(i), 1, 1, ask{})
			}
			d.sub("p", 1, 22, ask{})
			d.waits("p")
			d.sub("k", 1, 1, ask{})
			d.waits("k")
			d.why("k", "would delay p")
			d.ok(!strings.Contains(d.reason("k"), "big"), "without big: %q", d.reason("k"))
		}),
		seq("Door: tickets count towards the 16 as well as jobs", wide(30, 30), func(d *desk) {
			for i := range 10 {
				d.run("j"+strconv.Itoa(i), 1, 1, ask{})
			}
			for i := range 8 {
				d.sub("t"+strconv.Itoa(i), 1, 20.5, ask{})
			}
			d.sub("k", 1, 0.5, ask{})
			d.waits("k")
			d.why("k", "more than 16")
		}),
		seq("Door: a head that a job of over 4 hours keeps out has none, however many others there are", wide(40, 30), func(d *desk) {
			d.run("S", 1, 10, ask{})
			d.at(241)
			for i := range 17 {
				d.run("j"+strconv.Itoa(i), 1, 0.5, ask{})
			}
			d.sub("p", 1, 25, ask{})
			d.waits("p")
			d.sub("k", 1, 1, ask{})
			d.granted("k", 241, "")
		}),
		seq("Door: with more than 16 the largest room of the last half hour counts too", wide(40, 30), func(d *desk) {
			for i := range 17 {
				d.run("j"+strconv.Itoa(i), 1, 1, ask{})
			}
			d.room("m", func(l *Level) { l.Mem = gb(20) })
			d.at(1)
			d.sub("p", 1, 25, ask{})
			d.waits("p")
			d.sub("k", 1, 1, ask{})
			d.waits("k")
			d.why("k", "more than 16")
		}),
		seq("Door: a Windows ticket keeps its door when the virtual machine is overdrawn", desktop, func(d *desk) {
			d.run("J", 1, 6, win)
			d.sub("p", 1, 10, win)
			d.waits("p")
			d.room("win-1/wsl", func(l *Level) { l.Mem = gb(-1) })
			d.at(40)
			d.sub("k", 1, 4, win)
			d.waits("k")
			d.why("k", "would delay p")
			d.finish("J")
			d.granted("p", 40, "")
		}),
		seq("Door: a parked ticket ahead does not count", wide(10, 10), func(d *desk) {
			d.run("J", small, 6, ask{})
			d.sub("q", small, 5, ask{})
			d.leave("q")
			d.at(2)
			d.ok(d.job("q").Phase == PhaseParked, "q is parked")
			d.sub("P", small, 5, ask{})
			d.waits("P")
			d.sub("K", small, 3, ask{})
			d.granted("K", 2, "")
		}),
		seq("Door: the 30 minutes go on when the closing moves from the outer to the inner machine", desktop, func(d *desk) {
			d.pause("win-1", true)
			d.sub("L", 1, 11, ask{need: []string{"wsl"}})
			d.at(20)
			d.pause("win-1/wsl", true)
			d.pause("win-1", false)
			d.sub("W", 1, 8, win)
			d.waits("W")
			d.at(29)
			d.waits("W")
			d.why("W", "would delay L")
			d.at(30)
			d.granted("W", 30, "")
		}),
		seq("Door: the 72 hours of an important ticket start when it comes, not an hour earlier", wide(10, 10), func(d *desk) {
			d.run("S", small, 4, ask{})
			d.at(240)
			d.sub("I", small, 8, ask{important: true})
			d.at(240 + 4320 - 1)
			d.sub("K", small, 3, ask{})
			d.granted("K", 240+4320-1, "")
			d.finish("K")
			d.at(240 + 4320)
			d.sub("K2", small, 3, ask{})
			d.waits("K2")
			d.why("K2", "would delay I")
		}),
		seq("Reason: a job that is expected to stay is named", wide(20, 20), func(d *desk) {
			d.run("S", small, 10, ask{})
			d.at(241)
			d.run("J1", small, 5, ask{})
			d.sub("P", small, 8, ask{})
			d.waits("P")
			d.sub("K", small, 3, ask{})
			d.waits("K")
			d.why("K", "would delay P: with nothing left beside the long-running S, P fits, but not together with this job")
		}),
		seq("Reason: a door from the largest room of the last half hour says so", wide(20, 20), func(d *desk) {
			d.run("J1", small, 6, ask{})
			d.room("m", func(l *Level) { l.Mem = gb(10) })
			d.at(1)
			d.sub("P", small, 12, ask{})
			d.why("P", "outside load leaves 10 GiB")
			d.sub("K", small, 3, ask{})
			d.waits("K")
			d.why("K", "would delay P: with only J1 left, P fits in the largest room of the last 30 minutes, but not together with this job")
		}),
		seq("Runner: with --mem max or --cpus max the one that gives the most, and the first one when equal", func() setup {
			a, as := box2("a", 20, 20)
			b, bs := box2("b", 30, 40)
			c, cs := box2("c", 40, 40)
			return setup{cfg: Config{Machines: []MachineConfig{a, b, c}, Runners: []RunnerConfig{linuxRunner("ra", "a"), linuxRunner("rb", "b"), linuxRunner("rc", "c")},
				Times: minutes()}, sites: map[string]*site{"a": as, "b": bs, "c": cs}}
		}, func(d *desk) {
			try := func(name, runner string, given Amount, why string, a ask) {
				d.sub(name, 2, 2, a)
				d.granted(name, 0, runner)
				d.ok(d.seats[name].given == given, "%s gets %+v", name, d.seats[name].given)
				d.why(name, why)
				d.finish(name)
			}
			try("mem", "rb", Amount{th(2), gb(40)}, "^ra, rb and rc fit; rb gives as much as rc and comes first$", ask{memMax: true})
			try("cpu", "rc", Amount{th(40), gb(2)}, "^ra, rb and rc fit; rc gives the most$", ask{cpuMax: true})
			try("both", "rc", Amount{th(40), gb(40)}, "rc gives the most", ask{cpuMax: true, memMax: true})
			d.run("X", 1, 30, ask{runner: "rc"})
			d.run("Y", 1, 25, ask{runner: "rb"})
			try("memory-first", "ra", Amount{th(20), gb(20)}, "ra gives the most", ask{cpuMax: true, memMax: true})
		}),

		// Dropped work.
		seq("Drop: the machine closes until its load is known again, so what the work still uses is not given away", real(100, 20), func(d *desk) {
			d.run("a", small, 12, ask{use: 12, work: true})
			d.at(10 * minute)
			d.sub("b", small, 12, ask{})
			d.waits("b")
			d.sites["m"].room.Mem -= gb(12) // the work goes on, as outside load from now on
			r := d.apply(Drop{ID: d.tasks["a"].id})
			d.ok(r.Code == CodeOK && r.Save, "drop: %+v", r)
			d.ended("a", CauseDropped, 10*minute)
			d.waits("b")
			d.at(10*minute + 1)
			d.ok(regexpMatch("m rests for 5 min after .* a dropped job", d.machine("m").Why), "it rests: %q", d.machine("m").Why)
			d.at(15*minute - 1)
			d.ok(!d.open("m"), "just before the 5 minutes are over")
			d.at(15 * minute)
			d.ok(d.open("m") && d.machine("m").Outside.Mem == gb(12) && d.machine("m").Free.Mem == gb(8), "%+v", d.machine("m"))
			d.waits("b")
			d.why("b", "outside load leaves 8 GiB, 12 GiB needed")
			d.room("m", func(l *Level) { l.Mem = gb(20) })
			d.at(20 * minute)
			d.ok(d.has("b"), "the work has ended: %q", d.reason("b"))
		}),
		seq("Drop: so do the machines around, and no other one", func() setup { return office().real() }, func(d *desk) {
			d.run("L", 1, 10, ask{runner: "wsl", use: 10, work: true})
			d.at(10 * minute)
			d.sub("W", 1, 10, win)
			d.waits("W")
			d.sites["win-1/wsl"].room.Mem -= gb(10)
			d.sites["win-1"].room.Mem -= gb(10)
			d.sites["win-1"].room.Commit -= gb(10)
			d.apply(Drop{ID: d.tasks["L"].id})
			d.ok(!d.open("win-1") && !d.open("win-1/wsl") && d.open("linux-1") && d.open("controller"), "two are closed: %+v", d.s.Machines())
			d.at(15*minute - 1)
			d.ok(!d.open("win-1") && !d.open("win-1/wsl"), "for 5 minutes")
			d.at(15 * minute)
			d.ok(d.open("win-1") && d.open("win-1/wsl"), "open: %+v", d.s.Machines())
			d.waits("W")
			d.why("W", `win-1 commit: outside load leaves 3\.5 GiB, 10 GiB needed`)
		}),
		seq("Drop: threads in use are not given away by a mean with older readings", real(20, 30), func(d *desk) {
			d.run("a", 12, 1, ask{work: true})
			d.tasks["a"].use = Amount{CPU: th(12)}
			d.at(10 * minute)
			d.sub("b", 9, 1, ask{})
			d.waits("b")
			d.sites["m"].room.CPU -= th(12)
			d.apply(Drop{ID: d.tasks["a"].id})
			d.at(10*minute + 1)
			d.ok(d.machine("m").Outside.CPU == th(12), "12 threads outside from the first reading on: %+v", d.machine("m").Outside)
			d.at(16 * minute)
			d.waits("b")
			d.why("b", "outside load leaves 8")
		}),
		seq("Drop: a ticket closes nothing", real(20, 20), func(d *desk) {
			d.run("J", small, 12, ask{})
			d.sub("p", small, 13, ask{})
			d.sub("k", small, 8, ask{})
			d.waits("p", "k")
			d.code(d.apply(Drop{ID: d.tasks["p"].id}), CodeOK, "drop")
			d.ended("p", CauseDropped, 0)
			d.ok(d.open("m"), "open: %q", d.machine("m").Why)
			d.granted("k", 0, "")
		}),
		seq("Drop: the largest room of the last half hour stays, because the work will end", real(10, 10), func(d *desk) {
			d.run("J", small, 4, ask{use: 4, work: true})
			d.sub("p", small, 8, ask{})
			d.waits("p")
			d.sites["m"].room.Mem -= gb(4)
			d.apply(Drop{ID: d.tasks["J"].id})
			d.at(5 * minute)
			d.ok(d.open("m"), "open: %q", d.machine("m").Why)
			d.sub("k", small, 3, ask{})
			d.waits("p", "k")
			d.why("k", "would delay p.*largest room of the last 30 minutes")
		}),
		seq("Drop: a job that is listed although its machine was not read is not taken off", func() setup { return flatNested(20, 40, 40, 20, 40) }, func(d *desk) {
			d.run("a", 1, 12, ask{runner: "wsl"})
			s := d.sites["win-1"]
			r := d.apply(Report{Machine: "win-1", Readings: []Reading{{Machine: "win-1", Boot: s.boot, Total: s.total, Used: Level{Mem: gb(12), Commit: gb(12)}}},
				Jobs: []JobReading{{ID: d.tasks["a"].id, Use: Amount{Mem: gb(12)}, Work: []string{"c"}}}})
			d.code(r, CodeOK, "the report")
			d.ok(d.machine("win-1").Outside.Commit == gb(12) && d.job("a").Used == Amount{}, "%+v", d.machine("win-1"))
		}),

		// Two commands for one ticket.
		seq("Commands: a second `run` for a waiting ticket takes the place of the first", wide(10, 10), func(d *desk) {
			d.run("J", small, 8, ask{})
			d.sub("b", small, 8, ask{})
			b := d.tasks["b"]
			run := func(who string) Result { return d.apply(Wait{ID: b.id, Who: who, From: "m", Runs: true}) }
			d.ok(run("b").Replaced == "", "the same command again")
			d.ok(d.apply(Wait{ID: b.id, Who: "looker", From: "m"}).Replaced == "", "a command that only waits")
			r := run("b-again")
			d.code(r, CodeOK, "the second one")
			d.ok(r.Replaced == "b", "it names the first: %q", r.Replaced)
			r = run("b")
			d.code(r, CodeReplaced, "the first one asks again")
			d.ok(r.Replaced == "", "and does not get its place back: %q", r.Replaced)
			b.who = "b-again"
			d.at(1)
			d.finish("J")
			d.granted("b", 1, "")
			d.ok(d.job("b").Held && d.job("b").Holder == "b-again", "the second one has it: %+v", d.job("b"))
			d.code(run("b"), CodeReplaced, "the first one asks for the seat")
			d.code(d.apply(Hold{ID: b.id, Who: "b", From: "m"}), CodeReplaced, "and tries to work in it")
			d.code(d.apply(Done{ID: b.id, Who: "b"}), CodeHeld, "and ends")
			d.at(2)
			d.ok(d.has("b") && d.job("b").Holder == "b-again", "the seat stays with the second one")
			d.code(run("b-again"), CodeOK, "the holder may ask")
			d.code(d.apply(Hold{ID: b.id, From: "m"}), CodeInvalid, "a command without a name")
			d.code(d.apply(Done{ID: b.id}), CodeInvalid, "the end of one")
			d.finish("b")
			d.ended("b", CauseReleased, 2)
		}),
		seq("Commands: one that slept and wakes up does not push the newer one out", wide(10, 10), func(d *desk) {
			d.run("J", small, 8, ask{})
			d.sub("b", small, 8, ask{})
			b := d.tasks["b"]
			b.waits = false
			d.at(5)
			d.ok(d.job("b").Phase == PhaseParked, "parked")
			b.who = "b-again"
			d.back("b")
			d.code(d.apply(Wait{ID: b.id, Who: "b", From: "m", Runs: true}), CodeReplaced, "the first one")
			d.at(6)
			d.restart()
			d.code(d.apply(Wait{ID: b.id, Who: "b", From: "m", Runs: true}), CodeReplaced, "also after a restart of the controller")
		}),
		seq("Commands: one that was replaced never does the work, also when the newer one is gone from the seat", real(10, 10), func(d *desk) {
			d.run("J", small, 8, ask{})
			d.sub("b", small, 8, ask{})
			b := d.tasks["b"]
			b.who = "b-again"
			d.back("b")
			d.finish("J")
			d.at(3)
			d.ok(d.has("b"), "the newer one has the seat: %q", d.reason("b"))
			d.hold("b", "")
			d.cut("b", "")
			d.at(30)
			d.ok(!d.job("b").Held && d.job("b").Phase == PhaseRunning, "its command is gone: %+v", d.job("b"))
			old := func(when string) {
				d.code(d.apply(Wait{ID: b.id, Who: "b", From: "m", Runs: true}), CodeReplaced, "it waits "+when)
				d.code(d.apply(Hold{ID: b.id, Who: "b", From: "m"}), CodeReplaced, "it works "+when)
			}
			old("at once")
			d.restart()
			d.at(60)
			old("after a restart of the controller")
			d.code(d.apply(Wait{ID: b.id, Who: "b", From: "m"}), CodeOK, "it may still look on")
			d.code(d.apply(Hold{ID: b.id, Who: "b", Step: "s", From: "m"}), CodeOK, "and be a further command")
			d.code(d.apply(Hold{ID: b.id, Who: "b-again", From: "m"}), CodeOK, "the newer one comes back")
		}),
		seq("Commands: no answer has the name of another command", real(10, 10), func(d *desk) {
			d.run("a", small, 8, ask{})
			a := d.tasks["a"]
			a.who = "secret-1"
			d.sub("b", small, 8, ask{})
			b := d.tasks["b"]
			b.who = "secret-2"
			d.back("b")
			d.cut("a", "")
			d.at(19)
			d.apply(Hold{ID: a.id, Who: "secret-1", From: "m"})
			d.apply(Hold{ID: a.id, Who: "secret-3", Step: "s", From: "m"})
			for _, ev := range []Event{
				Wait{ID: a.id, Who: "x", From: "m", Runs: true}, Hold{ID: a.id, Who: "x", From: "m"}, Hold{ID: a.id, Who: "x", Step: "s", From: "m"},
				Done{ID: a.id, Who: "x"}, Done{ID: a.id, Who: "x", Step: "s"}, Release{ID: a.id}, Cancel{ID: a.id}, Wait{ID: b.id, Who: "b", From: "m", Runs: true},
			} {
				r := d.apply(ev)
				d.ok(r.Code != CodeOK && !regexpMatch("secret", r.Reason+r.Job.Why), "%T %+v: %d %s", ev, ev, r.Code, r.Reason)
			}
		}),
		seq("Commands: a seat takes only so many further ones, and no name that is very long", real(10, 10), func(d *desk) {
			d.run("a", small, 8, ask{})
			a := d.tasks["a"]
			hold := func(step string) Result { return d.apply(Hold{ID: a.id, Who: step, Step: step, From: "m"}) }
			d.code(hold(strings.Repeat("s", LongestName+1)), CodeInvalid, "a long name")
			for i := range mostSteps - 1 {
				d.s.lease(a.id).Steps = append(d.s.lease(a.id).Steps, step{Name: strconv.Itoa(i), Who: "w", sign: d.clock()})
			}
			d.code(hold("last"), CodeOK, "the last one")
			d.code(hold("more"), CodeInvalid, "one more")
			d.code(hold("last"), CodeOK, "one that is there goes on")
		}),
		seq("Requests: too many jobs that have not ended", wide(10, 10), func(d *desk) {
			ci := ask{key: "K"}
			ask := func(from, key string, most int) Result {
				ev := d.submit("n", small, 8, ci)
				ev.Key, ev.From, ev.Most = key, from, most
				return d.apply(ev)
			}
			d.code(ask("other", "a", 2), CodeOK, "the first")
			d.code(ask("other", "b", 2), CodeOK, "the second")
			r := ask("other", "c", 2)
			d.code(r, CodeInvalid, "the third")
			d.ok(regexpMatch("^2 jobs that keys like this one asked for on other wait or have a seat, none of them is parked, and no more are taken", r.Reason), "%s", r.Reason)
			d.ok(ask("other", "b", 2).Repeated, "one that is sent again")
			d.code(ask("m", "d", 2), CodeOK, "another machine")
			d.code(ask("other", "e", 0), CodeOK, "one who has no such limit")
			for i := len(d.s.tickets) + len(d.s.leases); i < mostOpen; i++ {
				k := *d.s.tickets[0]
				k.ID, k.Key = "x"+strconv.Itoa(i), ""
				d.s.tickets = append(d.s.tickets, &k)
			}
			r = ask("m", "f", 0)
			d.code(r, CodeInvalid, "one more than all may have")
			d.ok(regexpMatch("^500 jobs wait or have a seat, more are not taken", r.Reason), "%s", r.Reason)
		}),
		seq("Commands: a holder that fell silent can be followed by another one", real(10, 10), func(d *desk) {
			d.run("a", small, 8, ask{})
			a := d.tasks["a"]
			d.cut("a", "")
			d.at(17)
			other := func() Result { return d.apply(Hold{ID: a.id, Who: "a2", From: "m"}) }
			d.code(other(), CodeHeld, "after 85 seconds")
			d.at(18)
			d.ok(!d.job("a").Held && d.job("a").Holder == "", "gone after 90 seconds")
			d.code(d.apply(Wait{ID: a.id, Who: "a2", From: "m", Runs: true}), CodeOK, "the seat is there for another one")
			d.code(other(), CodeOK, "it works")
			d.ok(d.job("a").Holder == "a2", "it is the holder: %q", d.job("a").Holder)
			d.code(d.apply(Hold{ID: a.id, Who: "a", From: "m"}), CodeReplaced, "the first one is back too late")
			d.ok(d.has("a"), "running")
		}),
		seq("Commands: a holder that was followed by another one never comes back, and its end closes nothing", real(10, 10), func(d *desk) {
			d.sub("a", small, 8, ask{}) // it gets the seat, and is cut off before it says so
			a := d.tasks["a"]
			d.cut("a", "")
			d.at(18)
			hold := func(who string) Result { return d.apply(Hold{ID: a.id, Who: who, From: "m"}) }
			d.code(hold("a2"), CodeOK, "another one works")
			late := func(when string, end Code) {
				d.code(d.apply(Wait{ID: a.id, Who: "a", From: "m", Runs: true}), CodeReplaced, "the first one waits "+when)
				d.code(hold("a"), CodeReplaced, "it works "+when)
				d.code(d.apply(Done{ID: a.id, Who: "a", Exit: new(int64)}), end, "it ends "+when)
				j := d.job("a")
				d.ok(j.Phase == PhaseRunning && j.Exit == nil, "%s the seat stays: %+v", when, j)
			}
			late("beside the other one", CodeHeld)
			d.at(36)
			d.ok(!d.job("a").Held, "the other one is gone too")
			late("when nobody is there", CodeOK)
			d.restart()
			d.at(54)
			late("after a restart of the controller", CodeOK)
			d.code(hold("a2"), CodeOK, "the other one comes back")
			d.at(72)
			d.code(hold("a2"), CodeOK, "the same one again takes no place")
			d.code(hold("a2"), CodeOK, "and goes on")
			d.code(d.apply(Done{ID: a.id, Who: "a2"}), CodeOK, "its end")
			d.ok(d.job("a").Phase == PhaseClosing, "closes the seat")
		}),
		seq("Commands: a Wait of the one in the seat is a sign of life", real(10, 10), func(d *desk) {
			d.run("a", small, 8, ask{})
			d.cut("a", "")
			d.at(10)
			d.code(d.apply(Wait{ID: d.tasks["a"].id, Who: "a", From: "m", Runs: true}), CodeOK, "the holder asks")
			d.at(27)
			d.ok(d.job("a").Held, "85 seconds after that")
			d.at(28)
			d.ok(!d.job("a").Held, "gone after 90 seconds")
		}),
		seq("Commands: after a restart of the controller the one from before comes first", real(10, 10), func(d *desk) {
			d.run("a", small, 8, ask{})
			a := d.tasks["a"]
			d.at(20)
			d.restart()
			other := Hold{ID: a.id, Who: "a2", From: "m"}
			d.code(d.apply(other), CodeHeld, "another one, before it could come back")
			d.code(d.apply(Wait{ID: a.id, Who: "a2", From: "m", Runs: true}), CodeHeld, "another `run` for the seat")
			d.ok(d.job("a").Held && d.job("a").Holder == "a", "the one from before counts as there: %+v", d.job("a"))
			d.code(d.hold("a", ""), CodeOK, "it comes back")
			d.at(60)
			d.restart()
			d.at(60 + 17)
			d.code(d.apply(other), CodeHeld, "after 85 seconds")
			d.at(60 + 18)
			d.code(d.apply(other), CodeOK, "after 90 seconds")
		}),
		seq("Commands: two steps cannot share a name", wide(10, 10), func(d *desk) {
			d.run("a", small, 8, ask{})
			a := d.tasks["a"]
			step := func(who string) Hold { return Hold{ID: a.id, Who: who, Step: "s", From: "m"} }
			d.code(d.apply(step("one")), CodeOK, "the first")
			d.code(d.apply(step("two")), CodeHeld, "the second")
			d.code(d.apply(Done{ID: a.id, Who: "two", Step: "s"}), CodeHeld, "its end")
			d.finish("a")
			d.ok(d.job("a").Phase == PhaseClosing, "the first step still works")
			d.apply(Done{ID: a.id, Who: "one", Step: "s"})
			d.read()
			d.ended("a", CauseReleased, 0)
		}),
		seq("Commands: one that waits and one that runs, and the seat is held by the one that runs", wide(10, 10), func(d *desk) {
			d.run("J", small, 8, ask{})
			d.sub("k", small, 8, ask{seatOnly: true})
			d.at(1)
			d.code(d.apply(Wait{ID: d.tasks["k"].id, Who: "run", From: "m", Runs: true}), CodeOK, "a run command")
			d.finish("J")
			d.granted("k", 1, "")
			d.ok(d.job("k").Held && d.job("k").Holder == "run", "held: %+v", d.job("k"))
		}),
		seq("Commands: the same request again waits again at once", wide(10, 10), func(d *desk) {
			d.run("J", small, 8, ask{})
			d.sub("b", small, 8, ask{key: "K"})
			d.leave("b")
			d.at(2)
			d.ok(d.job("b").Phase == PhaseParked, "parked")
			d.sub("c", small, 8, ask{})
			from := d.submit("b", small, 8, ask{key: "K"})
			from.From = "elsewhere"
			d.code(d.apply(from), CodeImpossible, "typed on another machine")
			d.ok(d.job("b").Phase == PhaseParked, "still parked")
			again := d.sub("b", small, 8, ask{key: "K"})
			d.ok(again.Code == CodeOK && again.Repeated && again.Job.ID == d.tasks["b"].id && again.Job.Phase == PhaseQueued, "it waits: %+v", again)
			d.finish("J")
			d.granted("b", 2, "")
			d.waits("c")
		}),
		seq("Commands: the same request from a new process counts as a new command", wide(10, 10), func(d *desk) {
			d.run("J", small, 8, ask{})
			d.sub("b", small, 8, ask{key: "K"})
			again := d.submit("b", small, 8, ask{key: "K"})
			again.Who = "b-again"
			r := d.apply(again)
			d.ok(r.Code == CodeOK && r.Repeated && r.Replaced == "b", "%+v", r)
			d.tasks["b"].who = "b-again"
			d.finish("J")
			d.granted("b", 0, "")
			again.Who = "b-third"
			d.code(d.apply(again), CodeHeld, "a third one while the second one works")
		}),
		seq("Commands: the end of a command that never had the seat does not close it", wide(10, 10), func(d *desk) {
			d.run("a", small, 6, ask{seatOnly: true})
			r := d.apply(Done{ID: d.tasks["a"].id, Who: "stranger"})
			d.code(r, CodeOK, "the end of a command that gave up before it started")
			d.ok(r.Job.Phase == PhaseGranted && !r.Save, "nothing has changed: %+v", r)
			d.code(d.release("a"), CodeOK, "release")
			d.ended("a", CauseReleased, 0)
		}),

		// The life of a seat.
		seq("Start: a command that died before it could start leaves a seat that never started", real(10, 10), func(d *desk) {
			d.run("J", small, 8, ask{})
			d.sub("b", small, 8, ask{})
			d.at(10)
			d.tasks["b"].waits = false // killed; its last sign was at 10
			d.at(14)
			d.finish("J")
			d.at(15)
			d.granted("b", 15, "")
			b := d.job("b")
			d.ok(b.Phase == PhaseGranted && b.Started.IsZero() && b.Held && b.Holder == "b", "granted to b, not started: %+v", b)
			d.at(27)
			d.ok(d.job("b").Held, "85 seconds after its last sign")
			d.at(28)
			d.ok(!d.job("b").Held && d.job("b").Phase == PhaseGranted, "gone: %+v", d.job("b"))
			d.at(29 + 15*minute)
			d.ended("b", CauseNeverStarted, 29+15*minute)
		}),
		seq("Start: a granted job runs from the first sign of its command, or from the first visible work", wide(10, 10), func(d *desk) {
			ev := d.submit("a", small, 1, ask{})
			r := d.apply(ev)
			d.ok(r.Job.Phase == PhaseGranted && r.Job.Holder == "a", "granted: %+v", r.Job)
			r = d.apply(Hold{ID: r.Job.ID, Who: "a", From: "m"})
			d.ok(r.Job.Phase == PhaseRunning && r.Save && len(r.Changes) == 1 && r.Changes[0].Phase == PhaseRunning, "running: %+v", r)
			d.sub("b", small, 1, ask{seatOnly: true})
			d.ok(d.job("b").Phase == PhaseGranted && !d.job("b").Held, "granted without a command")
			d.work("b", true)
			d.ok(d.job("b").Phase == PhaseRunning, "running by its work")
		}),
		seq("Steps: one that was cut off long ago delays nothing", wide(10, 10), func(d *desk) {
			d.run("a", small, 8, ask{})
			d.hold("a", "s1")
			d.cut("a", "s1") // counts as gone in minute 2
			d.at(300)
			d.sub("k", small, 8, ask{})
			d.finish("a")
			d.ended("a", CauseReleased, 300)
			d.granted("k", 300, "")
			d.code(d.hold("k", "s1"), CodeOK, "a step in the other one")
		}),
		seq("Steps: the 15 minutes start when it is cut off, and count only while the machine is open", wide(10, 10), func(d *desk) {
			d.run("a", small, 8, ask{})
			d.hold("a", "s1")
			d.cut("a", "s1") // gone in minute 2
			d.at(10)
			d.finish("a")
			d.at(16)
			d.ok(d.job("a").Phase == PhaseClosing, "it may still come back")
			d.at(17)
			d.ended("a", CauseReleased, 17)

			d.run("b", small, 8, ask{})
			d.hold("b", "s1")
			d.cut("b", "s1") // gone in minute 19
			d.at(20)
			d.pause("m", true)
			d.at(60)
			d.pause("m", false)
			d.finish("b")
			d.at(74)
			d.ok(d.job("b").Phase == PhaseClosing, "the pause does not count")
			d.at(75)
			d.ended("b", CauseReleased, 75)
		}),
		seq("Steps: the late end of one that was cut off ends the wait for it, but only its own", wide(10, 10), func(d *desk) {
			d.run("a", small, 8, ask{})
			d.hold("a", "s1")
			d.cut("a", "s1") // gone in minute 2
			d.at(5)
			d.finish("a")
			d.code(d.apply(Done{ID: d.tasks["a"].id, Who: "other", Step: "s1"}), CodeOK, "the end of another command")
			d.at(8)
			d.ok(d.job("a").Phase == PhaseClosing, "s1 may still come back: %s", d.job("a").Phase)
			d.code(d.apply(Done{ID: d.tasks["a"].id, Who: "s1", Step: "s1"}), CodeOK, "its own end")
			d.ended("a", CauseReleased, 8)
		}),
		seq("Steps: the names of old ones are not kept", wide(10, 10), func(d *desk) {
			d.run("a", small, 8, ask{})
			for i := range 100 {
				d.hold("a", "step-"+strconv.Itoa(i))
				d.cut("a", "step-"+strconv.Itoa(i))
			}
			d.at(60)
			d.ok(!strings.Contains(string(d.s.Snapshot()), "step-"), "none is stored after an hour")
		}),

		// What must be stored, and what the views say.
		seq("Save: a pause, a new step and a step that is cut off are stored", wide(10, 10), func(d *desk) {
			d.run("a", small, 1, ask{})
			d.ok(d.apply(Pause{Machine: "m", Paused: true}).Save, "a pause")
			d.ok(!d.apply(Pause{Machine: "m", Paused: true}).Save, "the same pause again")
			d.ok(d.apply(Pause{Machine: "m", Paused: true, Until: epoch.Add(time.Hour)}).Save, "its end")
			d.ok(d.apply(Pause{Machine: "m"}).Save, "the end of it")
			hold := Hold{ID: d.tasks["a"].id, Who: "s1", Step: "s1", From: "m"}
			d.ok(d.apply(hold).Save, "a new step")
			d.ok(!d.apply(hold).Save, "a sign of the same step")
			d.t = 1
			d.hold("a", "")
			d.ok(!d.apply(Tick{}).Save, "nothing")
			d.t = 2
			d.ok(d.apply(Tick{}).Save, "the step is cut off")
			d.t = 3
			d.hold("a", "")
			d.report("m") // after two silent minutes: it is open again in minute 4, and the time of the step runs
			saved := map[int]bool{}
			for d.t = 4; d.t <= 20; d.t++ {
				h, r := d.hold("a", ""), d.report("m")
				saved[d.t] = h.Save || r.Save || d.apply(Tick{}).Save
			}
			for at, is := range saved {
				d.ok(is == (at == 19 || at == 8 || at == 13 || at == 18), "15 minutes later the step is given up; otherwise only every 5 minutes, for the time line: minute %d: %v", at, is)
			}
		}),
		seq("Save: at least every 5 minutes, also when there is no ticket and no seat", real(10, 10), func(d *desk) {
			gaps := func(until int) (longest int) {
				last := d.t
				for d.t < until {
					d.t++
					save := false
					for _, k := range d.sorted() {
						if k.waits {
							save = d.apply(Wait{ID: k.id, Who: k.who, From: k.from, Runs: k.runs}).Save
						}
					}
					if d.report("m").Save || save {
						longest, last = max(longest, d.t-last), d.t
					}
				}
				return max(longest, d.t-last)
			}
			g := gaps(30 * minute)
			d.ok(g == 5*minute, "with nothing at all: %d steps without a Save", g)
			d.pause("m", true)
			d.sub("k", small, 1, ask{})
			g = gaps(60 * minute)
			d.ok(g == 5*minute, "with a ticket: %d steps without a Save", g)
			d.cancel("k")
			d.pause("m", false)
			d.run("a", small, 1, ask{seatOnly: true})
			g = gaps(70 * minute)
			d.ok(g == 5*minute, "with a seat: %d steps without a Save", g)
		}),
		seq("Save: a pause with an end does not run again after a restart, also when nobody waits", real(10, 10), func(d *desk) {
			const hour = 60 * minute
			stored := d.s.Snapshot()
			keep := func(r Result) {
				if r.Save {
					stored = d.s.Snapshot()
				}
			}
			end := d.clock().Add(8 * time.Hour)
			keep(d.apply(Pause{Machine: "m", Paused: true, Until: end}))
			for d.t < 8*hour-minute {
				d.t++
				keep(d.report("m"))
			}
			s, err := Restore(d.cfg, stored)
			if err != nil {
				d.ok(false, "restore: %v", err)
				return
			}
			left := end.Sub(s.Now())
			d.ok(s.Machines()[0].Paused && left >= time.Minute && left <= 6*time.Minute, "a minute was left, and a restart adds 5 at most: %v", left)
		}),
		seq("Save: a command that fell silent in the seat is stored", real(10, 10), func(d *desk) {
			d.run("a", small, 8, ask{})
			d.cut("a", "")
			d.t = 18
			d.ok(d.apply(Tick{}).Save, "it is gone")
			d.restart()
			d.code(d.release("a"), CodeOK, "so nobody holds the seat after a restart")
		}),
		seq("Save: another command in the seat is stored", real(10, 10), func(d *desk) {
			d.run("a", small, 8, ask{})
			d.cut("a", "")
			d.at(18)
			r := d.apply(Hold{ID: d.tasks["a"].id, Who: "a2", From: "m"})
			d.ok(r.Code == CodeOK && r.Save, "a2 follows a: %+v", r)
			d.restart()
			d.code(d.apply(Hold{ID: d.tasks["a"].id, Who: "a2", From: "m"}), CodeOK, "a2 is known after a restart")
		}),
		seq("Save: the most that a job used is stored when it has grown", wide(10, 20), func(d *desk) {
			d.run("a", small, 16, ask{use: 1, work: true})
			saved := func(mem float64) bool {
				d.tasks["a"].use.Mem = gb(mem)
				return d.report("m").Save
			}
			d.ok(!saved(1), "the same again")
			d.ok(!saved(1.1), "a little more")
			d.ok(saved(11), "much more")
			d.ok(!saved(11.5) && !saved(12), "less than a tenth more")
			d.ok(saved(12.5), "more than a tenth in small steps")
			d.tasks["a"].use.CPU = th(3)
			d.ok(d.report("m").Save, "threads")
			d.restart()
			d.ok(d.job("a").Peak == Amount{th(3), gb(12.5)}, "known after a restart: %+v", d.job("a").Peak)
		}),
		seq("Views: the highest use, the reason of an important job, and the notice about threads", wide(10, 20), func(d *desk) {
			d.run("a", 1, 9, ask{important: true, use: 8, work: true})
			d.tasks["a"].use = Amount{CPU: th(0.5), Mem: gb(3)}
			d.at(1)
			a := d.job("a")
			d.ok(a.Peak == Amount{th(0.5), gb(8)} && a.Used.Mem == gb(3), "peak and use: %+v", a)
			d.ok(a.Reason == "a test", "the reason: %q", a.Reason)
			d.ok(len(a.Notices) == 0, "nothing to tell: %q", a.Notices)
			d.tasks["a"].use.CPU = th(5)
			d.at(2)
			d.ok(len(d.job("a").Notices) == 1 && regexpMatch("5 threads", d.job("a").Notices[0]), "5 threads instead of 1: %q", d.job("a").Notices)
		}),
		seq("Notice: a request for all that a machine has", wide(30, 30), func(d *desk) {
			d.run("J", 1, 1, ask{})
			r := d.sub("k", 1, 30, ask{})
			d.ok(len(r.Job.Notices) == 1 && regexpMatch("all 30 GiB of memory that m has for jobs", r.Job.Notices[0]), "the answer says it: %q", r.Job.Notices)
			d.finish("J")
			d.ok(d.has("k") && len(d.job("k").Notices) == 1, "so does the seat: %q", d.job("k").Notices)
			d.finish("k")
			r = d.sub("t", 30, 29.9, ask{})
			d.ok(len(r.Job.Notices) == 1 && regexpMatch("all 30 threads that m has", r.Job.Notices[0]), "threads: %q", r.Job.Notices)
			d.finish("t")
			r = d.sub("u", 29.9, 29.9, ask{})
			d.ok(len(r.Job.Notices) == 0, "a little less: %q", r.Job.Notices)
		}),
		seq("Notice: a request for all of the commit", desktop, func(d *desk) {
			d.sites["win-1"].total.Commit = gb(20) + gb(8)
			d.at(1)
			r := d.sub("k", 1, 20, win)
			d.ok(len(r.Job.Notices) == 1 && regexpMatch("^win: it asks for all 20 GiB of commit that win-1 has for jobs", r.Job.Notices[0]), "%q", r.Job.Notices)
		}),
		seq("Notice: a request for all that the machine around has", desktop, func(d *desk) {
			d.sites["win-1"].total.Mem = gb(30) + gb(8)
			d.at(1)
			r := d.sub("k", 1, 30, wsl)
			d.ok(len(r.Job.Notices) == 1 && regexpMatch("^wsl: it asks for all 30 GiB of memory that win-1 has for jobs", r.Job.Notices[0]), "%q", r.Job.Notices)
		}),
		seq("Notice: that request is fine where a larger machine could take it", func() setup {
			a, as := box2("a", 20, 20)
			b, bs := box2("b", 40, 40)
			return setup{cfg: Config{Machines: []MachineConfig{a, b}, Runners: []RunnerConfig{linuxRunner("ra", "a"), linuxRunner("rb", "b")}, Times: minutes()},
				sites: map[string]*site{"a": as, "b": bs}}
		}, func(d *desk) {
			d.run("X", 1, 39, ask{runner: "rb"})
			d.run("Y", 1, 1, ask{runner: "ra"})
			r := d.sub("k", 1, 20, ask{})
			d.ok(r.Job.Phase == PhaseQueued && len(r.Job.Notices) == 0, "it waits for either: %q", r.Job.Notices)
		}),
		seq("Notice: a request of more than three times the use, once the job has run for half an hour or has ended", wide(40, 40), func(d *desk) {
			d.run("J", 1, 10, ask{use: 3, work: true})
			d.run("K", 1, 9, ask{use: 3, work: true})
			d.run("U", 1, 9, ask{})
			d.run("S", 1, 9, ask{use: 1, work: true})
			d.at(29)
			d.ok(len(d.job("J").Notices) == 0, "too early: %q", d.job("J").Notices)
			d.finish("S")
			d.ok(len(d.job("S").Notices) == 1, "it has ended: %q", d.job("S").Notices)
			d.at(30)
			d.ok(len(d.job("J").Notices) == 1 && regexpMatch("asked for 10 GiB, more than 3 times .* 3 GiB", d.job("J").Notices[0]), "%q", d.job("J").Notices)
			d.ok(len(d.job("K").Notices) == 0, "three times is fine: %q", d.job("K").Notices)
			d.ok(len(d.job("U").Notices) == 0, "nothing was measured: %q", d.job("U").Notices)
			d.tasks["J"].use = Amount{CPU: th(0.2), Mem: gb(5)}
			d.at(31)
			d.ok(len(d.job("J").Notices) == 1 && regexpMatch("1 threads, more than 3 times .* 0.2", d.job("J").Notices[0]), "threads: %q", d.job("J").Notices)
		}),

		// What the controller needs.
		seq("Names: name, description and fixed container names are kept from the request to the end", wide(10, 10), func(d *desk) {
			ev := d.submit("a", 1, 1, ask{key: "K"})
			ev.Name, ev.Description = "db-check", " Checks the tables\n"
			ev.Containers, ev.ComposeProject = []string{"shop-db", "shop-web"}, "shop"
			id := d.apply(ev).Job.ID
			ev.Containers[0] = "changed by the caller"
			is := func(what string) {
				j, _ := d.s.Job(id)
				d.ok(slices.Equal(j.Containers, []string{"shop-db", "shop-web"}) && j.ComposeProject == "shop", "%s: %q %q", what, j.Containers, j.ComposeProject)
				d.ok(j.Name == "db-check" && j.Description == "Checks the tables", "%s: %q %q", what, j.Name, j.Description)
			}
			is("with a seat")
			d.restart()
			is("after a restart")
			d.apply(Done{ID: id, Who: "a"})
			d.read()
			is("ended")
			for _, bad := range []string{"", "a b", "a\n"} {
				ev := d.submit("b", 1, 1, ask{})
				ev.Containers = []string{bad}
				d.code(d.apply(ev), CodeInvalid, "a container named "+strconv.Quote(bad))
			}
			ev = d.submit("b", 1, 1, ask{})
			ev.ComposeProject = "a b"
			d.code(d.apply(ev), CodeInvalid, "a compose project with a space")
		}),
		seq("Trouble: a machine that could not be read, or shall not be used, is closed with the reason", func() setup { return desktop().real() }, func(d *desk) {
			d.run("L", 1, 1, ask{runner: "wsl", use: 1, work: true})
			good := func(m string) Reading {
				s := d.sites[m]
				return Reading{Machine: m, Boot: s.boot, Total: s.total}
			}
			send := func(t []Trouble, in ...Reading) Result {
				return d.apply(Report{Machine: "win-1", Readings: in, Troubles: t})
			}
			off := []Trouble{{"win-1/wsl", "the container service is off"}}
			d.code(send(off, good("win-1")), CodeOK, "the report")
			d.ok(d.machine("win-1/wsl").Why == "win-1/wsl: the container service is off", "at once: %q", d.machine("win-1/wsl").Why)
			d.ok(d.open("win-1") && d.has("L"), "the machine around stays open, the job stays")
			d.sub("k", 1, 1, ask{runner: "wsl"})
			d.why("k", "^wsl: win-1/wsl: the container service is off$")
			send(nil, good("win-1"), good("win-1/wsl"))
			d.ok(d.open("win-1/wsl"), "open again")
			old := []Trouble{{"win-1", "the agent must be updated"}}
			send(old, good("win-1"), good("win-1/wsl"))
			d.ok(!d.open("win-1") && !d.open("win-1/wsl") && d.machine("win-1/wsl").Why == "win-1: the agent must be updated", "both: %q", d.machine("win-1/wsl").Why)
			d.ok(d.has("L"), "the job stays")
			d.t = 4
			d.apply(Tick{})
			d.ok(regexpMatch("no contact", d.machine("win-1").Why), "an agent that is gone: %q", d.machine("win-1").Why)
			for what, t := range map[string][]Trouble{
				"without a reason": {{"win-1", " "}}, "about an unknown machine": {{"nowhere", "x"}}, "twice": {{"win-1", "x"}, {"win-1", "y"}},
			} {
				d.code(send(t, good("win-1")), CodeInvalid, "a trouble "+what)
			}
			d.code(d.apply(Report{Machine: "win-1", Readings: []Reading{good("win-1")}, Troubles: off, NotRunning: []string{"win-1/wsl"}}), CodeInvalid, "off and in trouble")
		}),
		seq("Machine: disk, temperature, pause and restarts are shown", desktop, func(d *desk) {
			d.sites["win-1"].disk, d.sites["win-1"].temp = 30*GiB, 41.5
			d.at(1)
			m := d.machine("win-1")
			d.ok(m.FreeDisk == 30*GiB && m.TempC == 41.5 && !m.Paused && m.Restarts == 0, "%+v", m)
			d.reboot("win-1/wsl")
			d.reboot("win-1")
			d.ok(d.machine("win-1").Restarts == 1 && d.machine("win-1/wsl").Restarts == 2, "restarts: %+v", d.s.Machines())
			d.pause("win-1", true)
			d.ok(d.machine("win-1").Paused && !d.machine("win-1/wsl").Paused, "only the one that is paused")
			d.restart()
			d.ok(d.machine("win-1").Paused && d.machine("win-1/wsl").Restarts == 2, "known after a restart: %+v", d.s.Machines())
		}),
		seq("Pause: one with an end is over by itself, also after a restart", wide(10, 10), func(d *desk) {
			until := func(t int) Point { return epoch.Add(time.Duration(t) * time.Minute) }
			d.code(d.apply(Pause{Machine: "m", Paused: true, Until: until(0)}), CodeInvalid, "an end that has passed")
			d.ok(d.open("m"), "still open")
			d.apply(Pause{Machine: "m", Paused: true, Until: until(120)})
			d.sub("k", small, 1, ask{})
			d.why("k", "m is paused for another 2 h 00")
			d.ok(d.machine("m").PausedUntil == until(120), "the end is shown")
			d.at(60)
			d.restart()
			d.back("k")
			d.at(119)
			d.waits("k")
			d.at(120)
			d.granted("k", 120, "")
			d.ok(!d.machine("m").Paused && d.machine("m").PausedUntil.IsZero(), "over")
			d.apply(Pause{Machine: "m", Paused: true, Until: until(130)})
			d.pause("m", true)
			d.at(140)
			d.ok(d.machine("m").Paused, "a pause without an end replaces it")
		}),
		seq("Configuration: a new one keeps connections, readings, commands and the queue", func() setup { return office("demo").real() }, func(d *desk) {
			d.run("J", 1, 18, ask{runner: "linux", use: 5, work: true})
			d.hold("J", "s1")
			d.sub("k", 1, 10, ask{runner: "linux"})
			d.at(100)
			before, jobs := d.s.Machines(), len(d.s.Jobs())
			d.reconfigure(allow("demo", "shop"))
			d.ok(slices.Equal(before, d.s.Machines()), "the machines are as before: %+v", d.s.Machines())
			d.ok(len(d.s.Jobs()) == jobs && d.job("J").Held, "the jobs too: %+v", d.s.Jobs())
			d.waits("k")
			d.why("k", "2 GiB free")
			d.sub("n", 1, 1, lab("shop"))
			d.granted("n", 100, "lab")
		}),
		seq("Configuration: only the runners can change while everything goes on", func() setup { return office("demo").real() }, func(d *desk) {
			d.run("J", 1, 5, ask{runner: "linux"})
			for what, change := range map[string]func(*Config){
				"a reserve":         func(c *Config) { c.Machines[0].Reserve.Mem++ },
				"a disk limit":      func(c *Config) { c.Machines[0].MinDisk = GiB },
				"a new machine":     func(c *Config) { c.Machines = append(c.Machines, MachineConfig{Name: "linux-2"}) },
				"one that is gone":  func(c *Config) { c.Machines, c.Runners = c.Machines[1:], c.Runners[1:] },
				"another place":     func(c *Config) { c.Machines[2].Parent = "" },
				"another kind":      func(c *Config) { c.Machines[1].CountCommit = false },
				"another order":     func(c *Config) { c.Machines[0], c.Machines[3] = c.Machines[3], c.Machines[0] },
				"a time":            func(c *Config) { c.Times.HeadStart = time.Minute },
				"nothing that fits": func(c *Config) { *c = Config{} },
			} {
				c := d.cfg
				c.Machines, c.Runners = slices.Clone(c.Machines), slices.Clone(c.Runners)
				change(&c)
				s, _, err := d.s.Reconfigure(d.clock(), c)
				d.ok(err != nil && s == nil, "%s: %v", what, err)
			}
			d.reconfigure(func(c *Config) {
				c.Runners[0].SSH = ""
				c.Runners = append(c.Runners, RunnerConfig{Name: "second", Machine: "controller", SSH: "controller", Labels: []string{"linux"}})
			})
			d.refused("linux out of reach", ask{runner: "linux"}, CodeImpossible, "")
			d.sub("k", 1, 1, ask{runner: "second"})
			d.granted("k", 0, "second")
			d.ok(d.has("J"), "J goes on")
		}),
		seq("Configuration: an untested machine takes nothing, whatever ends a pause", func() setup { return office("demo").real() }, func(d *desk) {
			d.run("J", 1, 1, ask{runner: "wsl"})
			untested := func(on bool) Result {
				return d.reconfigure(func(c *Config) {
					for i := range c.Machines {
						if c.Machines[i].Name == "win-1" {
							c.Machines[i].Untested = on
						}
					}
				})
			}
			untested(true)
			d.ok(d.has("J"), "what runs goes on")
			d.sub("k", 1, 1, ask{runner: "wsl"})
			d.waits("k")
			d.pause("win-1", true)
			d.pause("win-1", false)
			d.waits("k")
			for _, name := range []string{"win-1", "win-1/wsl"} {
				m := d.machine(name)
				d.ok(!m.Open && m.Closed.Kind == BlockUntested && m.Closed.Machine == "win-1" && m.Untested == (name == "win-1"), "%s: %+v %+v", name, m, m.Closed)
				d.ok(m.Why == "win-1 is not tested yet: dmc agent add win-1", "%q", m.Why)
			}
			d.pause("win-1", true)
			m := d.machine("win-1")
			d.ok(m.Closed.Kind == BlockUntested && m.Paused, "both: %+v", m)
			d.pause("win-1", false)
			d.restart()
			d.at(20)
			d.sub("n", 1, 1, ask{runner: "wsl"})
			d.waits("n")
			d.ok(d.machine("win-1").Closed.Kind == BlockUntested, "after a restart: %+v", d.machine("win-1").Closed)
			untested(false)
			d.ok(d.open("win-1") && d.open("win-1/wsl"), "tested")
			d.granted("n", 20, "wsl")
		}),
	}
}
