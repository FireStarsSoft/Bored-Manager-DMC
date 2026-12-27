package sched

import (
	"regexp"
	"slices"
	"strconv"
)

func sequences() []sequence {
	oneBox := func(cpu, mem float64) func() setup { return func() setup { return one(cpu, mem) } }
	important := ask{important: true}
	windows := ask{need: []string{"windows"}}
	win, wsl, linux := ask{runner: "win"}, ask{runner: "wsl"}, ask{runner: "linux"}
	const small = 0.1 // threads of a job that is only about memory

	return []sequence{
		seq("S01 a small job goes first only while the head of the queue cannot be delayed", oneBox(20, 30), func(d *desk) {
			d.run("J1", 8, 6, ask{})
			d.run("J2", 4, 4, ask{})
			d.sub("I", 10, 10, important)
			d.waits("I")
			d.at(1)
			d.sub("J3", 2, 2, ask{})
			d.granted("J3", 1, "")
			d.at(2)
			d.sub("J4", 1, 1, ask{})
			d.waits("J4")
			d.why("J4", `would delay I: with only J1 and J3 left`)
			d.at(3)
			d.waits("I")
			d.finish("J2")
			d.granted("I", 3, "")
			d.waits("J4")
			d.at(4)
			d.waits("J4")
			d.finish("J1")
			d.granted("J4", 4, "")
		}),
		seq("S02 free places stay free when the ticket ahead will need them", oneBox(10, 10), func(d *desk) {
			d.run("J1", 4, 4, ask{})
			d.run("J2", 4, 4, ask{})
			d.sub("p", 6, 6, ask{})
			d.waits("p")
			d.at(1)
			d.sub("k", 2, 2, ask{})
			d.waits("k")
			d.why("k", "would delay p")
			d.at(2)
			d.waits("k")
			d.finish("J1")
			d.granted("p", 2, "")
			d.waits("k")
			d.at(3)
			d.waits("k")
			d.finish("J2")
			d.granted("k", 3, "")
		}),
		seq("S03 a stream of small jobs does not starve an important one", oneBox(10, 10), func(d *desk) {
			d.run("A", 3, 3, ask{})
			d.run("B", 3, 3, ask{})
			d.at(1)
			d.sub("I", 7, 7, important)
			ks := []string{"k1", "k2", "k3", "k4", "k5"}
			for i, k := range ks {
				d.at(2 + i)
				d.sub(k, 3, 3, ask{})
				d.waits(k)
			}
			d.at(10)
			d.waits(ks...)
			d.waits("I")
			d.finish("A")
			d.granted("I", 10, "")
			d.waits("k1")
			d.at(20)
			d.waits("k1")
			d.finish("B")
			d.granted("k1", 20, "")
			d.waits(ks[1:]...)
		}),
		seq("S04 tickets ahead count as jobs that may hold places", oneBox(10, 10), func(d *desk) {
			d.run("R", small, 7, ask{})
			d.sub("p1", small, 4, ask{})
			d.waits("p1")
			d.at(1)
			d.sub("p2", small, 4, ask{})
			d.waits("p2")
			d.at(2)
			d.sub("k", small, 3, ask{})
			d.waits("k")
			d.why("k", `would delay p2: with only p1 left`)
			d.at(10)
			d.finish("R")
			d.granted("p1", 10, "")
			d.granted("p2", 10, "")
			d.waits("k")
			d.at(20)
			d.waits("k")
			d.finish("p1")
			d.granted("k", 20, "")
		}),
		seq("S05 a job in the inner machine takes from the outer one too", desktop, func(d *desk) {
			d.sub("W1", 8, 11, windows)
			d.granted("W1", 0, "win")
			d.at(1)
			d.sub("L1", 8, 11, ask{})
			d.waits("L1")
			d.why("L1", `win-1 commit: 2\.5 GiB free`)
			d.at(2)
			d.sub("L2", 2, 2, ask{})
			d.granted("L2", 2, "wsl")
			d.at(3)
			d.sub("L3", 1, 1, ask{})
			d.waits("L3")
			d.at(10)
			d.waits("L1", "L3")
			d.finish("W1")
			d.granted("L1", 10, "")
			d.waits("L3")
			d.at(20)
			d.waits("L3")
			d.finish("L2")
			d.granted("L3", 20, "")
		}),
		seq("S06 an agent inside the virtual machine cannot add a machine", desktop, func(d *desk) {
			before := d.s.Machines()
			r := d.apply(Report{Machine: "debian", Readings: []Reading{{Machine: "debian", Boot: d.sites["win-1/wsl"].boot, Total: Level{CPU: th(8), Mem: gb(8)}}}})
			d.code(r, CodeInvalid, "the report of an unknown machine")
			d.ok(regexpMatch(`debian.*win-1/wsl`, r.Reason), "both are named: %q", r.Reason)
			d.ok(slices.Equal(before, d.s.Machines()), "nothing changes")
			d.ok(d.open("win-1/wsl"), "the machine stays open")
			d.sub("L", 1, 40, ask{})
			d.waits("L")
		}),
		seq("S07 a job that delays nobody passes, also when the room grows a little", func() setup {
			c := one(8, 9)
			c.sites["m"].room.Mem = gb(8)
			return c
		}, func(d *desk) {
			d.run("J1", small, 4, ask{})
			d.sub("p", small, 5, ask{})
			d.waits("p")
			d.at(1)
			d.sub("k", small, 3, ask{})
			d.granted("k", 1, "")
			d.at(2)
			d.room("m", func(l *Level) { l.Mem = gb(9) })
			d.waits("p")
		}),
		seq("S08 outside load alone keeps the head out: no door, and the largest room of 30 minutes counts", func() setup {
			c := one(20, 34)
			c.sites["m"].room.Mem = gb(17.5)
			return c
		}, func(d *desk) {
			room := func(v float64) { d.room("m", func(l *Level) { l.Mem = gb(v) }) }
			d.sub("I", small, 18, important)
			d.waits("I")
			d.why("I", "outside load")
			d.at(1)
			d.sub("k", small, 4, ask{})
			d.granted("k", 1, "")
			d.at(9)
			d.why("I", "outside load")
			d.at(10)
			room(20.5)
			d.waits("I")
			d.ok(!regexpMatch("outside", d.reason("I")), "now it is the jobs: %q", d.reason("I"))
			d.at(11)
			d.sub("k2", small, 3, ask{})
			d.waits("k2")
			d.sub("k3", small, 2.5, ask{})
			d.granted("k3", 11, "")
			d.waits("k2")
			d.at(12)
			room(17.5)
			d.why("I", "outside load")
			for t := 12; t <= 41; t++ {
				d.at(t)
				d.waits("k2", "I")
			}
			d.at(42)
			d.granted("k2", 42, "")
			d.waits("I")
			d.why("I", "outside load")
		}),
		seq("S09 a ticket nobody waits for is parked, holds no door and keeps its place", oneBox(12, 12), func(d *desk) {
			d.run("J", small, 6, ask{})
			d.sub("p", small, 7, ask{})
			d.waits("p")
			d.at(5)
			d.leave("p")
			d.at(6)
			d.sub("k", small, 6, ask{})
			d.waits("k")
			d.at(7)
			d.granted("k", 7, "")
			d.ok(d.job("p").Phase == PhaseParked, "p is parked")
			d.at(8)
			d.finish("J")
			d.at(20)
			d.finish("k")
			d.ok(d.job("p").Phase == PhaseParked, "p is still parked")
			d.at(25)
			d.sub("q", small, 7, ask{})
			d.granted("q", 25, "")
			d.at(30)
			d.code(d.back("p"), CodeOK, "waiting again")
			d.waits("p")
			d.ok(d.job("p").Arrived == epoch, "p keeps its time of arrival")
			d.at(31)
			d.sub("r", small, 5, ask{})
			d.granted("r", 31, "")
			d.waits("p")
			d.at(40)
			d.waits("p")
			d.finish("q")
			d.granted("p", 40, "")
		}),
		seq("S10 a restart of the inner machine ends its jobs and no others", func() setup { return flatNested(100, 100, 100, 100, 100) }, innerRestart),
		seq("S11 a restart of the outer machine ends every job on both", func() setup { return flatNested(100, 100, 100, 100, 100) }, func(d *desk) {
			innerRestart(d)
			d.at(20)
			d.reboot("win-1")
			for _, l := range []string{"W1", "W2", "L3"} {
				d.ended(l, CauseLost, 20)
			}
		}),
		seq("S12 silence frees nothing", oneBox(100, 21), func(d *desk) {
			silence(d)
			d.agent("m", true)
			d.ok(!d.open("m"), "the machine rests after the agent is back")
			d.at(41)
			d.ok(d.open("m"), "and opens after a minute")
			d.waits("k")
			d.why("k", `m memory: 8 GiB free`)
			d.at(100)
			d.waits("k")
			d.lives("J")
		}),
		seq("S13 a machine that comes back with a new identity has lost its jobs", oneBox(100, 21), func(d *desk) {
			silence(d)
			d.newBoot("m")
			d.agent("m", true)
			d.ended("J", CauseLost, 40)
			d.at(44)
			d.waits("k")
			d.at(45)
			d.granted("k", 45, "")
		}),
		seq("S14 two sessions see the same free machine: the second one waits", oneBox(40, 20), func(d *desk) {
			d.sub("a", 14, 11, ask{})
			d.granted("a", 0, "")
			d.ok(d.machine("m").Free.near(26, 9), "26 threads and 9 GiB are left: %+v", d.machine("m").Free)
			d.sub("b", 14, 11, ask{})
			d.waits("b")
		}),
		seq("S15 no seat without a fresh reading", oneBox(10, 10), func(d *desk) {
			d.sites["m"].unread = true
			d.at(2)
			d.sub("k", small, 4, ask{})
			d.waits("k")
			d.why("k", "no contact")
			d.at(3)
			d.waits("k")
			d.sites["m"].unread = false
			d.read()
			d.waits("k")
			d.why("k", "m rests")
			d.at(4)
			d.granted("k", 4, "")
		}),
		seq("S16 the same request key makes one ticket", oneBox(10, 10), func(d *desk) {
			a, b := d.sub("a", small, 4, ask{key: "K"}), d.sub("b", small, 4, ask{key: "K"})
			d.ok(a.Job.ID == b.Job.ID && b.Repeated && !a.Repeated, "the same job: %q %q", a.Job.ID, b.Job.ID)
			d.ok(len(d.s.Jobs()) == 1, "one job")
			d.ok(d.machine("m").Free.Mem == gb(6), "held once")
		}),
		seq("S17 a seat without holder ends 15 minutes after its last work", oneBox(10, 10), func(d *desk) {
			workOnAndOff(d)
			d.at(26)
			d.lives("L")
			d.at(27)
			d.ended("L", CauseIdle, 27)
		}),
		seq("S18 a seat given back without work ends at once", oneBox(10, 10), func(d *desk) {
			workOnAndOff(d)
			d.at(13)
			d.code(d.release("L"), CodeOK, "release")
			d.ended("L", CauseReleased, 13)
		}),
		seq("S19 a seat stays while the work goes on after its command", oneBox(10, 10), func(d *desk) {
			d.sub("L", small, 8, ask{})
			d.granted("L", 0, "")
			d.at(1)
			d.work("L", true)
			d.at(5)
			d.done("L", "")
			d.ok(d.job("L").Phase == PhaseClosing, "closing")
			d.at(6)
			d.sub("k", small, 5, ask{})
			d.waits("k")
			d.at(49)
			d.ok(d.job("L").Phase == PhaseClosing, "still closing")
			d.waits("k")
			d.at(50)
			d.waits("k")
			d.work("L", false)
			d.ended("L", CauseReleased, 50)
			d.granted("k", 50, "")
		}),
		seq("S20 a job that uses more than it asked for is counted as it is", oneBox(100, 21), func(d *desk) {
			d.run("A", small, 6, ask{use: 7.5, work: true})
			d.sub("k", small, 15, ask{})
			d.waits("k")
			d.ok(d.machine("m").Free.Mem == gb(13.5), "13.5 GiB are free: %+v", d.machine("m").Free)
			d.ok(len(d.job("A").Notices) == 1, "the job is told: %q", d.job("A").Notices)
		}),
		seq("S21 important jobs go one hour ahead, not further", oneBox(100, 10), func(d *desk) {
			d.run("X", small, 10, ask{})
			d.sub("O", small, 5, ask{})
			d.at(30)
			d.sub("I1", small, 5, important)
			d.at(70)
			d.sub("I2", small, 5, important)
			d.ok(d.queue() == "I1,O,I2", "order %s", d.queue())
			d.at(80)
			d.waits("I1")
			d.finish("X")
			d.granted("I1", 80, "")
			d.granted("O", 80, "")
			d.waits("I2")
		}),
		seq("S22 the head holds its door on every machine it could get", func() setup {
			a, as := box("a", [2]float64{100, 10}, [2]float64{100, 10})
			b, bs := box("b", [2]float64{100, 10}, [2]float64{100, 10})
			return setup{cfg: Config{Machines: []MachineConfig{a, b}, Runners: []RunnerConfig{linuxRunner("r-a", "a"), linuxRunner("r-b", "b")}, Times: minutes()}, sites: map[string]*site{"a": as, "b": bs}}
		}, func(d *desk) {
			d.run("JA", small, 4, ask{runner: "r-a"})
			d.run("JB", small, 4, ask{runner: "r-b"})
			d.sub("p", small, 8, ask{})
			d.waits("p")
			d.at(1)
			d.sub("k", small, 6, ask{})
			d.waits("k")
			d.why("k", `r-a: it would delay p.*r-b: it would delay p`)
			d.at(10)
			d.waits("k")
			d.finish("JB")
			d.granted("p", 10, "r-b")
			d.granted("k", 10, "r-a")
		}),
		seq("S23 --mem max takes all that delays nobody", oneBox(100, 21), func(d *desk) {
			d.run("J", small, 10, ask{})
			d.sub("p", small, 13, ask{})
			d.waits("p")
			d.at(1)
			d.sub("k", small, 2, ask{memMax: true})
			d.waits("p")
			d.granted("k", 1, "")
			d.ok(d.seats["k"].given.Mem == gb(8), "k gets 8 GiB: %s", gib(d.seats["k"].given.Mem))
		}),
		seq("S24 a runner needs every label", func() setup { return office() }, func(d *desk) {
			d.pick("nothing said: a Linux runner", ask{}, "linux", "wsl")
			d.pick("windows", windows, "win")
			d.refused("windows and kvm", ask{need: []string{"windows", "kvm"}}, CodeImpossible, "label kvm")
			d.refused("windows and linux", ask{need: []string{"windows", "linux"}}, CodeInvalid, "windows and linux")
			d.refused("lab without approval", ask{need: []string{"lab"}, project: "demo"}, CodeImpossible, "not approved")
		}),
		seq("S25 too large for every machine is refused, too large for now waits", func() setup { return office() }, func(d *desk) {
			d.code(d.sub("k", 4, 40, ask{}), CodeOK, "40 GiB")
			d.waits("k")
			d.why("k", `^wsl: .*win-1 (memory|commit)`)
			d.refused("130 GiB", ask{}, CodeImpossible, "GiB", 4, 130)
		}),
		seq("S26 a restart of the controller keeps queue and seats, and starts the short limits again", oneBox(10, 10), func(d *desk) {
			d.sub("L1", small, 3, ask{seatOnly: true})
			d.sub("L2", small, 6, ask{})
			d.sub("a", small, 7, ask{})
			d.sub("b", small, 1, important)
			d.at(1)
			d.sub("c", small, 7, ask{})
			d.sub("e", small, 6, important)
			d.at(10)
			jobs := func() (out []string) {
				for _, j := range d.s.Jobs() {
					out = append(out, j.ID, j.Machine, string(j.Phase), strconv.Itoa(int(j.Arrived)), strconv.Itoa(int(j.Granted)))
				}
				return out
			}
			before, seats := jobs(), len(d.seats)
			d.ok(d.queue() == "e,a,c" && seats == 3, "three wait (%s), three have a seat (%d)", d.queue(), seats)
			d.restart()
			d.ok(slices.Equal(before, jobs()), "the same jobs: %v %v", before, jobs())
			d.ok(!d.open("m"), "the machine rests")
			d.hold("L2", "")
			d.hold("b", "")
			for _, n := range []string{"a", "c", "e"} {
				d.back(n)
			}
			d.finish("L2")
			d.ended("L2", CauseReleased, 10)
			d.waits("e")
			d.why("e", "m rests")
			d.ok(len(d.seats) == seats, "no seat is given meanwhile, although e would fit")
			d.at(11)
			d.ok(d.open("m"), "open after a minute")
			d.granted("e", 11, "")
			d.at(25)
			d.lives("L1")
			d.at(26)
			d.ended("L1", CauseNeverStarted, 26)
		}),
		{"S27 outside load is worked out reading by reading, then smoothed", smoothing},
		seq("S28 a parked ticket ends after a day", oneBox(10, 10), func(d *desk) {
			d.run("J", small, 8, ask{})
			d.sub("p", small, 5, ask{})
			d.leave("p")
			d.at(2)
			d.ok(d.job("p").Phase == PhaseParked, "parked")
			d.at(1441)
			d.ok(d.job("p").Phase == PhaseParked, "kept")
			d.at(1442)
			d.ended("p", CauseExpired, 1442)
		}),
		seq("S29 naming a runner stands for its labels, not for the approval", func() setup { return office("demo") }, func(d *desk) {
			at := func(runner, project string, need ...string) ask {
				return ask{runner: runner, project: project, need: need}
			}
			d.pick("lab alone", at("lab", "demo"), "lab")
			d.refused("lab for another project", at("lab", "shop"), CodeImpossible, "not approved")
			d.pick("win, and linux is not added", at("win", "demo"), "win")
			d.refused("wsl with kvm", at("wsl", "demo", "kvm"), CodeImpossible, "label kvm")
			d.refused("linux with windows", at("linux", "demo", "windows"), CodeImpossible, "label windows")
			d.refused("win with linux", at("win", "demo", "linux"), CodeImpossible, "label linux")
			d.refused("lab with kvm", at("lab", "demo", "kvm"), CodeImpossible, "label kvm")
			d.pick("linux with kvm", at("linux", "demo", "kvm"), "linux")
			d.refused("an unknown runner", at("nosuch", "demo"), CodeImpossible, "nosuch")
			d.pick("no runner named: lab is not offered", at("", "demo"), "linux", "wsl")
			d.sub("L", 1, 1, at("lab", "demo"))
			d.granted("L", 0, "lab")
		}),
		seq("S30 only a runner that the typing machine can reach", func() setup { return office("demo") }, func(d *desk) {
			at := func(from, runner string, need ...string) ask {
				return ask{from: from, runner: runner, need: need, project: "demo"}
			}
			for _, f := range []string{"win-1", "win-1/wsl"} {
				d.pick(f, at(f, ""), "linux", "wsl")
				d.pick(f+": windows", at(f, "", "windows"), "win")
				d.pick(f+": lab", at(f, "", "lab"), "lab")
			}
			for _, f := range []string{"linux-1", "controller"} {
				d.pick(f, at(f, ""), "linux")
				d.refused(f+": windows", at(f, "", "windows"), CodeImpossible, "cannot be reached from "+f)
				d.refused(f+": the runner wsl", at(f, "wsl"), CodeImpossible, "cannot be reached from "+f)
				d.pick(f+": lab", at(f, "", "lab"), "lab")
			}
			d.run("T", small, 15, linux)
			d.sub("a", 2, 10, ask{from: "linux-1"})
			d.waits("a")
			d.sub("b", 2, 10, ask{})
			d.granted("b", 0, "wsl")
			d.at(5)
			d.waits("a")
			d.finish("T")
			d.granted("a", 5, "linux")
		}),
		seq("S31 without an SSH alias a machine serves only itself", func() setup {
			c := office()
			c.cfg.Runners[0].SSH = ""
			return c
		}, func(d *desk) {
			d.sub("a", 1, 1, ask{})
			d.granted("a", 0, "wsl")
			d.sub("b", 1, 1, ask{from: "linux-1"})
			d.granted("b", 0, "linux")
			d.refused("kvm from win-1", ask{need: []string{"kvm"}}, CodeImpossible, "cannot be reached")
		}),
		seq("S32 the end of a step closes nothing, and a held seat is not released", desktop, func(d *desk) {
			d.sub("W", 8, 11, windows)
			d.granted("W", 0, "")
			d.at(1)
			d.code(d.hold("W", "s1"), CodeOK, "a step")
			d.sub("k", 8, 11, windows)
			d.waits("k")
			d.code(d.release("W"), CodeHeld, "release")
			d.at(2)
			d.done("W", "s1")
			d.ok(d.job("W").Phase == PhaseRunning, "still running")
			d.waits("k")
			d.code(d.release("W"), CodeHeld, "release under the first command")
			d.at(30)
			d.ok(d.has("W"), "still running")
			d.finish("W")
			d.ended("W", CauseReleased, 30)
			d.granted("k", 30, "")
			d.code(d.hold("W", "s2"), CodeGone, "a step in an ended seat")
		}),
		seq("S33 a seat taken without a command lives by its steps", desktop, func(d *desk) {
			w := windows
			w.seatOnly = true
			d.sub("W", 8, 11, w)
			d.granted("W", 0, "")
			d.at(1)
			d.hold("W", "s1")
			d.sub("k", 8, 11, windows)
			d.at(20)
			d.ok(d.has("W"), "a step without visible work keeps it")
			d.done("W", "s1")
			d.at(30)
			d.ok(d.has("W"), "kept between two steps")
			d.hold("W", "s2")
			d.at(31)
			d.code(d.release("W"), CodeHeld, "release")
			d.at(50)
			d.done("W", "s2")
			d.at(64)
			d.waits("k")
			d.code(d.release("W"), CodeOK, "release")
			d.ended("W", CauseReleased, 64)
			d.granted("k", 64, "")
		}),
		seq("S34 the first command ends while a step works: the seat stays", desktop, func(d *desk) {
			d.sub("W", 8, 11, windows)
			d.at(1)
			d.hold("W", "s1")
			d.sub("k", 8, 11, windows)
			d.at(2)
			d.finish("W")
			d.ok(d.job("W").Phase == PhaseClosing, "closing")
			d.code(d.hold("W", "s2"), CodeGone, "a further step")
			d.code(d.release("W"), CodeHeld, "release")
			d.at(40)
			d.ok(d.job("W").Phase == PhaseClosing, "still closing")
			d.waits("k")
			d.done("W", "s1")
			d.granted("k", 40, "")
		}),
		seq("S35 a step that was cut off has 15 minutes to come back", desktop, func(d *desk) {
			d.sub("W", 8, 11, windows)
			d.at(1)
			d.hold("W", "s1")
			d.sub("k", 8, 11, windows)
			d.at(2)
			d.finish("W")
			d.at(3)
			d.restart()
			d.back("k")
			d.at(5)
			d.ok(d.job("W").Phase == PhaseClosing, "kept over a restart of the controller")
			d.waits("k")
			d.code(d.hold("W", "s1"), CodeOK, "the step is back")
			d.at(40)
			d.waits("k")
			d.cut("W", "s1") // counts as gone in minute 42
			d.at(56)
			d.ok(d.job("W").Phase == PhaseClosing, "kept for 15 minutes")
			d.waits("k")
			d.at(57)
			d.ended("W", CauseReleased, 57)
			d.granted("k", 57, "")
		}),
		seq("S36 two readings without a running system end the jobs inside", desktop, func(d *desk) {
			d.run("W1", 1, 1, win)
			d.run("L1", 1, 1, wsl)
			d.run("L2", 1, 1, ask{runner: "wsl", seatOnly: true, work: true})
			d.sites["win-1/wsl"].unread = true
			d.at(2)
			d.sub("L3", 1, 1, wsl)
			d.at(40)
			d.ok(d.has("W1", "L1", "L2"), "a reading that fails ends nothing")
			d.waits("L3")
			d.sub("W2", 1, 1, windows)
			d.granted("W2", 40, "")
			d.inner(false)
			d.ok(d.has("W1", "L1", "L2"), "nor does one reading")
			d.at(41)
			d.ended("L1", CauseLost, 41)
			d.ended("L2", CauseLost, 41)
			d.ok(d.has("W1", "W2"), "the jobs outside stay")
			d.code(d.hold("L1", "s"), CodeLost, "a step in a lost seat")
			d.code(d.back("L1"), CodeLost, "waiting for a lost seat")
			d.sites["win-1/wsl"].unread = false
			d.at(60)
			d.waits("L3")
			d.inner(true)
			d.at(64)
			d.waits("L3")
			d.at(65)
			d.granted("L3", 65, "")
		}),
		seq("S37 the two readings must follow each other", desktop, func(d *desk) {
			d.run("L1", 1, 1, wsl)
			d.inner(false)
			d.ok(!d.open("win-1/wsl") && d.open("win-1"), "closed at once")
			d.sites["win-1/wsl"].off = false // it was a slip: the same machine still runs
			d.report("win-1")
			d.ok(d.open("win-1/wsl"), "open again")
			d.inner(false)
			d.ok(d.has("L1"), "off, on, off: kept")
			d.agent("win-1", false)
			d.at(40)
			d.ok(d.has("L1"), "agent away: kept")
			d.agent("win-1", true)
			d.ok(d.has("L1"), "the first reading after it is back: kept")
			d.at(41)
			d.ended("L1", CauseLost, 41)
		}),
		seq("S38 behind a job that runs for days small jobs pass, until the ticket has waited 72 hours", oneBox(10, 10), func(d *desk) {
			d.sub("R", small, 7, ask{})
			d.granted("R", 0, "")
			d.sub("p1", small, 4, ask{})
			d.at(1)
			d.sub("p2", small, 4, ask{})
			d.at(2)
			d.sub("k", small, 3, ask{})
			d.waits("k")
			d.why("k", `would delay p2: with only p1 left`)
			d.at(239)
			d.waits("k")
			d.at(240)
			d.granted("k", 240, "")
			d.waits("p1", "p2")
			d.at(300)
			d.finish("k")
			d.at(4320)
			d.sub("k2", small, 3, ask{})
			d.granted("k2", 4320, "")
			d.finish("k2")
			d.at(4321)
			d.sub("k3", small, 3, ask{})
			d.waits("k3")
			d.why("k3", "would delay p2")
			d.at(4400)
			d.waits("k3")
			d.finish("R")
			d.granted("p1", 4400, "")
			d.granted("p2", 4400, "")
			d.waits("k3")
			d.finish("p1")
			d.granted("k3", 4400, "")
		}),
		seq("S39 an important job that comes 10 minutes later goes first", oneBox(10, 10), func(d *desk) {
			d.run("J", small, 10, ask{})
			d.sub("o", small, 6, ask{})
			d.at(10)
			d.sub("I", small, 6, important)
			d.ok(d.queue() == "I,o", "order %s", d.queue())
			d.at(20)
			d.waits("o", "I")
			d.finish("J")
			d.granted("I", 20, "")
			d.waits("o")
			d.why("o", `memory: 4 GiB free`)
			d.at(30)
			d.finish("I")
			d.granted("o", 30, "")
		}),
		seq("S40 a command that was cut off comes back as the holder", oneBox(10, 10), func(d *desk) {
			a := d.sub("a", small, 8, ask{key: "K"})
			d.granted("a", 0, "")
			d.sub("k", small, 8, ask{})
			d.at(5)
			d.cut("a", "")
			d.at(12)
			again := d.sub("a2", small, 8, ask{key: "K"})
			d.ok(again.Repeated && again.Job.ID == a.Job.ID && len(d.s.Jobs()) == 2, "the same job")
			d.code(d.hold("a", ""), CodeOK, "holding again")
			d.at(40)
			d.ok(d.has("a"), "not idle")
			d.code(d.release("a"), CodeHeld, "release")
			d.at(41)
			d.hold("a", "") // over a second connection; there is still one holder
			d.at(70)
			d.waits("k")
			d.finish("a")
			d.ended("a", CauseReleased, 70)
			d.granted("k", 70, "")
			d.at(80)
			d.cut("k", "") // counts as gone in minute 82
			d.at(97)
			d.ended("k", CauseIdle, 97)
			d.code(d.hold("k", ""), CodeGone, "too late")
		}),
		seq("S41 --cpus max", oneBox(20, 30), func(d *desk) {
			d.run("J", 8, 2, ask{})
			d.sub("p", 14, 2, ask{})
			d.waits("p")
			d.at(1)
			d.code(d.sub("i", 1, 1, ask{cpuMax: true, important: true}), CodeInvalid, "max for an important job")
			d.sub("k", 2, 1, ask{cpuMax: true})
			d.granted("k", 1, "")
			d.ok(d.seats["k"].given == Amount{th(6), gb(1)}, "6 threads and 1 GiB: %+v", d.seats["k"].given)
			d.finish("k")
			d.at(2)
			d.sub("n", 2, 1, ask{cpuMax: true, memMax: true})
			d.granted("n", 2, "")
			d.ok(d.seats["n"].given == Amount{th(6), gb(28)}, "6 threads and 28 GiB: %+v", d.seats["n"].given)
			d.finish("J")
			d.granted("p", 2, "")
		}),
		seq("S42 the 15 minutes count only while the machine and the one around it are open", desktop, func(d *desk) {
			d.run("L", 1, 1, ask{runner: "wsl", seatOnly: true})
			d.at(10)
			d.pause("win-1", true)
			d.sub("n", 1, 1, ask{})
			d.waits("n")
			d.why("n", "win-1 is paused")
			d.at(100)
			d.ok(d.has("L"), "kept while win-1 is paused")
			d.cancel("n")
			d.pause("win-1", false)
			d.at(114)
			d.ok(d.has("L"), "counts from the start again")
			d.at(115)
			d.ended("L", CauseNeverStarted, 115)
		}),
		seq("S43 no door on a machine that stays closed", desktop, func(d *desk) {
			d.inner(false)
			d.sub("L2", 1, 11, ask{need: []string{"wsl"}})
			d.sub("W", 1, 8, windows)
			d.at(29)
			d.waits("W")
			d.why("W", "would delay L2")
			d.at(30)
			d.granted("W", 30, "")
			d.waits("L2")
			d.at(40)
			d.inner(true)
			d.at(46)
			d.ok(d.open("win-1/wsl"), "open again")
			d.sub("W2", 1, 4, windows)
			d.waits("W2")
			d.why("W2", "would delay L2")
			d.finish("W")
			d.granted("L2", 46, "")
			d.waits("W2")
		}),
		seq("S44 those 30 minutes are without a break", desktop, func(d *desk) {
			d.pause("win-1/wsl", true)
			d.sub("L", 1, 11, ask{need: []string{"wsl"}})
			d.sub("b", 1, 13, windows)
			d.waits("b")
			d.cancel("L")
			d.granted("b", 0, "")
			d.finish("b")
			d.run("J", 1, 6, win)
			d.sub("M", 1, 11, ask{need: []string{"wsl"}})
			d.sub("W", 1, 4, windows)
			d.at(20)
			d.pause("win-1/wsl", false)
			d.waits("W")
			d.at(21)
			d.pause("win-1/wsl", true)
			d.at(50)
			d.waits("W")
			d.why("W", "would delay M")
			d.at(51)
			d.granted("W", 51, "")
		}),
	}
}

