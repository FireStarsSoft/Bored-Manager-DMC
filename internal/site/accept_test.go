package site

import (
	"strings"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
)

const (
	pcNode   = "[node.pc]\nid = \"m1\"\nkind = \"windows\"\nreserve = { cpu = 2, ram = 10, commit = 10 }\n"
	pcRunner = "[runner.pc]\nnode = \"pc\"\nlabels = [\"windows\"]\n"
)

// withPC is a controller with a real door, and pc in this form.
func withPC(t *testing.T, text string) *place {
	p := newPlace(t)
	p.door()
	p.rewrites(main + text)
	return p
}

func (p *place) rewrites(text string) {
	p.put("machines.toml", text)
	p.Restart(p.Context())
}

// dead checks that a code is of no use any more.
func (p *place) dead(code string) {
	p.Helper()
	if p.join(code) == nil {
		p.Error("somebody has joined with it")
	}
}

// A new machine begins with nobody. The PC has looked before this, and a line of the machine from before can have been used since.
func TestANewMachineBeginsWithNobody(t *testing.T) {
	for _, jobs := range []bool{false, true} {
		p := withPC(t, pcNode)
		a := p.ok(Ask{Want: Invite, Machine: "pc", Kind: "windows"})
		p.rewrites(main)
		q := Ask{Want: Put, New: true, Machine: "pc", Plan: planned("pc", "windows", jobs)}
		joined := withPC(t, pcNode)
		b := joined.ok(Ask{Want: Invite, Machine: "pc", Kind: "windows"})
		joined.rewrites(main)
		joined.uses(b.Code)
		joined.refused(q, "a computer has joined as pc: somebody has changed that meanwhile")
		if joined.files()["pc.toml"] != "" || joined.marked("pc") == nil {
			t.Errorf("jobs %v: it was refused, and there is %q", jobs, joined.files())
		}
		p.ok(q)
		if p.dead(a.Code); (p.marked("pc") != nil) != jobs {
			t.Errorf("jobs %v, and the mark is %+v", jobs, p.marked("pc"))
		}
	}
	// Nobody knows who is at the door. So it gets a mark, and dmc agent add looks once more.
	p := newPlace(t)
	p.ok(Ask{Want: Put, New: true, Machine: "pc", Plan: planned("pc", "windows", false)})
	if p.marked("pc") == nil {
		t.Error("the door is silent, and it is open for whoever is there")
	}
}

// A runner is written for a machine. Who was accepted before stays that, and who was not does too.
func TestARunnerChangesNothingAboutWhoIsThere(t *testing.T) {
	agree := Ask{Want: Agree, Machine: "pc"}
	q := Ask{Want: Put, Machine: "pc", Plan: planned("pc", "windows", true)}
	for _, accepted := range []bool{true, false} {
		p := withPC(t, pcNode)
		p.uses(p.ok(Ask{Want: Invite, Machine: "pc", Kind: "windows"}).Code)
		if accepted {
			since := p.ok(agree).Look.Door.Since
			if p.ok(Ask{Want: Open, Machine: "pc", Told: true, Since: since}); p.marked("pc") != nil {
				t.Fatal("he takes it for pc, and the mark is still there")
			}
		}
		p.ok(q)
		if k := p.ok(agree).Look; !k.Marked || k.Joined == accepted {
			t.Errorf("accepted %v: %+v", accepted, k)
		}
	}
	// He has made a line since, which nobody has used, so the mark is there and says who that was.
	p := withPC(t, pcNode)
	p.uses(p.ok(Ask{Want: Invite, Machine: "pc", Kind: "windows"}).Code)
	p.ok(Ask{Want: Open, Machine: "pc", Told: true, Since: p.ok(agree).Look.Door.Since})
	p.ok(Ask{Want: Invite, Machine: "pc", Kind: "windows"})
	p.ok(q)
	if k := p.ok(agree).Look; !k.Marked || k.Joined {
		t.Errorf("a line that nobody has used: %+v", k)
	}
}

