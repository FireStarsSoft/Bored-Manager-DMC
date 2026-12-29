package setup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// fromDoor is a computer where dmc-agent 0.3.1 is installed. What it says is in the status that atWork writes, and it does not change by itself.
func fromDoor(t *testing.T) (*bench, Options) {
	t.Helper()
	b, _, o := runsOne(t)
	b.kill()
	host.Version = "0.3.1" // runsOne puts it right again
	b.forget()
	return b, o
}

// atWork is an agent whose status says this.
func (b *bench) atWork(change func(*host.Status)) {
	b.Helper()
	s := host.Status{Format: host.StatusFormat, At: time.Now(), Version: host.Version, Machine: "win-2", State: host.Up, Jobs: []host.Job{}, ControllerVersion: "0.4.0", ControllerProto: 1}
	change(&s)
	text, err := json.Marshal(s)
	must(b.T, err)
	must(b.T, os.MkdirAll(filepath.Dir(b.files.Status), 0o700))
	must(b.T, os.WriteFile(b.files.Status, text, 0o600))
}

func TestAnUpdateFromTheDoor(t *testing.T) {
	file := []byte("the program at the door")
	sum := sha256.Sum256(file)
	o := wire.Offer{Version: "0.4.0", Size: int64(len(file)), Sum: hex.EncodeToString(sum[:])}
	p := conf.Program{Version: o.Version, SHA256: o.Sum}
	there := func(s *host.Status) { s.Offer = &host.Offer{Offer: o} }
	old := &conf.Agreed{Program: conf.Program{Version: "0.3.9", SHA256: strings.Repeat("0", 64)}, At: time.Now().UTC()}
	begun := *old
	begun.Begun = time.Now().UTC()
	for name, c := range map[string]struct {
		status  func(*host.Status) // nil: no agent runs
		before  conf.Update
		want    conf.Program
		look    bool
		answers []string // nil: there is no terminal
		code    int
		says    string
		yes     bool
	}{
		"yes":                       {status: there, answers: []string{"y"}, says: "dmc-agent 0.3.1 runs here, and the door has 0.4.0. Load it, and put it in its place when no job runs here? [y/N] y\nThe agent loads dmc-agent 0.4.0 from the door now.", yes: true},
		"no":                        {status: there, answers: []string{""}, code: Failed, says: "Nothing was loaded or changed."},
		"no terminal":               {status: there, says: "The door has dmc-agent 0.4.0, and 0.3.1 runs here."},
		"named, as in the menu":     {status: there, want: conf.Program{Version: "0.4.0"}, says: "It takes the place of 0.3.1 as soon as no job runs here", yes: true},
		"named with its hash":       {status: there, want: p, yes: true},
		"named with another hash":   {status: there, want: conf.Program{Version: "0.4.0", SHA256: strings.Repeat("0", 64)}, code: Wrong, says: "The door has no dmc-agent 0.4.0 for this computer."},
		"another version":           {status: there, want: conf.Program{Version: "0.4.1"}, code: Wrong, says: "The door has dmc-agent 0.4.0, and not 0.4.1."},
		"only a look":               {status: there, want: p, look: true, says: "which can take the place of 0.3.1. It is loaded, and tried here, after a yes."},
		"none":                      {status: func(*host.Status) {}, answers: []string{"y"}, says: "the door has no newer one."},
		"named, and there is none":  {status: func(*host.Status) {}, want: p, code: Wrong, says: "The door has no dmc-agent 0.4.0"},
		"no agent":                  {want: p, code: Away, says: "The agent does not run"},
		"no connection":             {status: func(s *host.Status) { there(s); s.State = host.Lost }, want: p, code: Away, says: "not connected to its controller now"},
		"an agent of before":        {status: func(s *host.Status) { there(s); s.Version = "0.3.0" }, want: p, code: Wrong, says: "The agent that runs is dmc-agent 0.3.0"},
		"somebody has said yes":     {status: func(s *host.Status) { there(s); s.Offer.Agreed = true }, before: conf.Update{Agreed: &conf.Agreed{Program: p, At: time.Now().UTC(), Load: o.Size}}, answers: []string{"y"}, says: "Somebody has said yes to dmc-agent 0.4.0 already.", yes: true},
		"a yes to another one":      {status: there, before: conf.Update{Agreed: old}, answers: []string{"y"}, yes: true},
		"an update that has begun":  {status: there, before: conf.Update{Agreed: &begun}, answers: []string{"y"}, code: Failed, says: "dmc-agent 0.3.9 is put in place just now."},
		"it did not work":           {status: there, before: conf.Update{Broken: []conf.Program{p}, Last: &conf.Tried{Program: p, Why: "it has said nothing"}}, answers: []string{"y"}, says: "was tried here before and did not work: it has said nothing.\nIt is still at the door. To try it once more all the same: "},
		"it did not work and named": {status: there, before: conf.Update{Broken: []conf.Program{p}}, want: conf.Program{Version: "0.4.0"}, says: "was tried here before and did not work.\n", yes: true},
	} {
		t.Run(name, func(t *testing.T) {
			b, o2 := fromDoor(t)
			if c.status != nil {
				b.atWork(c.status)
			}
			if _, err := conf.ChangeUpdate(t.Context(), b.files.Update, func(u *conf.Update) bool { *u = c.before; return true }); err != nil {
				t.Fatal(err)
			}
			o2.Terminal, b.answers = c.answers != nil, c.answers
			if code := Update(t.Context(), o2, c.want, c.look); code != c.code {
				t.Errorf("it ends with %d, not %d", code, c.code)
			}
			b.has(c.says)
			u, err := conf.LoadUpdate(b.files.Update)
			if err != nil {
				t.Fatal(err)
			}
			if got := u.Agreed != nil && u.Agreed.Program == p && u.Agreed.Load == o.Size && u.Agreed.Begun.IsZero(); got != c.yes {
				t.Errorf("the yes: %+v\n%s", u.Agreed, b.text())
			}
			if len(b.changes()) != 0 {
				t.Errorf("it has done %q", b.changes())
			}
		})
	}
}

