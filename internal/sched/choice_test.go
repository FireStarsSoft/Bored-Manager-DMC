package sched

import (
	"cmp"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// choice is what a runner means for a ticket.
func (d *desk) choice(name, runner string) Choice {
	for _, c := range d.s.Choices(d.tasks[name].id) {
		if c.Runner == runner {
			return c
		}
	}
	d.ok(false, "%s has a choice for %s: %+v", name, runner, d.s.Choices(d.tasks[name].id))
	return Choice{}
}

// after compares the sets of jobs that must end, written as "a b | c". Empty: there is none.
func (d *desk) after(name, runner, want string) {
	var sets []string
	for _, s := range d.choice(name, runner).After {
		sets = append(sets, strings.Join(s, " "))
	}
	got := d.named(strings.Join(sets, " | "))
	d.ok(got == want, "%s on %s waits for %q, expected %q", name, runner, got, want)
}

// blocked compares what is in the way. Need, Free and Ends count only where want has them. Every one has its sentence.
func (d *desk) blocked(name, runner string, want ...Block) {
	got := d.choice(name, runner).Blocks
	d.ok(len(got) == len(want), "%s on %s has %d things in its way: %+v", name, runner, len(want), got)
	for i := range min(len(got), len(want)) {
		d.same(got[i], want[i])
	}
}

func (d *desk) same(got, want Block) {
	d.ok(got.Why != "", "%s has a sentence", got.Kind)
	got.Why, got.Job, got.Left = "", d.named(got.Job), strings.Fields(d.named(strings.Join(got.Left, " ")))
	d.ok(fmt.Sprintf("%+v", got) == fmt.Sprintf("%+v", want), "it is %+v, expected %+v", got, want)
}

// scene is an office with four runners. Room is what the load outside leaves.
func scene() setup {
	c := setup{cfg: Config{Times: minutes()}, sites: map[string]*site{}}
	add := func(name, parent string, total, reserve, outside Level, r RunnerConfig) {
		c.cfg.Machines = append(c.cfg.Machines, MachineConfig{Name: name, Parent: parent, Reserve: reserve, CountCommit: total.Commit > 0})
		c.sites[name] = &site{total: total, room: total.minus(reserve).minus(outside), boot: "boot-" + name}
		r.Machine = name
		c.cfg.Runners = append(c.cfg.Runners, r)
	}
	add("linux-1", "", Level{th(64), gb(64), 0}, Level{th(2), gb(2), 0}, Level{th(11), gb(33.5), 0},
		RunnerConfig{Name: "linux-1", SSH: "linux-1", Labels: []string{"linux", "x64", "docker", "kvm"}})
	add("win-1", "", Level{th(24), gb(96), gb(112)}, Level{th(2), gb(10), gb(10)}, Level{th(5.2), gb(51), gb(82)},
		RunnerConfig{Name: "win-1", Labels: []string{"windows", "x64"}})
	add("win-1/wsl", "win-1", Level{th(24), gb(48), 0}, Level{th(2), gb(2), 0}, Level{th(2.1), gb(11.5), 0},
		RunnerConfig{Name: "wsl", Labels: []string{"linux", "x64", "docker", "wsl"}})
	add("lab-1", "", Level{th(8), gb(16), 0}, Level{th(2), gb(2), 0}, Level{th(0.7), gb(2.3), 0},
		RunnerConfig{Name: "lab-1", SSH: "lab-1", Labels: []string{"linux", "x64", "docker", "lab"}, Exclusive: "lab"})
	return c
}

// choiceSequences are about what Choices says, and about the data beside the sentences.
func choiceSequences() []sequence {
	important := ask{important: true}
	on := func(runner string) ask { return ask{runner: runner} }
	wide := func(cpu, mem float64) func() setup { return func() setup { return one(cpu, mem) } }
	const small = 0.1
	hours := int((4 * time.Hour).Minutes())

	return []sequence{
		seq("Choices: an office with a few jobs", scene, func(d *desk) {
			d.sub("j138", 8, 30, ask{})
			d.at(1)
			d.leave("j138")
			d.at(10)
			d.run("j140", 8, 12, on("win-1"))
			d.at(17)
			d.run("j141", 2, 2, on("wsl"))
			d.at(27)
			d.run("j142", 16, 12, on("linux-1"))
			d.at(32)
			d.sub("j143", 8, 24, important)
			d.at(35)
			d.sub("j144", 4, 8, ask{})
			d.at(41)
			d.blocked("j143", "linux-1", Block{Kind: BlockFull, Machine: "linux-1", Resource: "memory", Need: gb(24), Free: gb(16.5)})
			d.blocked("j143", "wsl", Block{Kind: BlockOutside, Machine: "win-1", Resource: "commit", Need: gb(24), Free: gb(20)})
			d.after("j143", "linux-1", "j142")
			d.after("j143", "wsl", "")
			d.blocked("j144", "linux-1", Block{Kind: BlockDelays, Machine: "linux-1", Job: "j143"})
			d.blocked("j144", "wsl", Block{Kind: BlockFull, Machine: "win-1", Resource: "commit", Need: gb(8), Free: gb(6)})
			d.after("j144", "linux-1", "j143")
			d.after("j144", "wsl", "j140 | j141")
			d.blocked("j144", "win-1", Block{Kind: BlockLabel, Machine: "win-1", Resource: "linux"})
			d.blocked("j144", "lab-1", Block{Kind: BlockExclusive, Machine: "lab-1", Resource: "lab"})
			d.ok(d.choice("j144", "lab-1").Never && !d.choice("j144", "wsl").Never, "only what can never be is never")
			d.blocked("j138", "linux-1")
			d.after("j138", "linux-1", "")
			d.ok(d.choice("j138", "win-1").Never, "also for a parked ticket")
			d.ok(d.job("j138").Expires == d.job("j138").Arrived.Add(3*time.Minute+24*time.Hour), "parked two minutes after its command left, for a day: %v", d.job("j138").Expires)
			var order []string
			for _, c := range d.s.Choices(d.tasks["j144"].id) {
				order = append(order, c.Runner+" on "+c.Machine)
			}
			d.ok(strings.Join(order, ", ") == "linux-1 on linux-1, win-1 on win-1, wsl on win-1/wsl, lab-1 on lab-1", "in the order of the runners: %q", order)
		}),
		seq("Choices: a busy office", scene, func(d *desk) {
			for _, j := range []struct {
				at       int
				name     string
				cpu, mem float64
				a        ask
				waits    bool
			}{
				{0, "j150", 16, 12, on("linux-1"), false}, {8, "j151", 4, 8, on("linux-1"), false}, {15, "j152", 4, 4, on("linux-1"), false}, {20, "j153", 2, 2, on("linux-1"), false},
				{22, "j154", 8, 24, ask{}, true}, {30, "j155", 2, 2, on("wsl"), false}, {36, "j156", 8, 12, on("win-1"), false}, {39, "j157", 2, 4, on("wsl"), false},
				{45, "j158", 1, 1, on("wsl"), false}, {50, "j159", 1, 1, on("wsl"), false}, {54, "j160", 4, 8, ask{}, true}, {68, "j161", 8, 12, important, true},
			} {
				d.at(j.at)
				if d.sub(j.name, j.cpu, j.mem, j.a); j.waits {
					d.waits(j.name)
				} else {
					d.ok(d.has(j.name), "%s runs (%s)", j.name, d.reason(j.name))
				}
			}
			d.at(80)
			d.after("j161", "linux-1", "j150 | j151 j152 | j151 j153")
			d.after("j161", "wsl", "j156")
			d.after("j154", "linux-1", "j150 j151 j152 j161 | j150 j151 j153 j161")
			d.after("j154", "wsl", "")
			d.after("j160", "wsl", "j156 j161")
		}),

		// What After counts.
		seq("After: a ticket ahead that cannot get in takes no place", wide(20, 20), func(d *desk) {
			d.run("J", small, 10, ask{})
			d.aged("J", 5*time.Hour)
			d.run("K", small, 8, ask{})
			d.sub("q", small, 15, ask{}) // waits for J, and nobody waits for the end of J
			d.sub("k", small, 9, ask{})
			d.after("k", "r-m", "K | J q") // without J there is a place for q
			d.after("q", "r-m", "J K")
		}),
		seq("After: a set that ends one by one can let a ticket from behind in, while a job that has run for hours is in it", wide(20, 20), func(d *desk) {
			d.run("J", small, 10, ask{})
			d.aged("J", 5*time.Hour)
			d.run("K", small, 8, ask{})
			d.sub("k", small, 15, ask{})
			d.sub("q", small, 8, ask{})
			d.after("k", "r-m", "J K")
			d.finish("K")
			d.ok(d.has("q"), "nobody keeps a place free behind J: %q", d.reason("q"))
			d.finish("J")
			d.waits("k")
			d.after("k", "r-m", "q")
		}),
		seq("After: one that has waited for days does, also behind such a job", wide(20, 20), func(d *desk) {
			d.run("J", small, 10, ask{})
			d.aged("J", 5*time.Hour)
			d.run("K", small, 8, ask{})
			d.sub("q", small, 15, ask{})
			d.aged("q", 73*time.Hour)
			d.sub("k", small, 9, ask{})
			d.after("k", "r-m", "J q | K q")
		}),
		seq("After: a ticket ahead that nobody waits for keeps its door, and those ahead of it count there", wide(20, 20), func(d *desk) {
			d.run("J", small, 10, ask{})
			d.aged("J", time.Duration(hours+1)*time.Minute)
			d.run("K", small, 8, ask{})
			d.sub("p", small, 4, ask{})
			d.sub("q", small, 15, important)
			d.aged("p", 72*time.Hour+time.Minute)
			d.aged("q", 71*time.Hour+30*time.Minute) // an hour ahead: still before p, and not yet as patient
			d.sub("k", small, 3, ask{})
			d.after("k", "r-m", "K | J q")
			d.leave("p")
			d.after("k", "r-m", "J q | K q | K p")
			d.finish("K")
			d.waits("k")
			d.why("k", "^r-m: it would delay p: with only q left")
		}),
		seq("After: so does one that does not fit inside its own machine, or whose machine is closed", func() setup {
			return nested([3]float64{40, 40, 40}, [3]float64{40, 40, 40}, [2]float64{40, 20}, [2]float64{40, 20})
		}, func(d *desk) {
			behind := func(inner, more, ahead, p, k float64) {
				d.run("L", small, 10, on("win"))
				d.aged("L", 5*time.Hour)
				if inner > 0 {
					d.run("J", small, inner, on("wsl"))
				}
				d.run("X", small, more, on("win"))
				d.sub("q", small, ahead, ask{runner: "win", important: true})
				d.sub("p", small, p, on("wsl"))
				d.aged("p", 72*time.Hour+time.Minute)
				d.aged("q", 71*time.Hour+30*time.Minute)
				d.sub("k", small, k, on("win"))
				d.waits("q", "p", "k")
			}
			behind(18, 7, 35, 5, 1)
			d.after("k", "win", "J | p | L q")
			for _, n := range []string{"k", "p", "q"} {
				d.cancel(n)
			}
			for _, n := range []string{"L", "J", "X"} {
				d.finish(n)
			}
			d.at(1)
			d.pause("win-1/wsl", true)
			behind(0, 20, 31, 8, 3)
			d.after("k", "win", "p | L q | X q")
			d.finish("X")
			d.why("k", "it would delay p")
		}),
		seq("After: a ticket ahead that takes all it can get is one of those that must end", wide(20, 20), func(d *desk) {
			d.run("J", small, 18, ask{})
			d.sub("q", small, 5, ask{memMax: true})
			d.sub("k", small, 3, ask{})
			d.after("k", "r-m", "J q")
			d.finish("J")
			d.waits("k")
		}),
		seq("After: parked tickets and those whose machine stays closed do not count", func() setup {
			return nested([3]float64{40, 40, 40}, [3]float64{40, 40, 40}, [2]float64{40, 40}, [2]float64{40, 40})
		}, func(d *desk) {
			d.run("J", small, 30, on("win"))
			d.sub("gone", small, 35, on("win"))
			d.leave("gone")
			d.sub("in", small, 35, on("wsl"))
			d.sub("k", small, 20, on("win"))
			d.after("k", "win", "J gone in")
			d.inner(false)
			d.at(40)
			d.after("k", "win", "J")
			d.after("in", "wsl", "")
			d.blocked("in", "wsl", Block{Kind: BlockOff, Machine: "win-1/wsl"})
		}),
		seq("After: with more than 16 to look at there is one set, without those that are not needed", wide(40, 40), func(d *desk) {
			for i := range 18 {
				d.run(fmt.Sprintf("j%02d", i), 1, 2, ask{})
			}
			d.sub("k", 1, 8, ask{})
			d.after("k", "r-m", "j00 j01")
			d.sub("all", 1, 40, ask{})
			c := d.choice("all", "r-m")
			d.ok(len(c.After) == 1 && len(c.After[0]) == 19, "all of them: %v", c.After)
			d.sub("s", 1, 1, ask{})
			d.blocked("s", "r-m", Block{Kind: BlockCrowd, Machine: "m", Job: "k"})
		}),
		seq("After: at most three sets, and none that holds a smaller one", wide(40, 40), func(d *desk) {
			d.run("big", 1, 20, ask{})
			for _, n := range []string{"a", "b", "c", "e"} {
				d.run(n, 1, 5, ask{})
			}
			d.sub("k", 1, 10, ask{})
			d.after("k", "r-m", "big | a b | a c")
		}),
		seq("After: five jobs that must all end", wide(40, 40), func(d *desk) {
			for _, n := range []string{"a", "b", "c", "e", "f"} {
				d.run(n, 1, 7, ask{})
			}
			d.run("tiny", 1, 1, ask{})
			d.sub("k", 1, 39, ask{})
			d.after("k", "r-m", "a b c e f")
		}),
		seq("After: without a command nothing that ends brings the seat", wide(20, 20), func(d *desk) {
			d.run("J", 1, 18, ask{})
			d.sub("k", 1, 5, ask{})
			d.after("k", "r-m", "J")
			d.leave("k")
			d.after("k", "r-m", "")
			d.blocked("k", "r-m", Block{Kind: BlockFull, Machine: "m", Resource: "memory", Need: gb(5), Free: gb(2)})
			d.why("k", "^no command waits for it$")
		}),

		// The data beside the sentences.
		seq("Blocks: which jobs are left when the ticket ahead fits", wide(20, 20), func(d *desk) {
			d.run("J", 1, 10, ask{})
			d.run("K", 1, 5, ask{})
			d.sub("p", 1, 8, ask{})
			d.sub("k", 1, 4, ask{})
			d.blocked("k", "r-m", Block{Kind: BlockDelays, Machine: "m", Job: "p", Left: []string{"J"}})
			d.sub("two", 25, 1, on("r-m"))
			d.at(1)
			d.sites["m"].room = Level{CPU: th(0.5), Mem: gb(3)}
			d.at(2)
			d.blocked("k", "r-m", Block{Kind: BlockOutside, Machine: "m", Resource: "threads", Need: th(1), Free: th(0.5)},
				Block{Kind: BlockOutside, Machine: "m", Resource: "memory", Need: gb(4), Free: gb(3)})
		}),
		seq("Blocks: why a runner can never take a request", func() setup { return office("shop") }, func(d *desk) {
			never := func(cpu, mem float64, a ask, want map[string]Block) {
				r := d.sub("x", cpu, mem, a)
				d.code(r, CodeImpossible, "x")
				d.ok(len(r.Choices) == len(want), "%d runners: %+v", len(want), r.Choices)
				var whys []string
				for _, c := range r.Choices {
					d.ok(c.Never && len(c.Blocks) == 1 && c.After == nil && c.Machine != "", "%+v", c)
					d.same(c.Blocks[0], want[c.Runner])
					whys = append(whys, c.Runner+": "+c.Blocks[0].Why)
				}
				if want != nil {
					d.ok(r.Reason == "no runner could ever take it. "+strings.Join(whys, "; "), "the same as a sentence: %q", r.Reason)
				}
			}
			never(small, 50, ask{need: []string{"lab"}, project: "demo"}, map[string]Block{
				"linux": {Kind: BlockLabel, Machine: "linux-1", Resource: "lab"}, "win": {Kind: BlockLabel, Machine: "win-1", Resource: "lab"},
				"wsl": {Kind: BlockLabel, Machine: "win-1/wsl", Resource: "lab"}, "lab": {Kind: BlockApproval, Machine: "controller"}})
			never(small, 60, ask{from: "linux-1"}, map[string]Block{
				"linux": {Kind: BlockSize, Machine: "linux-1", Resource: "memory", Need: gb(60), Free: gb(32)}, "win": {Kind: BlockLabel, Machine: "win-1", Resource: "linux"},
				"wsl": {Kind: BlockReach, Machine: "win-1/wsl"}, "lab": {Kind: BlockExclusive, Machine: "controller", Resource: "lab"}})
			never(23, 1, on("win"), map[string]Block{"win": {Kind: BlockSize, Machine: "win-1", Resource: "threads", Need: th(23), Free: th(22)}})
			d.sites["win-1"].total.Commit = gb(40)
			d.at(1)
			never(1, 40, on("win"), map[string]Block{"win": {Kind: BlockSize, Machine: "win-1", Resource: "commit", Need: gb(40), Free: gb(32)}})
			never(1, 1, on("nosuch"), nil)
			d.ok(d.sub("y", 1, 1, ask{}).Choices == nil, "a request that is taken in has no such answer")
		}),
		seq("Blocks: a runner that is gone comes first", scene, func(d *desk) {
			d.sub("k", 8, 30, ask{})
			d.reconfigure(func(c *Config) { c.Runners = c.Runners[1:] })
			c := d.s.Choices(d.tasks["k"].id)
			d.ok(len(c) == 4 && c[0].Runner == "linux-1" && c[0].Never && c[0].Machine == "", "%+v", c)
			d.blocked("k", "linux-1", Block{Kind: BlockGone})
			d.ok(d.s.Choices("j99") == nil, "no ticket, no choices")
		}),
		seq("Blocks: why a machine is closed, and since when", func() setup {
			c := office()
			c.cfg.Machines[0].MinDisk, c.cfg.Machines[0].MaxTempC = gb(10), 80
			c.sites["linux-1"].disk, c.sites["linux-1"].temp = gb(20), 50
			return c
		}, func(d *desk) {
			site := d.sites["linux-1"]
			closed := func(name string, since int, want Block) {
				m := d.machine(name)
				if m.Closed == nil {
					d.ok(false, "%s is closed", name)
					return
				}
				d.ok(m.Why == m.Closed.Why && !m.Open, "the same as a sentence: %q %q", m.Why, m.Closed.Why)
				d.ok(m.Since == epoch.Add(time.Duration(since)*time.Minute), "%s is closed since step %d: %v", name, since, m.Since.Sub(epoch))
				d.same(*m.Closed, want)
			}
			m := d.machine("linux-1")
			d.ok(m.Open && m.Closed == nil && m.Since.IsZero() && m.Read == d.clock() && m.Reserve == Level{CPU: th(2), Mem: gb(2)}, "open: %+v", m)
			d.at(1)
			site.disk = gb(5)
			d.at(2)
			closed("linux-1", 2, Block{Kind: BlockDisk, Machine: "linux-1"})
			site.temp = 85
			site.disk = gb(20)
			d.at(3)
			closed("linux-1", 2, Block{Kind: BlockHot, Machine: "linux-1"}) // without a break
			site.temp = 0
			d.at(4)
			closed("linux-1", 2, Block{Kind: BlockNoTemp, Machine: "linux-1"})
			site.temp = 50
			d.at(5)
			d.ok(d.machine("linux-1").Since.IsZero(), "open again")
			d.pause("win-1", true)
			closed("win-1/wsl", 5, Block{Kind: BlockPaused, Machine: "win-1"})
			until := d.clock().Add(10 * time.Minute)
			d.apply(Pause{Machine: "win-1", Paused: true, Until: until})
			closed("win-1", 5, Block{Kind: BlockPaused, Machine: "win-1", Ends: until})
			d.reboot("linux-1")
			closed("linux-1", 5, Block{Kind: BlockResting, Machine: "linux-1", Ends: d.clock().Add(5 * time.Minute)})
			read := d.clock()
			site.away = true
			d.at(8)
			closed("linux-1", 5, Block{Kind: BlockSilent, Machine: "linux-1"})
			d.ok(d.machine("linux-1").Read == read, "the last reading that was used: %v", d.machine("linux-1").Read.Sub(epoch))
			d.apply(Report{Machine: "controller", Troubles: []Trouble{{"controller", "100% full"}}})
			closed("controller", 8, Block{Kind: BlockTrouble, Machine: "controller"})
			d.at(20)
			d.sites["win-1/wsl"].boot = "boot-controller"
			d.at(21)
			closed("controller", 21, Block{Kind: BlockDuplicate, Machine: "controller"})
			closed("win-1/wsl", 21, Block{Kind: BlockDuplicate, Machine: "win-1/wsl"})
			d.restart()
			s, err := Restore(d.cfg, d.s.Snapshot())
			d.ok(err == nil, "%v", err)
			for _, m := range s.Machines() {
				d.ok(m.Closed != nil && m.Closed.Kind == BlockSilent && m.Since == s.Now() && m.Read.IsZero(), "before the first event: %+v", m)
			}
		}),

		seq("Blocks: an inner machine is silent with the one around it", func() setup { return office() }, func(d *desk) {
			silent := func(name, by string) {
				m := d.machine(name)
				d.ok(m.Closed != nil && m.Closed.Kind == BlockSilent && m.Closed.Machine == by && m.Why == "no contact with "+by, "%s is closed by %s: %+v", name, by, m.Closed)
			}
			d.at(1)
			d.ok(d.machine("win-1/wsl").Open, "open")
			d.sites["win-1/wsl"].unread = true
			d.at(4)
			silent("win-1/wsl", "win-1/wsl") // only that one
			d.ok(d.machine("win-1").Open, "the one around it is read")
			d.sites["win-1/wsl"].unread = false
			d.at(7)
			d.sites["win-1"].away = true
			d.at(10)
			silent("win-1", "win-1")
			silent("win-1/wsl", "win-1")
			d.apply(Report{Machine: "win-1", Troubles: []Trouble{{"win-1", "its counters cannot be read"}}})
			silent("win-1/wsl", "win-1/wsl") // its agent is there
		}),

		// The rest that jobs show.
		seq("Exit: only of the command whose end closes the seat", wide(20, 20), func(d *desk) {
			exit := func(name, who, step string, code int64) Result {
				return d.apply(Done{ID: d.tasks[name].id, Who: who, Step: step, Exit: &code})
			}
			is := func(name string, want int64) {
				j := d.job(name)
				d.ok(j.Exit != nil && *j.Exit == want, "%s ended with %d: %v", name, want, j.Exit)
			}
			d.run("a", 1, 1, ask{work: true})
			d.hold("a", "s")
			d.code(exit("a", "stranger", "", 1), CodeHeld, "the end of another command")
			d.ok(d.job("a").Exit == nil, "a command that was refused has no exit code here: %v", d.job("a").Exit)
			exit("a", "s", "s", 2)
			d.ok(d.job("a").Exit == nil, "nor has a step: %v", d.job("a").Exit)
			code := int64(0xC000013A)
			r := d.apply(Done{ID: d.tasks["a"].id, Who: "a", Exit: &code})
			code = 3
			d.ok(r.Job.Phase == PhaseClosing, "work is left: %s", r.Job.Phase)
			is("a", 0xC000013A)
			*d.job("a").Exit = 4
			is("a", 0xC000013A) // the state shares it with nobody
			exit("a", "a", "", 5)
			is("a", 0xC000013A)
			d.restart()
			is("a", 0xC000013A)
			d.work("a", false)
			d.ended("a", CauseReleased, 0)
			is("a", 0xC000013A)
			d.restart()
			is("a", 0xC000013A)
			*d.job("a").Exit = 4
			is("a", 0xC000013A)

			d.at(10)
			d.run("b", 1, 1, ask{work: true})
			d.cut("b", "")
			d.at(12)
			d.release("b")
			exit("b", "b", "", 6)
			d.ok(d.job("b").Phase == PhaseClosing && d.job("b").Exit == nil, "the seat was given back before: %+v", d.job("b"))
			d.run("c", 1, 1, ask{})
			d.done("c", "")
			d.at(13)
			d.ok(d.job("c").Phase == PhaseEnded && d.job("c").Exit == nil, "not known: %+v", d.job("c"))
			d.run("e", 1, 1, ask{work: true})
			exit("e", "e", "", 0)
			d.apply(Drop{ID: d.tasks["e"].id})
			is("e", 0)
		}),
		seq("Lost: the machine that restarted, also when it is the one around", desktop, func(d *desk) {
			d.run("a", 1, 1, on("wsl"))
			d.run("b", 1, 1, on("wsl"))
			d.run("c", 1, 1, on("win"))
			d.finish("b")
			d.inner(false)
			d.inner(false)
			with := func(name, want string, cause Cause) {
				d.ok(d.job(name).LostWith == want && d.job(name).Cause == cause, "%s ended as %s with %q", name, d.job(name).Cause, d.job(name).LostWith)
			}
			with("a", "win-1/wsl", CauseLost)
			d.inner(true)
			d.at(10)
			d.run("e", 1, 1, on("wsl"))
			d.reboot("win-1")
			with("b", "", CauseReleased)
			with("c", "win-1", CauseLost)
			with("e", "win-1", CauseLost)
			d.restart()
			with("e", "win-1", CauseLost)
			d.ok(d.job("e").Machine == "win-1/wsl", "its own machine: %q", d.job("e").Machine)
			r := d.apply(Release{ID: d.tasks["e"].id})
			d.ok(r.Code == CodeLost && d.named(r.Reason) == "e was lost: win-1 restarted or stopped", "%q", r.Reason)
		}),
		seq("Jobs show what they need, their last sign and the heat", func() setup {
			c := one(20, 20)
			c.cfg.Machines[0].MaxTempC, c.sites["m"].temp = 80, 50
			return c
		}, func(d *desk) {
			start := d.clock()
			d.run("a", 1, 15, ask{runner: "r-m"})
			d.sub("b", 1, 10, ask{need: []string{"kvm"}})
			d.ok(d.job("a").Only == "r-m" && d.job("a").Need == nil && d.job("b").Only == "", "%+v", d.job("a"))
			d.ok(slices.Equal(d.job("b").Need, []string{"kvm", "linux"}), "%q", d.job("b").Need)
			d.job("b").Need[0] = "changed"
			d.ok(d.job("b").Need[0] == "kvm", "the state shares it with nobody")
			d.at(3)
			d.ok(d.job("a").Sign == start.Add(3*time.Minute) && d.job("b").Sign == d.clock(), "%v %v", d.job("a").Sign, d.job("b").Sign)
			d.cut("a", "")
			d.tasks["b"].waits = false
			d.at(4)
			d.ok(d.job("a").Sign == start.Add(3*time.Minute) && d.job("b").Sign == start.Add(3*time.Minute), "the last one: %v %v", d.job("a").Sign, d.job("b").Sign)
			d.apply(Wait{ID: d.tasks["b"].id, Who: "watcher", From: "m"})
			d.ok(d.job("b").Sign == d.clock(), "the newest of all that wait: %v", d.job("b").Sign)
			d.at(6)
			d.ok(d.job("a").Sign.IsZero() && d.job("b").Sign.IsZero(), "nobody is there: %v %v", d.job("a").Sign, d.job("b").Sign)
			d.ok(d.job("b").Expires == d.clock().Add(24*time.Hour), "parked now: %v", d.job("b").Expires)
			d.sites["m"].temp = 89
			d.at(7)
			d.ok(!d.job("a").Overheated && !d.job("b").Overheated, "hot, but not that hot")
			d.sites["m"].temp = 90
			d.at(8)
			d.ok(d.job("a").Overheated && !d.job("b").Overheated && strings.HasPrefix(cmp.Or(d.job("a").Notices...), "overheated: "), "%+v", d.job("a"))
			d.sites["m"].away = true
			d.at(10)
			d.ok(!d.job("a").Overheated, "nobody knows now")
		}),
		seq("SkipTo: no number is given twice after an older state", wide(20, 20), func(d *desk) {
			d.run("a", 1, 1, ask{})
			old, whole := d.s, dump(d.s)
			d.s = old.SkipTo(41)
			d.ok(dump(old) == whole, "the old state stays")
			d.restart()
			d.sub("b", 1, 1, ask{})
			d.ok(d.job("b").ID == "j42", "%s", d.job("b").ID)
			d.s = d.s.SkipTo(7)
			d.sub("c", 1, 1, ask{})
			d.ok(d.job("c").ID == "j43", "it never goes back: %s", d.job("c").ID)
			d.s = d.s.SkipTo(math.MaxInt64)
			d.sub("e", 1, 1, ask{})
			d.ok(d.job("e").ID == "j44", "a spoiled ID does not count: %s", d.job("e").ID)
		}),
	}
}

// TestDamagedEnds: an exit code or a machine that a job was lost with where there can be none is refused.
func TestDamagedEnds(t *testing.T) {
	d := newDesk(one(20, 20))
	code := int64(1)
	d.run("a", 1, 1, ask{work: true})
	d.run("lost", 1, 1, ask{})
	d.reboot("m")
	d.at(10)
	d.run("b", 1, 1, ask{work: true})
	d.run("c", 1, 1, ask{work: true})
	d.sub("k", 1, 20, ask{})
	d.cancel("k")
	d.apply(Done{ID: d.tasks["b"].id, Who: "b", Exit: &code})
	d.run("e", 1, 1, ask{})
	d.apply(Done{ID: d.tasks["e"].id, Who: "e", Exit: &code})
	d.read()
	for _, f := range d.fails {
		t.Error(f)
	}
	seat := func(s *State, name string) *lease { return s.lease(d.tasks[name].id) }
	ended := func(s *State, name string) *finished {
		return s.finished[slices.IndexFunc(s.finished, func(f *finished) bool { return f.ID == d.tasks[name].id })]
	}
	for what, change := range map[string]func(*State){
		"":                                      func(*State) {},
		"the exit of a job that runs":           func(s *State) { seat(s, "c").Exit = &code },
		"the exit of a cancelled ticket":        func(s *State) { ended(s, "k").Exit = &code },
		"the exit of a ticket with a good end":  func(s *State) { ended(s, "k").Exit, ended(s, "k").Cause = &code, CauseReleased },
		"the exit of a seat that nobody closed": func(s *State) { ended(s, "e").Cause = CauseIdle },
		"lost with nothing":                     func(s *State) { ended(s, "lost").LostWith = "" },
		"released with a machine":               func(s *State) { ended(s, "e").LostWith = "m" },
	} {
		s, err := Restore(d.cfg, d.s.Snapshot()) // a copy to change
		if err != nil {
			t.Fatal(err)
		}
		change(s)
		if _, err = Restore(d.cfg, s.Snapshot()); (err == nil) != (what == "") {
			t.Errorf("%q: %v", what, err)
		}
	}
	for _, bad := range []string{`"1"`, `1.5`, `{}`, `99999999999999999999`} {
		b := strings.Replace(string(d.s.Snapshot()), `"Exit":1`, `"Exit":`+bad, 1)
		if _, err := Restore(d.cfg, []byte(b)); err == nil {
			t.Errorf("an exit code of %s was accepted", bad)
		}
	}
}

// crowded is a large office: 90 jobs with a seat and 24 tickets.
func crowded(t *testing.T) *desk {
	c := scene()
	for _, m := range c.cfg.Machines {
		s, more := c.sites[m.Name], Level{CPU: th(200), Mem: gb(400)}
		if strings.HasPrefix(m.Name, "win-1") {
			more.Mem = gb(600)
		}
		if m.CountCommit {
			more.Commit = gb(600)
		}
		s.total, s.room = s.total.plus(more), s.room.plus(more)
	}
	d := newDesk(c)
	for i := range 90 {
		d.run(fmt.Sprintf("s%d", i), 1, 8+float64(i%3), ask{runner: []string{"linux-1", "wsl", "win-1"}[i%3], project: "demo"})
	}
	for i := range 24 {
		d.sub(fmt.Sprintf("t%d", i), 1, 190+float64(i), ask{project: "demo"})
		d.waits(fmt.Sprintf("t%d", i))
	}
	for _, f := range d.fails {
		t.Fatal(f)
	}
	return d
}

// TestChoicesInTime: the limit is far above what it takes, and the best of some tries counts, because the PC does other work too.
func TestChoicesInTime(t *testing.T) {
	d := crowded(t)
	best := time.Hour
	for range 5 {
		start, sets := time.Now(), 0
		for i := range 24 {
			for _, c := range d.s.Choices(d.tasks[fmt.Sprintf("t%d", i)].id) {
				sets += len(c.After)
			}
		}
		best = min(best, time.Since(start))
		if sets == 0 {
			t.Fatal("nothing was found")
		}
	}
	t.Logf("%v for all 24 tickets", best)
	if best > 50*time.Millisecond {
		t.Errorf("it takes %v", best)
	}
}

// TestChoicesChangeNothing: others read the State while the next one is made from it. The race detector sees more here.
func TestChoicesChangeNothing(t *testing.T) {
	d := crowded(t)
	id := d.tasks["t20"].id
	whole, want := dump(d.s), d.s.Choices(id)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 5 {
				d.s.Apply(d.clock().Add(time.Second), Tick{})
				if got := d.s.Choices(id); !reflect.DeepEqual(got, want) {
					t.Errorf("it says %+v, and before %+v", got, want)
				}
				d.s.Machines()
			}
		})
	}
	wg.Wait()
	for i := range want { // what was given away is not part of the State
		for b := range want[i].Blocks {
			want[i].Blocks[b] = Block{}
		}
	}
	for _, m := range d.s.Machines() {
		if m.Closed != nil {
			*m.Closed = Block{}
		}
	}
	if dump(d.s) != whole {
		t.Error("the State has changed")
	}
}

