package sched

import "testing"

// A command of dmc run --there goes on when its caller is gone, and stands still after a while. For the queue that is a seat whose command is
// gone and whose work stays: nothing in the rules knows of it, and these stories show that nothing has to.
func thereSequences() []sequence {
	real := func() setup { return one(10, 10).real() }
	const lost = 18         // steps of five seconds until a silent command counts as gone
	const hour = 3600 / 5   // steps
	const stands = 12 + 360 // the step after which it stands still
	begin := func(d *desk) {
		d.run("a", 1, 6, ask{use: 5, work: true})
		d.at(12)
		d.sub("b", 1, 6, ask{})
		d.waits("b")
		d.cut("a", "") // the network is gone
	}
	keeps := func(d *desk, when string) {
		d.waits("b")
		d.lives("a")
		j := d.job("a")
		d.ok(j.Phase == PhaseRunning && j.Given.Mem == gb(6), "%s a keeps its seat: %s, %+v", when, j.Phase, j.Given)
	}

	return []sequence{
		seq("There: the caller is lost, the job stands still for 10 hours, the caller is back, and it ends", real, func(d *desk) {
			begin(d)
			d.at(12 + lost + 1)
			keeps(d, "while it works on")
			d.at(stands + 10*hour)
			keeps(d, "after 10 hours")
			d.why("b", "memory: 4 GiB free, 6 GiB needed")
			d.code(d.hold("a", ""), CodeOK, "the caller is back")
			d.at(d.t + 12)
			keeps(d, "after that")
			end := d.t
			d.finish("a")
			d.at(end + 5)
			d.ok(d.ends["a"].cause == CauseReleased, "it has finished: %+v", d.ends["a"])
			d.ok(d.has("b") && d.seats["b"].t-end <= 3, "b comes at once: %+v", d.seats["b"])
		}),
		seq("There: the controller and the agent are gone for a while in between", real, func(d *desk) {
			begin(d)
			d.at(stands)
			d.restart()
			d.back("b")
			keeps(d, "after a restart")
			d.agent("m", false)
			d.at(d.t + hour)
			keeps(d, "without a report")
			d.agent("m", true)
			d.at(d.t + hour)
			keeps(d, "with reports again")
			d.code(d.hold("a", ""), CodeOK, "the caller is back")
			d.finish("a")
			d.at(d.t + 5)
			d.ok(d.has("b"), "b comes: %s", d.reason("b"))
		}),
		seq("There: nobody comes back, and its computer ends it", real, func(d *desk) {
			begin(d)
			d.at(12 + lost - 2)
			d.code(d.release("a"), CodeHeld, "while the caller may only be slow")
			d.at(stands + 24*hour)
			keeps(d, "until then")
			d.tasks["a"].work, d.tasks["a"].use = false, Amount{}
			d.code(d.release("a"), CodeOK, "the agent says that it was ended")
			end := d.t
			d.release("a") // with each report, until the seat is gone
			d.at(end + 5)
			d.ok(d.ends["a"].cause == CauseReleased && d.ends["a"].t-end <= 2, "it ends within 10 seconds: %+v", d.ends["a"])
			d.ok(d.has("b"), "b comes: %s", d.reason("b"))
			d.code(d.release("a"), CodeGone, "once more")
		}),
		seq("There: it is given back while something of it still works", real, func(d *desk) {
			begin(d)
			d.at(stands)
			d.code(d.release("a"), CodeOK, "release")
			d.at(stands + hour)
			d.waits("b") // the work still has its memory
			d.ok(d.job("a").Phase == PhaseClosing, "it is %s", d.job("a").Phase)
			d.work("a", false)
			d.tasks["a"].use = Amount{}
			d.at(d.t + 5)
			d.ok(d.has("b") && d.ends["a"].cause == CauseReleased, "b comes after it: %+v, %s", d.ends["a"], d.reason("b"))
		}),
	}
}

func TestJobsWithoutTheirCaller(t *testing.T) {
	for _, s := range thereSequences() {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			d := s.run()
			for _, f := range d.fails {
				t.Error(f)
			}
			if d.checks == 0 {
				t.Error("nothing was checked")
			}
		})
	}
}