// A file that somebody has brought comes before the one at the door, but for one who names that.
func TestAFileThatLiesHereAlready(t *testing.T) {
	b := newBench(t)
	s := &setup{Options: b.options()}
	sum := sha256.Sum256([]byte("at the door"))
	st := &host.Status{State: host.Up, Offer: &host.Offer{Offer: wire.Offer{Version: "0.4.0", Size: 11, Sum: hex.EncodeToString(sum[:])}}}
	must(t, os.MkdirAll(filepath.Dir(s.target()), 0o700))
	named := conf.Program{Version: "0.4.0"}
	loaded := conf.Update{Agreed: &conf.Agreed{Program: st.Offer.Program(), At: time.Now(), Load: 11}}
	brought := conf.Update{Agreed: &conf.Agreed{Program: st.Offer.Program(), At: time.Now()}}
	for _, c := range []struct {
		file          string
		u             conf.Update
		alone, isName bool
	}{{"", conf.Update{}, true, true}, {"another one", conf.Update{}, false, true}, {"at the door", conf.Update{}, false, false},
		{"at the door", loaded, true, true}, {"at the door", brought, false, false}} { // the first of these two ends when the door has another file
		os.Remove(stagedName(s.target()))
		st.Offer.Agreed = c.u.Agreed != nil
		if c.file != "" {
			must(t, os.WriteFile(stagedName(s.target()), []byte(c.file), 0o600))
		}
		if a, n := s.atDoor(st, c.u, conf.Program{}), s.atDoor(st, c.u, named); a != c.alone || n != c.isName {
			t.Errorf("with the file %q and the yes %+v: %v, and by its name %v", c.file, c.u.Agreed, a, n)
		}
		if other := (conf.Program{Version: "0.4.0", SHA256: strings.Repeat("0", 64)}); s.atDoor(st, c.u, other) || s.atDoor(st, c.u, conf.Program{Version: "0.4.1"}) {
			t.Errorf("with the file %q: another program counts as the one at the door", c.file)
		}
	}
}

