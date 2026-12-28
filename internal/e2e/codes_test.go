package e2e

import (
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// Every exit code, with what a person does to get it. 5 and 76 come with their stories in chains_test.go too, and 69 without any
// controller in TestWithoutAController.
func TestExitCodes(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.write("cluster.toml", strings.Replace(machines, "[times]", `[runner.lab]
node      = "linux-1"
labels    = ["linux", "lab"]
ssh       = "linux-1"
exclusive = "lab"

[times]`, 1))
	d.client("linux.toml", "linux-1")
	d.controller()
	f := d.fleet()
	const job = " --project shop --desc Smoke --cpus 2 --mem 2g "
	const refused = "id=none started=no state=refused exit=none code="
	version := " -- " + dmc + " version"

	// 2: what was typed is wrong. The controller is not asked, or says why.
	d.do("nonsense", 2, "there is no command")
	d.do("quoue", 2, "did you mean queue?")
	d.do("lease --projekt shop", 2, "did you mean --project?")
	d.do("lease --name x --project shop --cpus 2 --mem 2g", 2, "--desc")
	d.do("lease --name x"+job+"--need windows,linux", 2, "windows", "linux")
	d.do("lease --name Upper"+job, 2, "name")
	d.do("run --name x"+job+"--important"+version, 125, refused+"2", "--reason")
	d.do("run --name x"+job+dmc+" version", 125, refused+"2", "behind --")

	// 3: it could never start, for all the ways in which that can be.
	d.do("lease --name x"+job+"--need gpu", 3, "linux-1: it lacks the label gpu", "wsl: it lacks the label gpu")
	d.do("lease --name x --project shop --desc Smoke --cpus 63 --mem 2g", 3, "linux-1 has 62 threads for jobs")
	d.do("lease --name x"+job+"--need lab", 3, "shop is not approved for it")
	d.do("lease --name x"+job+"--runner nowhere", 3, "nowhere")
	d.doAs("linux.toml", "run --name x"+job+"--runner win-1"+version, 125, refused+"3", "it cannot be reached from linux-1")

	// 0: the owner approves it, until yesterday again.
	d.do("allow linux-1 --project shop --until 2099-01-01", 0, "shop may use linux-1 until the end of 2099-01-01")
	d.do("run --name lab"+job+"--need lab"+version, 0, "started=yes state=released exit=0 code=0")
	d.do("allow linux-1 --project shop --until 2000-01-01", 0, "shop may no longer use linux-1")
	d.do("lease --name x"+job+"--need lab", 3, "shop is not approved for it")

	// 0, 2, 3, 5, 4 on a seat.
	works := d.job("works", most)
	d.begins("works")
	seat := works.id()
	d.do("release "+seat, 5, seat)
	d.do("run --ticket "+seat+version, 125, "id="+seat+" started=no state=refused exit=none code=5")
	d.do("cancel "+seat, 2, "release it")
	d.doAs("linux.toml", "wait "+seat, 3, "was made on win-1")

	// 75 for a ticket, and 2 for what does not go with one.
	ticket := d.do("lease --wait 0 --name waits"+job+"--runner linux-1 --cpus 40", 75, "keeps its place")
	d.do("wait "+ticket+" --wait 100ms", 75)
	d.do("release "+ticket, 2, "cancel")
	d.do("run --wait 1s --ticket "+ticket+version, 125, "id="+ticket+" started=no state=queued exit=none code=75")
	d.do("cancel "+ticket, 0)
	d.do("wait "+ticket, 4, "cancelled")
	d.do("run --ticket "+ticket+version, 125, "id="+ticket+" started=no state=cancelled exit=none code=4")
	d.do("job j999", 4)
	d.do("run --lease j999"+version, 125, "id=j999 started=no state=refused exit=none code=4")

	// 2: a project has one important job that waits, no more.
	first := d.do("lease --wait 0 --name urgent"+job+"--runner linux-1 --cpus 40 --important --reason Release", 75)
	d.do("lease --wait 0 --name urgent2"+job+"--important --reason Release", 2, first)
	d.do("cancel "+first, 0)

	// 2: --size auto goes by earlier runs, and those used more than the largest size.
	f.say("linux-1", func() wire.Report {
		r := linux()
		r.Works = []wire.Work{{ID: seat, Use: view.Amount{CPU: 30000, Mem: 7 << 30}, Parts: []view.Part{}}}
		return r
	})
	d.until("the use is measured", func() string {
		if d.find(seat).Peak == nil {
			return "it is not"
		}
		return ""
	})
	f.say("linux-1", linux)
	d.end("works", 0)
	works.ends(0, "started=yes state=released exit=0 code=0")
	d.ended(seat, view.ResultFinished)
	d.do("lease --name works --project shop --desc Smoke --size auto", 2, "30")

	// 126 and 127: the command after --. Nobody asks for a seat before that is clear.
	d.do("run --name x"+job+"-- no-such-program", 127, refused+"2", "there is no such command")
	d.write("notes.txt", "only text\n")
	d.do("run --name x"+job+"-- "+filepath.Join(d.dir, "notes.txt"), 126, refused+"2")
	code := 200
	if runtime.GOOS == "windows" {
		code = 3221225786 // 0xC000013A, a program that Ctrl-C has ended
	}
	big := d.job("big", "--cpus 1 --mem 1g")
	d.begins("big")
	d.end("big", code)
	big.ends(code, "started=yes state=released exit="+strconv.Itoa(code)+" code=0")
	d.ended(big.id(), view.ResultFailed)

	if a := d.queue(); len(a.Running)+len(a.Waiting) != 0 {
		t.Errorf("something is left: %+v %+v", a.Running, a.Waiting)
	}
}

// 255 and 127: ssh does not get there, or there is no dmc. A command tries for 15 seconds before it gives up.
func TestNoWayToTheController(t *testing.T) {
	t.Parallel()
	t.Run("hello", func(t *testing.T) { // the same way shows what dmc says of itself
		t.Parallel()
		d := newDesk(t)
		d.connect("client.toml", "win-1", d.self(), "stand-hello")
		d.do("queue", 255, `"version":"`+release+`"`)
	})
	for code, why := range map[int]string{255: "Connection refused", 127: "dmc: not found"} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			t.Parallel()
			d := newDesk(t)
			d.connect("client.toml", "win-1", d.self(), "stand-ssh", strconv.Itoa(code))
			d.do("queue", code, why)
		})
	}
}
