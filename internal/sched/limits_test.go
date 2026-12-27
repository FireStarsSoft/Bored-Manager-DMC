package sched

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

// limitSequences are about single limits: disk, heat, the sizes of a request, silence, readings, and who may resume a
// ticket. One step is five seconds and the limits are the usual ones, if not said otherwise.
func limitSequences() []sequence {
	box := func() setup { return one(20, 30).real() }
	wide := func() setup { return one(30, 30) }
	const small = 0.1
	const minute = 12 // steps
	return []sequence{
		seq("Disk: below the limit no new job, and the running one stays", func() setup {
			c := box()
			c.cfg.Machines[0].MinDisk, c.sites["m"].disk = 20*GiB, 20*GiB
			return c
		}, func(d *desk) {
			d.run("J", 1, 1, ask{})
			d.sites["m"].disk = 20*GiB - 1
			d.at(1)
			d.sub("k", 1, 1, ask{})
			d.waits("k")
			d.why("k", "m .*free disk")
			d.ok(!d.open("m") && d.has("J"), "closed, J stays")
			d.sites["m"].disk = 20 * GiB
			d.at(2)
			d.granted("k", 2, "")
		}),
		seq("Disk: a full outer machine closes the inner one", func() setup {
			c := desktop().real()
			c.cfg.Machines[0].MinDisk = 20 * GiB
			return c
		}, func(d *desk) {
			d.sub("k", 1, 1, ask{})
			d.waits("k")
			d.why("k", "wsl: win-1 .*free disk")
			d.ok(!d.open("win-1/wsl"), "closed")
			d.ok(regexpMatch("^win-1 ", d.machine("win-1/wsl").Why), "it names the machine: %q", d.machine("win-1/wsl").Why)
		}),
		seq("Heat: hotter than the limit, or not measured, no new job; from 90 degrees the job is told", func() setup {
			c := box()
			c.cfg.Machines[0].MaxTempC, c.sites["m"].temp = 70, 70
			return c
		}, func(d *desk) {
			d.run("J", 1, 1, ask{})
			for i, v := range []float64{70.1, 0, -3, 89.9, 90} {
				d.sites["m"].temp = v
				d.at(2*i + 1)
				d.ok(!d.open("m"), "%v degrees: closed", v)
				d.ok((len(d.job("J").Notices) > 0) == (v >= 90), "%v degrees: %q", v, d.job("J").Notices)
				d.sites["m"].temp = 70
				d.at(2*i + 2)
				d.ok(d.open("m"), "70 degrees: open")
			}
			d.ok(d.has("J"), "J was never stopped")
		}),
		seq("Memory: the soft amount does not make the seat smaller", box, func(d *desk) {
			ask := func(name string, mem, soft float64) Submit {
				ev := d.submit(name, 1, mem, ask{})
				ev.MemSoft = gb(soft)
				return ev
			}
			r := d.apply(ask("a", 20, 5))
			d.code(r, CodeOK, "soft below hard")
			d.ok(r.Job.Phase == PhaseGranted && r.Job.MemSoft == gb(5) && r.Job.Given.Mem == gb(20), "%+v", r.Job)
			d.ok(d.machine("m").Free.Mem == gb(10), "10 GiB are left")
			d.ok(d.apply(ask("b", 11, 1)).Job.Phase == PhaseQueued, "11 GiB with 1 soft wait")
			d.code(d.apply(ask("c", 4, 5)), CodeInvalid, "soft above hard")
			d.code(d.apply(ask("e", 4, -1)), CodeInvalid, "soft below zero")
		}),
		seq("Size: the ready-made ones, and auto from earlier runs", wide, func(d *desk) {
			size := func(s Size, peak Amount) Submit {
				ev := d.submit("a", 0, 0, ask{})
				ev.Size, ev.Peak = s, peak
				return ev
			}
			is := func(what string, ev Submit, cpu, mem int64) {
				_, r := d.s.Apply(d.clock(), ev)
				d.code(r, CodeOK, what)
				d.ok(r.Job.Asked == Amount{cpu, mem}, "%s: %+v", what, r.Job.Asked)
			}
			is("s", size(SizeS, Amount{}), 2*Thread, 2*GiB)
			is("m", size(SizeM, Amount{}), 8*Thread, 6*GiB)
			is("l", size(SizeL, Amount{}), 12*Thread, 12*GiB)
			is("auto, never run before", size(SizeAuto, Amount{}), 8*Thread, 6*GiB)
			is("auto", size(SizeAuto, Amount{2500, 3 * GiB}), 2500, 9*GiB/2)
			is("auto, just as large as l", size(SizeAuto, Amount{12 * Thread, 8 * GiB}), 12*Thread, 12*GiB)
			bad := func(what string, ev Submit, pattern string) {
				_, r := d.s.Apply(d.clock(), ev)
				d.code(r, CodeInvalid, what)
				d.ok(regexpMatch(pattern, r.Reason), "%s: %q matches %q", what, r.Reason, pattern)
			}
			is("auto, only the memory is known", size(SizeAuto, Amount{0, 2 * GiB}), 8*Thread, 3*GiB)
			is("auto, only the threads are known", size(SizeAuto, Amount{4 * Thread, 0}), 4*Thread, 6*GiB)
			bad("auto, much memory and no threads", size(SizeAuto, Amount{0, 20 * GiB}), `--cpus 8 --mem 30g`)
			bad("auto, an absurd peak", size(SizeAuto, Amount{Thread, math.MaxInt64}), "earlier use")
			bad("auto, too much memory", size(SizeAuto, Amount{Thread, 9 * GiB}), `--cpus 1 --mem 13\.5g`)
			bad("auto, too many threads", size(SizeAuto, Amount{12500, GiB}), `--cpus 12\.5 --mem 1\.5g`)
			bad("no such size", size("xl", Amount{}), "xl")
			both := size(SizeS, Amount{})
			both.CPU = Thread
			bad("size and CPU", both, "size")
			urgent := size(SizeAuto, Amount{})
			urgent.Important, urgent.Reason = true, "a test"
			bad("auto for an important job", urgent, "important")
			urgent.Size = SizeM
			is("m for an important job", urgent, 8*Thread, 6*GiB)
		}),
		seq("Silence: a holder is gone after 90 seconds, not before", box, func(d *desk) {
			d.run("J", 1, 1, ask{})
			d.cut("J", "") // its last sign was at 0
			d.at(17)
			d.code(d.release("J"), CodeHeld, "release after 85 seconds")
			d.at(18)
			d.ok(!d.job("J").Held, "gone after 90 seconds")
			d.hold("J", "")
			d.at(18 + 30*minute)
			d.ok(d.has("J") && d.job("J").Held, "held again, half an hour without visible work")
			d.cut("J", "")
			d.at(18 + 30*minute + 18 + 15*minute)
			d.ok(d.has("J"), "the 15 minutes start with the first two readings after that")
			d.at(18 + 30*minute + 18 + 15*minute + 1)
			d.ended("J", CauseIdle, 18+30*minute+18+15*minute+1)
		}),
		seq("Silence: a waiting command that is gone gets no seat; the ticket is parked 2 minutes after its last sign", box, func(d *desk) {
			d.run("J", 1, 30, ask{})
			d.sub("k", 1, 10, ask{})
			d.tasks["k"].waits = false
			d.at(18)
			d.finish("J")
			d.at(19)
			d.ended("J", CauseReleased, 19)
			d.waits("k")
			d.why("k", "no command waits")
			d.at(23)
			d.waits("k")
			d.at(24)
			d.ok(d.job("k").Phase == PhaseParked, "parked")
			d.at(30)
			d.back("k")
			d.granted("k", 30, "")
		}),
		seq("Silence: two commands wait for one ticket, and one is enough", box, func(d *desk) {
			d.run("J", 1, 30, ask{})
			d.sub("k", 1, 10, ask{})
			d.apply(Wait{ID: d.tasks["k"].id, Who: "other", From: "m"})
			d.apply(Leave{ID: d.tasks["k"].id, Who: "other"})
			d.at(10 * minute)
			d.waits("k")
			d.finish("J")
			d.at(10*minute + 1)
			d.granted("k", 10*minute+1, "")
			d.ok(d.job("k").Held, "held by the command that waited")
		}),
		seq("Readings: work has ended after two readings in a row", box, func(d *desk) {
			d.run("J", 1, 5, ask{work: true, use: 8})
			d.at(1)
			d.done("J", "")
			gone := func(on bool) {
				d.tasks["J"].work, d.tasks["J"].use = !on, Amount{Mem: gb(8)}
				if on {
					d.tasks["J"].use = Amount{}
				}
			}
			for i := 2; i < 20; i += 2 {
				gone(true)
				d.at(i)
				d.ok(d.job("J").Phase == PhaseClosing, "one reading without work")
				d.ok(d.machine("m").Held.Mem == gb(8), "and the place is still held")
				gone(false)
				d.at(i + 1)
			}
			gone(true)
			d.at(20)
			d.sites["m"].unread = true
			d.at(21)
			d.sites["m"].unread = false
			d.at(22)
			d.ok(d.job("J").Phase == PhaseClosing, "a reading that failed in between: not in a row")
			d.at(23)
			d.ended("J", CauseReleased, 23)
		}),
		seq("Readings: only those after the end of the command count", box, func(d *desk) {
			d.run("J", 1, 5, ask{})
			d.at(10) // nothing was ever seen
			k := d.tasks["J"]
			k.work, k.holders = true, map[string]bool{} // the command starts a container and ends at once
			d.apply(Done{ID: k.id, Who: k.who})
			d.ok(d.job("J").Phase == PhaseClosing, "it is not released on old readings")
			d.at(20)
			d.ok(d.job("J").Phase == PhaseClosing, "the container runs")
			d.finish("J")
			d.at(21)
			d.ended("J", CauseReleased, 21)
		}),
		seq("Readings: the late end of the first command gives a step that was cut off no further 15 minutes", box, func(d *desk) {
			d.run("J", 1, 5, ask{})
			d.hold("J", "s1")
			d.cut("J", "s1")
			d.cut("J", "") // both are gone at 18, and the 15 minutes of the step start then
			d.at(10 * minute)
			d.ok(!d.job("J").Held, "nobody holds it")
			d.done("J", "")
			d.at(18 + 15*minute - 1)
			d.ok(d.job("J").Phase == PhaseClosing, "the step may still come back")
			d.at(18 + 15*minute)
			d.ended("J", CauseReleased, 18+15*minute)
		}),
		seq("Place: a ticket belongs to the machine it was typed on", func() setup { return office("demo").real() }, func(d *desk) {
			d.run("full", 1, 20, ask{runner: "linux"})
			d.sub("k", 1, 10, ask{runner: "linux"})
			d.leave("k")
			d.at(2 * minute)
			d.ok(d.job("k").Phase == PhaseParked, "parked")
			id := d.tasks["k"].id
			for _, from := range []string{"linux-1", "controller", "elsewhere", ""} {
				d.code(d.apply(Wait{ID: id, Who: "w", From: from}), CodeImpossible, "waiting on "+from)
			}
			d.ok(d.job("k").Phase == PhaseParked, "still parked")
			d.code(d.apply(Wait{ID: id, Who: "w", From: "win-1/wsl"}), CodeOK, "Windows and its virtual machine are one place")
			d.waits("k")
			d.code(d.apply(Leave{ID: id, Who: "w"}), CodeOK, "leaving")
			full := d.tasks["full"].id
			d.code(d.apply(Hold{ID: full, Who: "s", Step: "s", From: "linux-1"}), CodeImpossible, "a step from linux-1")
			d.code(d.apply(Hold{ID: full, Who: "s", Step: "s", From: "win-1/wsl"}), CodeOK, "a step from the virtual machine")
			d.code(d.apply(Wait{ID: full, Who: "w", From: "linux-1"}), CodeImpossible, "waiting for a seat on linux-1")
			d.code(d.apply(Wait{ID: full, Who: "w", From: "win-1"}), CodeOK, "waiting for a seat it has")
		}),
		seq("Contact: 15 seconds old is fresh, older is not, and then the machine rests for a minute", box, func(d *desk) {
			d.agent("m", false)
			d.at(3)
			d.ok(d.open("m"), "15 seconds")
			d.at(4)
			d.ok(!d.open("m"), "20 seconds")
			d.sub("k", 1, 1, ask{})
			d.waits("k")
			d.at(10)
			d.agent("m", true)
			d.at(21)
			d.waits("k")
			d.at(22)
			d.granted("k", 22, "")
			d.agent("m", false)
			d.at(23)
			d.agent("m", true)
			d.ok(d.open("m"), "a quick reconnect brings no rest")
		}),
		seq("Identity: two configured machines on one kernel are both closed, and no job is ended by it", func() setup { return office().real() }, func(d *desk) {
			d.run("J", 1, 1, ask{runner: "linux"})
			d.sites["linux-1"].boot = d.sites["win-1/wsl"].boot
			r := d.report("linux-1")
			d.code(r, CodeInvalid, "the report")
			d.ok(regexpMatch("duplicate kernel: linux-1 and win-1/wsl", r.Reason), "%q", r.Reason)
			d.at(5)
			for _, m := range []string{"linux-1", "win-1/wsl"} {
				d.ok(!d.open(m) && regexpMatch("duplicate kernel", d.machine(m).Why), "%s is closed: %q", m, d.machine(m).Why)
			}
			d.ok(d.open("win-1") && d.has("J"), "win-1 stays open, J stays")
		}),
		seq("Identity: the same container service counts as the same machine", func() setup { return office().real() }, func(d *desk) {
			total := Level{CPU: th(50), Mem: gb(34)}
			d.apply(Report{Machine: "linux-1", Readings: []Reading{{Machine: "linux-1", Boot: "boot-linux-1", Docker: "D", Total: total}}})
			r := d.apply(Report{Machine: "controller", Readings: []Reading{{Machine: "controller", Boot: "boot-controller", Docker: "D", Total: total}}})
			d.code(r, CodeInvalid, "the report")
			d.ok(!d.open("linux-1") && !d.open("controller"), "both are closed")
		}),
		seq("Door: more than 16 to look at means waiting", wide, func(d *desk) {
			for i := range 16 {
				d.run("j"+strconv.Itoa(i), 1, 1, ask{})
			}
			d.sub("p", 1, 14.5, ask{})
			d.sub("k", 1, 0.5, ask{})
			d.granted("k", 0, "") // beside p there is room for 15 of the 16, and for k
			d.sub("k2", 1, 0.5, ask{})
			d.waits("k2")
			d.why("k2", "more than 16")
		}),
		seq("Door: after the room has shrunk, the smaller room of now counts too", func() setup {
			c := one(10, 12)
			return c
		}, func(d *desk) {
			d.run("J1", small, 4, ask{})
			d.run("J2", small, 4, ask{})
			d.room("m", func(l *Level) { l.Mem = gb(10) })
			d.at(1)
			d.sub("p", small, 6, ask{})
			d.at(2)
			d.sub("k", small, 2, ask{})
			d.waits("k")
			d.why("k", "would delay p")
			d.at(3)
			d.finish("J1")
			d.granted("p", 3, "")
		}),
		seq("Door: a head that outside load keeps out has none, however many jobs run", func() setup {
			c := wide()
			c.sites["m"].room.Mem = gb(20)
			return c
		}, func(d *desk) {
			for i := range 17 {
				d.run("j"+strconv.Itoa(i), 1, 1, ask{})
			}
			d.sub("p", 1, 21, ask{})
			d.why("p", "outside load")
			d.sub("k", 1, 1, ask{})
			d.granted("k", 0, "")
		}),
		seq("Important: one waiting ticket for each project, parked ones too", box, func(d *desk) {
			d.run("J", 1, 30, ask{})
			urgent := func(p string) ask { return ask{important: true, project: p} }
			d.sub("a", 1, 10, urgent("demo"))
			r := d.sub("b", 1, 10, urgent("demo"))
			d.code(r, CodeInvalid, "a second one")
			d.ok(regexpMatch(d.tasks["a"].id, r.Reason), "it names the first: %q", r.Reason)
			d.code(d.sub("c", 1, 10, urgent("shop")), CodeOK, "another project")
			d.leave("a")
			d.at(2 * minute)
			d.ok(d.job("a").Phase == PhaseParked, "parked")
			d.code(d.sub("b", 1, 10, urgent("demo")), CodeInvalid, "with a parked one")
			d.back("a")
			d.finish("J")
			d.at(2*minute + 1)
			d.ok(d.has("a"), "a runs")
			d.code(d.sub("b", 1, 10, urgent("demo")), CodeOK, "with a running one")
			bare := d.submit("x", 1, 1, urgent("maps"))
			bare.Reason = " "
			d.code(d.apply(bare), CodeInvalid, "without a reason")
		}),
		seq("Runner: the one that keeps the larger share free, the first one when equal", func() setup {
			a, as := box2("a", 20, 20)
			b, bs := box2("b", 40, 40)
			c, cs := box2("c", 40, 40)
			return setup{cfg: Config{Machines: []MachineConfig{a, b, c}, Runners: []RunnerConfig{linuxRunner("ra", "a"), linuxRunner("rb", "b"), linuxRunner("rc", "c")},
				Times: minutes()}, sites: map[string]*site{"a": as, "b": bs, "c": cs}}
		}, func(d *desk) {
			d.sub("j1", 10, 2, ask{})
			d.granted("j1", 0, "rb")
			d.why("j1", "ra, rb and rc fit; rb keeps as much free as rc and comes first")
			d.sub("j2", 2, 2, ask{})
			d.granted("j2", 0, "rc")
			d.why("j2", "rc keeps the largest share free")
			d.sub("j3", 2, 10, ask{runner: "ra"})
			d.why("j3", "^ra fits$")
		}),
		seq("Requests: a ticket, a seat and an ended job each answer in their own way", box, func(d *desk) {
			d.run("J", 1, 30, ask{})
			d.sub("k", 1, 10, ask{})
			d.code(d.release("k"), CodeInvalid, "release of a ticket")
			d.code(d.cancel("J"), CodeInvalid, "cancel of a seat")
			d.code(d.hold("k", ""), CodeInvalid, "a command in a ticket")
			d.code(d.cancel("k"), CodeOK, "cancel")
			d.ended("k", CauseCancelled, 0)
			d.code(d.cancel("k"), CodeGone, "cancel again")
			d.code(d.back("k"), CodeGone, "waiting for it")
			d.code(d.apply(Drop{ID: d.tasks["J"].id}), CodeOK, "drop of a held seat")
			d.ended("J", CauseDropped, 0)
			d.code(d.done("J", ""), CodeGone, "the end of its command")
			d.code(d.apply(Release{ID: "j9999"}), CodeGone, "release of nothing")
			d.at(5 * minute) // the machine rests after the drop
			d.run("q", 1, 10, ask{})
			d.finish("q")
			d.ok(!d.has("q"), "closing")
			d.code(d.back("q"), CodeGone, "waiting for a closing seat")
		}),
		seq("Requests: what is wrong is refused before anything is queued", box, func(d *desk) {
			for what, change := range map[string]func(*Submit){
				"no project":         func(s *Submit) { s.Project = "" },
				"project with space": func(s *Submit) { s.Project = "a b" },
				"no name":            func(s *Submit) { s.Name = "" },
				"name with space":    func(s *Submit) { s.Name = "a b" },
				"no CPU":             func(s *Submit) { s.CPU = 0 },
				"negative memory":    func(s *Submit) { s.Mem = -1 },
				"no waiting command": func(s *Submit) { s.Who = "" },
				"no place":           func(s *Submit) { s.From = "" },
			} {
				ev := d.submit("x", 1, 1, ask{})
				change(&ev)
				d.code(d.apply(ev), CodeInvalid, what)
			}
			d.ok(len(d.s.Jobs()) == 0, "no job")
			d.code(d.apply(Pause{Machine: "nowhere", Paused: true}), CodeInvalid, "a machine that is not there")
			d.code(d.apply(nil), CodeInvalid, "no event")
		}),
		seq("Requests: project, name, description and reason, on both sides of each limit", box, func(d *desk) {
			set := map[string]func(*Submit, string){
				"project":     func(s *Submit, v string) { s.Project = v },
				"name":        func(s *Submit, v string) { s.Name = v },
				"description": func(s *Submit, v string) { s.Description = v },
				"reason":      func(s *Submit, v string) { s.Reason = v },
			}
			try := func(field, value string) (Submit, Result) {
				ev := d.submit("x", 1, 1, ask{important: true})
				set[field](&ev, value)
				_, r := d.s.Apply(d.clock(), ev)
				return ev, r
			}
			good := func(field string, values ...string) {
				for _, v := range values {
					ev, r := try(field, v)
					d.code(r, CodeOK, field+" "+strconv.Quote(v))
					j := r.Job
					d.ok(j.Project == ev.Project && j.Name == ev.Name && j.Description == strings.TrimSpace(ev.Description) && j.Reason == strings.TrimSpace(ev.Reason),
						"%s %q is kept: %+v", field, v, j)
				}
			}
			bad := func(field, pattern string, values ...string) {
				for _, v := range values {
					_, r := try(field, v)
					d.code(r, CodeInvalid, field+" "+strconv.Quote(v))
					d.ok(regexpMatch(pattern, r.Reason), "%s %q: %q matches %q", field, v, r.Reason, pattern)
				}
			}
			long := func(n int) string { return strings.Repeat("a", n) }
			good("project", "a", "a1", "a-1", "a--b", long(16))
			bad("project", "^the project must be 1 to 16 ", "", long(17), "1a", "-a", "a-", "-", "A", "aB", "a_b", "a.b", "a b", " a", "a\n", "\u00e9", "a\xff")
			good("name", "a", "1", "1a", "a-", "a.b_c-d", "v1.2", long(24))
			bad("name", "^the name must be 1 to 24 ", "", long(25), ".a", "_a", "-a", "A", "aB", "a b", "a ", "a/b", "a\n", "\u00e9", "a\xff")
			for _, field := range []string{"description", "reason"} {
				good(field, "x", "Ki\u1ec3m b\u1ea3n v2, nh\u00e1nh \u00abmain\u00bb: 100% $HOME", long(200), strings.Repeat("\u1ec7", 200), " \t"+strings.Repeat("\u1ec7", 200)+" \r\n", "\u65e5\u672c\u8a9e", "\U0001f680", "\ufffd")
				bad(field, "^the "+field+" has 201 characters.* 200", long(201), strings.Repeat("\u1ec7", 201))
				bad(field, "^the "+field+" .*one line .*U\\+", "a\nb", "a\rb", "a\tb", "a\x1b[31mb", "a\x00b", "a\x7fb", "a\u0085b", "a\u2028b", "a\u2029b", "a\u202eb", "a\u2066b", "a\u200bb", "\ufeffa", "a\u200f")
				bad(field, "^the "+field+" .*UTF-8", "a\xffb", "\xff", "a\xe1\xbb")
			}
			bad("description", "^the job needs a description.* 200", "", " ", " \t\n\u00a0\u2028")
			bad("reason", "^an important job needs a reason", "", " ", " \t\n\u00a0\u2028")
			ev := d.submit("x", 1, 1, ask{})
			ev.Reason = "not\nimportant"
			r := d.apply(ev)
			d.code(r, CodeOK, "a reason of a job that is not important")
			d.ok(r.Job.Reason == "", "it is not kept: %q", r.Job.Reason)
		}),
		seq("Requests: one count gives the IDs of all projects, and none comes twice", box, func(d *desk) {
			next := func(project, id string) {
				r := d.apply(d.submit("x", 1, 1, ask{project: project}))
				d.ok(r.Job.ID == id && r.Job.Project == project, "%s: %q, not %s", project, r.Job.ID, id)
			}
			next("demo", "j1")
			next("shop", "j2")
			next("demo", "j3")
			d.code(d.apply(Submit{}), CodeInvalid, "one that is refused does not count")
			d.apply(Drop{ID: "j3"})
			next("shop", "j4")
			d.restart()
			for i := 5; i <= 11; i++ {
				next("maps", "j"+strconv.Itoa(i))
			}
		}),
		seq("Requests: an absurd amount is refused also while the machine is not known", func() setup {
			c := box()
			c.sites["m"].unread = true
			return c
		}, func(d *desk) {
			for what, a := range map[string]Amount{"memory": {Thread, math.MaxInt64 - 5}, "memory, not so much": {Thread, 1<<50 + 1}, "threads": {math.MaxInt64 - 5, GiB}, "threads, not so many": {1<<30 + 1, GiB}} {
				ev := d.submit("x", 1, 1, ask{})
				ev.CPU, ev.Mem = a.CPU, a.Mem
				r := d.apply(ev)
				d.code(r, CodeInvalid, what)
				d.ok(regexpMatch("more than any machine has", r.Reason), "%q", r.Reason)
			}
			ev := d.submit("x", 1, 1, ask{})
			ev.CPU, ev.Mem = 1<<30, 1<<50
			d.code(d.apply(ev), CodeOK, "the largest one")
		}),
		seq("Long run: the 4 hours start with the work, not with the seat", func() setup {
			c := one(10, 10)
			return c
		}, func(d *desk) {
			d.run("S", small, 4, ask{seatOnly: true})
			d.at(10)
			d.work("S", true)
			d.sub("P", small, 8, ask{})
			d.sub("K", small, 3, ask{})
			d.at(249)
			d.waits("K")
			d.at(250)
			d.granted("K", 250, "")
		}),
		seq("Report: one that makes no sense is refused as a whole", func() setup { return office().real() }, func(d *desk) {
			good := func(m string) Reading {
				return Reading{Machine: m, Boot: d.sites[m].boot, Total: d.sites[m].total}
			}
			before := d.s.Machines()
			for what, r := range map[string]Report{
				"an inner machine as the agent":     {Machine: "win-1/wsl", Readings: []Reading{good("win-1/wsl")}},
				"a machine of another agent":        {Machine: "linux-1", Readings: []Reading{good("linux-1"), good("win-1/wsl")}},
				"a machine twice":                   {Machine: "linux-1", Readings: []Reading{good("linux-1"), good("linux-1")}},
				"read and not running":              {Machine: "win-1", Readings: []Reading{good("win-1"), good("win-1/wsl")}, NotRunning: []string{"win-1/wsl"}},
				"the outermost machine not running": {Machine: "win-1", NotRunning: []string{"win-1"}},
				"no identity":                       {Machine: "linux-1", Readings: []Reading{{Machine: "linux-1", Total: d.sites["linux-1"].total}}},
				"no size":                           {Machine: "linux-1", Readings: []Reading{{Machine: "linux-1", Boot: "boot-linux-1"}}},
				"no commit limit":                   {Machine: "win-1", Readings: []Reading{{Machine: "win-1", Boot: "boot-win-1", Total: Level{CPU: th(8), Mem: gb(8)}}}},
				"more threads than any machine has": {Machine: "linux-1", Readings: []Reading{{Machine: "linux-1", Boot: "boot-linux-1", Total: Level{CPU: 1<<30 + 1, Mem: gb(34)}}}},
				"more memory than any machine has":  {Machine: "linux-1", Readings: []Reading{{Machine: "linux-1", Boot: "boot-linux-1", Total: Level{CPU: th(50), Mem: 1<<50 + 1}}}},
				"more commit than any machine has":  {Machine: "win-1", Readings: []Reading{{Machine: "win-1", Boot: "boot-win-1", Total: Level{CPU: th(8), Mem: gb(8), Commit: math.MaxInt64}}}},
				"a commit limit where none counts":  {Machine: "linux-1", Readings: []Reading{{Machine: "linux-1", Boot: "boot-linux-1", Total: Level{CPU: th(50), Mem: gb(34), Commit: 1}}}},
				"an absurd use of threads":          {Machine: "linux-1", Readings: []Reading{{Machine: "linux-1", Boot: "boot-linux-1", Total: d.sites["linux-1"].total, Used: Level{CPU: 1<<30 + 1}}}},
				"an absurd use of memory":           {Machine: "linux-1", Readings: []Reading{{Machine: "linux-1", Boot: "boot-linux-1", Total: d.sites["linux-1"].total, Used: Level{Mem: math.MaxInt64}}}},
				"an absurd use of commit":           {Machine: "linux-1", Readings: []Reading{{Machine: "linux-1", Boot: "boot-linux-1", Total: d.sites["linux-1"].total, Used: Level{Commit: 1<<50 + 1}}}},
				"a job with an absurd use":          {Machine: "linux-1", Readings: []Reading{good("linux-1")}, Jobs: []JobReading{{ID: "x", Use: Amount{Mem: 1<<50 + 1}}}},
				"a job with too many threads":       {Machine: "linux-1", Readings: []Reading{good("linux-1")}, Jobs: []JobReading{{ID: "x", Use: Amount{CPU: 1<<30 + 1}}}},
				"negative use":                      {Machine: "linux-1", Readings: []Reading{good("linux-1")}, Jobs: []JobReading{{ID: "x", Use: Amount{CPU: -1}}}},
			} {
				d.code(d.apply(r), CodeInvalid, what)
			}
			d.ok(slices.Equal(before, d.s.Machines()), "nothing has changed")
			most := Level{CPU: 1 << 30, Mem: 1 << 50, Commit: 1 << 50}
			d.code(d.apply(Report{Machine: "win-1", Readings: []Reading{{Machine: "win-1", Boot: "boot-win-1", Total: most, Used: most}}, Jobs: []JobReading{{ID: "x", Use: Amount{1 << 30, 1 << 50}}}}), CodeOK, "the largest one")
		}),
	}
}

func box2(name string, cpu, mem float64) (MachineConfig, *site) {
	return box(name, [2]float64{cpu, mem}, [2]float64{cpu, mem})
}