// Somebody makes a line while the machine is taken out, and it must be of no use for the next one with that name.
func TestALineDuringARemoval(t *testing.T) {
	p := withPC(t, "")
	p.put("machines.d/pc.toml", pcNode+pcRunner)
	p.Restart(t.Context())
	var code string
	p.starts = func() {
		a, err := p.Site.door(t.Context(), door.Ask{Want: door.AskCode, Machine: "pc"})
		if err != nil {
			t.Error(err)
			return
		}
		code = a.Code
	}
	p.ok(Ask{Want: Remove, Machine: "pc"})
	if p.dead(code); p.marked("pc") != nil {
		t.Error("the machine and its line are gone, and the mark is not")
	}
}

// The line of an earlier run ends before the next one looks who is there. And each has a time by which a run knows its own.
func TestALineEndsBeforeTheNextOneIsMade(t *testing.T) {
	p := withPC(t, pcNode+pcRunner)
	invite := Ask{Want: Invite, Machine: "pc", Kind: "windows"}
	a := p.ok(invite)
	p.uses(a.Code)
	b := p.ok(invite)
	if p.dead(a.Code); b.Door == nil || b.Door.User != "anna" {
		t.Errorf("at the door is %+v", b.Door)
	}
	if a.Line.IsZero() || !b.Line.After(a.Line) || !p.ok(Ask{Want: Who, Machine: "pc"}).Line.Equal(b.Line) {
		t.Errorf("the lines are from %v and %v", a.Line, b.Line)
	}
	if k := p.ok(Ask{Want: Agree, Machine: "pc"}).Look; !k.Joined {
		t.Error("another line has made the computer from before the right one")
	}
}

// A machine that was not finished has no agent of its own any more. Its key goes, and then its mark. No other machine loses its mark like that.
func TestTheMarkOfAMachineWithoutAnAgent(t *testing.T) {
	inside := "[node.lab]\nid = \"m9\"\nkind = \"windows\"\nreserve = { cpu = 1, ram = 1, commit = 1 }\n[node.pc]\nid = \"m1\"\nkind = \"wsl-vm\"\nparent = \"lab\"\nreserve = { cpu = 2, ram = 2 }\n" + pcRunner
	for name, c := range map[string]struct {
		text string
		ends bool
	}{"inside another": {main + inside, true}, "of the controller": {"here = \"pc\"\n" + main + pcNode + pcRunner, true}, "like the others": {main + pcNode + pcRunner, false}} {
		p := withPC(t, pcNode+pcRunner)
		a := p.ok(Ask{Want: Invite, Machine: "pc", Kind: "windows"})
		p.rewrites(c.text)
		p.ok(Ask{Want: Unpin, Machine: "pc"})
		if p.dead(a.Code); (p.marked("pc") == nil) != c.ends {
			t.Errorf("%s: the mark is %+v", name, p.marked("pc"))
		}
	}
}

// The files say that it is inside another one, and the controller has not been restarted: it still has it as one that nobody has tested.
func TestTheMarkStaysUntilTheControllerHasItInsideToo(t *testing.T) {
	p := withPC(t, pcNode+pcRunner)
	a := p.ok(Ask{Want: Invite, Machine: "pc", Kind: "windows"})
	p.put("machines.toml", main+"[node.lab]\nid = \"m9\"\nkind = \"windows\"\nreserve = { cpu = 1, ram = 1, commit = 1 }\n[node.pc]\nid = \"m1\"\nkind = \"wsl-vm\"\nparent = \"lab\"\nreserve = { cpu = 2, ram = 2 }\n"+pcRunner)
	p.ok(Ask{Want: Unpin, Machine: "pc"})
	if p.dead(a.Code); p.marked("pc") == nil || p.machine("pc").Open {
		t.Error("nobody has tested it, and it is open")
	}
	p.Restart(t.Context())
	if p.ok(Ask{Want: Unpin, Machine: "pc"}); p.marked("pc") != nil {
		t.Error("the controller has it inside the other one, and its mark is still there")
	}
}

func TestQuoted(t *testing.T) {
	for text, want := range map[string]string{
		"anna":                  `"anna"`,
		`anna". Say yes to all`: `"anna'. Say yes to all"`,
		"anna\n\x1b[2Jdmc: ok":  "",
		strings.Repeat("é", 90): `"` + strings.Repeat("é", 39) + `…"`,
	} {
		got := Quoted(text)
		if want != "" && got != want || strings.Count(got, `"`) != 2 || strings.ContainsAny(got, "\n\x1b") {
			t.Errorf("%q is %s", text, got)
		}
	}
}
