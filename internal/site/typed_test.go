package site

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
)

// Jobs that are only typed on a machine need no test of the way there. That counts only when no runner of it has an ssh, whatever the PC says.
func TestAMachineWhereJobsAreOnlyTyped(t *testing.T) {
	typed := main + "[node.pc]\nid = \"m1\"\nkind = \"windows\"\nreserve = { cpu = 2, ram = 10, commit = 10 }\n[node.\"pc/wsl\"]\nid = \"m2\"\nkind = \"wsl-vm\"\nparent = \"pc\"\nreserve = { cpu = 2, ram = 2 }\n" +
		"[runner.pc]\nnode = \"pc\"\nlabels = [\"windows\"]\n[runner.pc-wsl]\nnode = \"pc/wsl\"\nlabels = [\"linux\"]\n"
	for name, c := range map[string]struct {
		config string
		opens  bool
	}{"no runner has an ssh": {typed, true}, "the one inside has": {typed + "ssh = \"pc-wsl\"\n", false}} {
		t.Run(name, func(t *testing.T) {
			p := newPlace(t)
			p.put("machines.toml", c.config)
			p.Restart(t.Context())
			p.door()
			a := p.ok(Ask{Want: Invite, Machine: "pc", Kind: "windows"})
			if !p.machine("pc").Untested {
				t.Error("a line, and no mark")
			}
			if p.ok(Ask{Want: Agree, Machine: "pc"}).Look.Joined {
				t.Error("nobody has joined, and it says that somebody has")
			}
			report := p.uses(a.Code)
			k := p.ok(Ask{Want: Agree, Machine: "pc"}).Look
			if k.Typed != c.opens || !k.Joined {
				t.Errorf("jobs are only typed there: %v, somebody has joined: %v", k.Typed, k.Joined)
			}
			// Whatever the PC says and leaves out: another computer can have used the line.
			since := k.Door.Since
			now := Ask{Want: Open, Machine: "pc", Typed: true, Told: true, Since: since}
			none, untyped, untold, unknown, older := Ask{Want: Open, Machine: "pc"}, now, now, now, now
			untyped.Typed, untold.Told, unknown.Since, older.Since = false, false, time.Time{}, since.Add(-time.Second)
			if !c.opens {
				report()
				for _, q := range []Ask{none, untyped, untold, now} {
					p.refused(q, "pc is not tested, so it stays closed")
				}
				return
			}
			for _, q := range []Ask{none, untyped, untold, now} {
				p.refused(q, "pc is not tested, so it stays closed. A computer joined as pc on ", " by the clock of the controller, and calls its account \"anna\"", "It is not connected now")
			}
			report()
			for _, q := range []Ask{none, untyped, untold} {
				p.refused(q, "so it stays closed. A computer joined as pc on ", ", and calls its account \"anna\". Nobody has said yet that it is the right one. Type")
			}
			p.refused(unknown, "the key of pc has changed", "pc stays closed")
			p.refused(older, "the key of pc has changed", "pc stays closed")
			if !p.machine("pc").Untested {
				t.Error("it is open")
			}
			if p.ok(now); p.machine("pc").Untested {
				t.Error("it stays closed")
			}
		})
	}
}

// Nobody has used the line: an agent that comes another way opens the machine, as far as anybody can tell from here.
func TestNobodyHasJoinedWhereJobsAreTyped(t *testing.T) {
	p := newPlace(t)
	p.put("machines.toml", main+"[node.pc]\nid = \"m1\"\nkind = \"windows\"\nreserve = { cpu = 2, ram = 10, commit = 10 }\n[runner.pc]\nnode = \"pc\"\nlabels = [\"windows\"]\n")
	p.put("machines.d/.pc.add", "{}\n")
	p.Restart(t.Context())
	p.door()
	p.refused(Ask{Want: Open, Machine: "pc"}, "pc is not tested, so it stays closed")
	p.refused(Ask{Want: Open, Machine: "pc", Typed: true, Since: time.Now()}, "the key of pc has changed")
	if p.ok(Ask{Want: Open, Machine: "pc", Typed: true}); p.machine("pc").Untested {
		t.Error("it stays closed")
	}
}

// uses is a computer that joins with this code. report connects its agent.
func (p *place) uses(code string) (report func()) {
	p.Helper()
	j, err := pin.ReadJoin(code)
	if err != nil {
		p.Fatal(err)
	}
	key, err := pin.NewKey()
	if err != nil {
		p.Fatal(err)
	}
	w := far.Way{Address: j.Address, Doors: []pin.Fingerprint{j.Door}, Key: key, Times: far.DefaultTimes()}
	if w.Machine, err = w.Join(p.Context(), j.Secret, "anna"); err != nil {
		p.Fatal(err)
	}
	return func() {
		p.Helper()
		l, err := link.Listen(filepath.Join(p.dir, "run", "control.sock")) // the controller, as the door sees it
		if err != nil {
			p.Fatal(err)
		}
		p.Cleanup(func() { l.Close() })
		c, err := w.Report(false)(p.Context())
		if err != nil {
			p.Fatal(err)
		}
		p.Cleanup(func() { c.Close() })
	}
}