func innerRestart(d *desk) {
	d.run("W1", 1, 1, ask{runner: "win"})
	d.run("L1", 1, 1, ask{runner: "wsl"})
	d.run("L2", 1, 1, ask{runner: "wsl"})
	d.reboot("win-1/wsl")
	d.ended("L1", CauseLost, 0)
	d.ended("L2", CauseLost, 0)
	d.ok(d.has("W1"), "W1 stays")
	d.at(1)
	d.sub("W2", 1, 1, ask{need: []string{"windows"}})
	d.granted("W2", 1, "")
	d.sub("L3", 1, 1, ask{})
	d.waits("L3")
	d.at(4)
	d.waits("L3")
	d.at(5)
	d.granted("L3", 5, "")
}

func silence(d *desk) {
	d.run("J", 0.1, 13, ask{use: 6, work: true})
	d.agent("m", false)
	d.at(10)
	d.sub("k", 0.1, 13, ask{})
	d.waits("k")
	d.why("k", "no contact")
	d.at(40)
	d.waits("k")
	d.lives("J")
}

func workOnAndOff(d *desk) {
	d.sub("L", 0.1, 4, ask{seatOnly: true})
	d.granted("L", 0, "")
	d.ok(d.job("L").Phase == PhaseGranted, "granted, nothing runs yet")
	d.at(1)
	d.work("L", true)
	d.ok(d.job("L").Phase == PhaseRunning, "running")
	d.at(5)
	d.work("L", false)
	d.at(10)
	d.work("L", true)
	d.at(12)
	d.work("L", false)
}