// look compares what Choices says of one ticket with what Apply does.
func (w *world) look() {
	w.looks++
	s, _ := w.s.Apply(w.now, Tick{}) // the reason of a ticket is from before those behind it got their seats
	if len(s.tickets) == 0 {
		return
	}
	k := s.tickets[w.looks%len(s.tickets)]
	whole := dump(s)
	choices := s.Choices(k.ID)
	if dump(s) != whole {
		w.fail("Choices changed the state")
	}
	var whys []string
	for _, c := range choices {
		if len(c.Blocks) > 0 && (!c.Never || slices.Contains(k.Runners, c.Runner)) {
			whys = append(whys, c.Runner+": "+sentence(c.Blocks))
		}
		if closed := c.Never || s.shut(s.lay.runner(c.Runner).machine) != nil; c.After != nil && (closed || k.Parked || len(k.waiters) == 0) {
			w.fail("%s waits on %s for %v, and the end of no job helps", k.ID, c.Runner, c.After)
		}
		if len(c.After) > maxSets {
			w.fail("%s has %d sets", k.ID, len(c.After))
		}
		for _, set := range c.After {
			w.seen["jobs that must end"]++
			if !lets(s, k.ID, set) {
				w.fail("%s gets no seat on %s when %v have ended; it waits because of %s", k.ID, c.Runner, set, k.why)
			}
		}
	}
	why := cmp.Or(strings.Join(whys, "; "), "no runner is left that could take it")
	if !k.Parked && len(k.waiters) > 0 && why != k.why {
		w.fail("%s waits because of %q, and the choices say %q", k.ID, k.why, why)
	}
}

// lets ends these jobs at once and tells whether the ticket has a seat then.
func lets(s *State, id string, set []string) bool {
	u := &turn{State: s.clone()}
	for _, x := range set {
		if l := u.lease(x); l != nil {
			u.endLease(l, CauseReleased)
		} else if k := u.ticket(x); k != nil {
			u.endTicket(k, CauseCancelled)
		} else {
			return false
		}
	}
	if len(set) == 0 {
		return false
	}
	n, _ := u.State.Apply(s.now, Tick{})
	return n.lease(id) != nil
}