// Somebody has brought a build of the version that the door has too. A version alone does not say which of the two is meant.
func TestTwoFilesOfOneVersion(t *testing.T) {
	door, own := sha256.Sum256([]byte("at the door")), sha256.Sum256([]byte("brought"))
	o := wire.Offer{Version: "0.4.0", Size: 11, Sum: hex.EncodeToString(door[:])}
	for name, c := range map[string]struct {
		is, sum string // the version that the file here says, and what was typed
		code    int
		yes     bool
	}{
		"the same version":                {is: "0.4.0", code: Wrong},
		"that at the door by its hash":    {is: "0.4.0", sum: o.Sum, yes: true},
		"what is left of another version": {is: "0.3.9", yes: true},
	} {
		t.Run(name, func(t *testing.T) {
			b, options := fromDoor(t)
			b.atWork(func(s *host.Status) { s.Offer = &host.Offer{Offer: o} })
			staged := stagedName(b.target())
			must(t, os.MkdirAll(filepath.Dir(staged), 0o700))
			must(t, os.WriteFile(staged, []byte("brought"), 0o600))
			b.reply = func(line string) (string, error, bool) {
				return "dmc-agent " + c.is + ", protocol 1, " + runtime.GOOS + "/" + runtime.GOARCH + "\n", nil, line == staged+" version"
			}
			if code := Update(t.Context(), options, conf.Program{Version: "0.4.0", SHA256: c.sum}, false); code != c.code {
				t.Errorf("it ends with %d, not %d", code, c.code)
			}
			if !c.yes {
				b.has("There are two files of dmc-agent 0.4.0: "+staged+" has the SHA-256 "+hex.EncodeToString(own[:])+", and the one at the door "+o.Sum+". Nothing was changed.", "update 0.4.0 <SHA-256>")
			}
			if u, err := conf.LoadUpdate(b.files.Update); err != nil || (u.Agreed != nil) != c.yes {
				t.Errorf("the yes: %+v, %v", u.Agreed, err)
			}
			if text, _ := os.ReadFile(staged); string(text) != "brought" {
				t.Errorf("the file is %q now", text)
			}
		})
	}
}

// A look, or the name of another program, changes nothing for the one that somebody has said yes to: also not while that is on its way from the door,
// and what lies here is something else.
func TestALookWhileAYesWaits(t *testing.T) {
	file := []byte("at the door")
	sum := sha256.Sum256(file)
	offer := wire.Offer{Version: "0.4.0", Size: int64(len(file)), Sum: hex.EncodeToString(sum[:])}
	door := conf.Program{Version: offer.Version, SHA256: offer.Sum}
	brought := ofVersion(goodAgent, "0.4.0")
	mine := conf.Program{Version: "0.4.0", SHA256: hexOf(brought)}
	other := conf.Program{Version: "0.5.0", SHA256: strings.Repeat("0", 64)}
	for name, c := range map[string]struct {
		yes   conf.Program
		load  int64
		file  string // that lies here
		want  conf.Program
		look  bool
		code  int
		stays bool // the yes, and the file
	}{
		"the one from the door":                      {yes: door, load: offer.Size, file: ofVersion(goodAgent, "0.3.0"), want: door, look: true, stays: true},
		"another one, and that is on its way":        {yes: door, load: offer.Size, file: ofVersion(goodAgent, "0.3.0"), want: other, look: true, code: Wrong, stays: true},
		"it is named, and that is on its way":        {yes: door, load: offer.Size, file: ofVersion(goodAgent, "0.3.0"), want: other, code: Wrong, stays: true},
		"the one that somebody has brought":          {yes: mine, file: brought, want: mine, look: true, stays: true},
		"another one, and that waits":                {yes: mine, file: brought, want: other, look: true, code: Wrong, stays: true},
		"its file was replaced, and that is seen":    {yes: mine, file: ofVersion(deadAgent, "0.4.0"), want: mine, look: true, code: Wrong, stays: true},
		"its file was replaced, and that is no look": {yes: mine, file: ofVersion("no agent", "0.4.0"), want: conf.Program{Version: "0.4.1"}, code: Wrong},
	} {
		t.Run(name, func(t *testing.T) {
			b, o := fromDoor(t)
			yes := conf.Agreed{Program: c.yes, At: time.Now().UTC(), Load: c.load}
			b.atWork(func(s *host.Status) { s.Offer = &host.Offer{Offer: offer, Agreed: c.yes == door} })
			_, err := conf.ChangeUpdate(t.Context(), b.files.Update, func(u *conf.Update) bool { u.Agreed = &yes; return true })
			must(t, err)
			b.brings(c.file)
			if code := Update(t.Context(), o, c.want, c.look); code != c.code {
				t.Errorf("it ends with %d, not %d\n%s", code, c.code, b.text())
			}
			a := b.update().Agreed
			if is, _ := os.ReadFile(stagedName(b.target())); (a != nil && *a == yes) != c.stays || (string(is) == c.file) != c.stays {
				t.Errorf("the yes is %+v, and the file %q\n%s", a, is, b.text())
			}
		})
	}
}