// smoothing runs with the usual window of 5 minutes.
func smoothing() *desk {
	c := one(20, 30)
	c.cfg.Times.LoadWindow = DefaultTimes().LoadWindow
	d := newDesk(c)
	outside := func(cpu, mem float64) {
		d.sites["m"].room = Level{CPU: th(20 - cpu), Mem: gb(30 - mem)}
	}
	outside(3, 3)
	d.at(10)
	outside(6, 6)
	d.at(11)
	outside(3, 3)
	d.at(12)
	d.ok(d.machine("m").Outside.near(3.6, 6), "peak of memory, mean of CPU: %+v", d.machine("m").Outside)
	d.at(16)
	d.ok(d.machine("m").Outside.near(3, 3), "after 5 minutes it is forgotten: %+v", d.machine("m").Outside)
	d.run("J", 1, 7, ask{use: 7, work: true})
	d.at(25)
	d.ok(d.machine("m").Outside.near(3, 3), "a job is not outside load: %+v", d.machine("m").Outside)
	d.finish("J")
	d.at(26)
	d.ok(d.machine("m").Outside.near(3, 3), "nor is it after its end: %+v", d.machine("m").Outside)
	d.ok(d.machine("m").Free.near(17, 27), "its place is free at once: %+v", d.machine("m").Free)
	return d
}

// refused checks a request that must be turned away. at gives threads and GiB; without it both are 1.
func (d *desk) refused(what string, a ask, c Code, pattern string, at ...float64) {
	cpu, mem := 1.0, 1.0
	if len(at) == 2 {
		cpu, mem = at[0], at[1]
	}
	before := len(d.s.Jobs())
	_, r := d.s.Apply(d.clock(), d.submit("x", cpu, mem, a))
	d.code(r, c, what)
	d.ok(regexpMatch(pattern, r.Reason), "%s: the reason matches %q: %q", what, pattern, r.Reason)
	d.ok(len(d.s.Jobs()) == before, "%s: no ticket", what)
}

// pick checks which runners a request may get.
func (d *desk) pick(what string, a ask, want ...string) {
	var got []string
	next, r := d.s.Apply(d.clock(), d.submit("x", 0.1, 0.1, a))
	if r.Code != CodeOK {
		d.ok(false, "%s: refused: %s", what, r.Reason)
		return
	}
	for _, t := range next.leases {
		if t.ID == r.Job.ID {
			got = append(got, t.Runners...)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	d.ok(slices.Equal(got, want), "%s: %v, want %v", what, got, want)
}

func regexpMatch(pattern, s string) bool { return regexp.MustCompile(pattern).MatchString(s) }