// A yes to the program at the door can be taken back before its file is here.
func TestCancelWhileItLoads(t *testing.T) {
	b, o := fromDoor(t)
	b.atWork(func(*host.Status) {})
	_, err := conf.ChangeUpdate(t.Context(), b.files.Update, func(u *conf.Update) bool {
		u.Agreed = &conf.Agreed{Program: conf.Program{Version: "0.4.0", SHA256: strings.Repeat("a", 64)}, At: time.Now().UTC(), Load: 5}
		return true
	})
	must(t, err)
	if code := Cancel(t.Context(), o); code != OK || b.update().Agreed != nil {
		t.Errorf("it ends with %d, %+v", code, b.update().Agreed)
	}
	b.has("dmc-agent 0.4.0 is not put in place")
}

// A load that was ended by force leaves a part of the file. It goes with the rest.
func TestUninstallTakesAHalfFile(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	half := host.PartName(stagedName(b.target()))
	must(t, os.WriteFile(half, []byte("half"), 0o600))
	if code := Uninstall(t.Context(), b.options()); code != OK || there(half) {
		t.Errorf("it ends with %d, and the half file is there: %v\n%s", code, there(half), b.text())
	}
}

func TestWhereTheProgramOfTheDoorGoes(t *testing.T) {
	b := newBench(t)
	o := b.options()
	if NewArrives(o) != nil {
		t.Error("a program at another place takes one")
	}
	target := (&setup{Options: o}).target()
	must(t, os.MkdirAll(filepath.Dir(target), 0o700))
	must(t, os.WriteFile(target, []byte(goodAgent), 0o700))
	o.Self = target
	at := NewArrives(o)
	if at == nil || at.To != stagedName(target) || filepath.Dir(at.To) != filepath.Dir(target) {
		t.Fatalf("%+v", at)
	}
	if err := at.Room(); err != nil {
		t.Error(err)
	}
	free, err := at.Turn()
	must(t, err)
	if _, err := at.Turn(); err == nil || err.Error() != "an install or an update works here just now" {
		t.Errorf("a second one: %v", err)
	}
	free()

	system := runtime.GOOS + "/" + runtime.GOARCH
	for out, want := range map[string]string{
		"dmc-agent 0.4.0, protocol 1, " + system + "\n":  "",
		"dmc-agent 0.3.1, protocol 1, " + system + "\n":  "the door has 0.3.1, and not 0.4.0",
		"dmc-agent 0.4.0, protocol 1, plan9/amd64\n":     "is for plan9/amd64",
		"dmc 0.4.0, protocol 1, " + system + "\n":        "is no dmc-agent: it says",
		"dmc-agent 0.4.0, protocol 1, " + system + "\nx": "is no dmc-agent: it says",
		"":      "is no dmc-agent: it says",
		"fails": "does not run here: no such program",
	} {
		b.reply = func(line string) (string, error, bool) {
			if line != at.To+" version" {
				t.Errorf("it runs %q", line)
			}
			if out == "fails" {
				return "", errors.New("no such program"), true
			}
			return out, nil, true
		}
		if err := NewArrives(b.with(o)).Try(context.Background(), "0.4.0"); want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: %v", out, err)
		}
	}
}

// with gives options the system of the bench as it is now.
func (b *bench) with(o Options) Options { o.System = b.options().System; return o }
