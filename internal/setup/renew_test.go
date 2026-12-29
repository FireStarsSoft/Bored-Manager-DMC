package setup

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
)

// runsOne makes a computer that has joined, and where dmc-agent 0.0.1 runs. The program that is tested is that one.
func runsOne(t *testing.T) (b *bench, d *fakeDoor, o Options) {
	t.Helper()
	was := host.Version
	host.Version = "0.0.1"
	t.Cleanup(func() { host.Version = was })
	b, d = newBench(t), newDoor(t)
	b.installed(d, nil)
	b.kill()
	must(t, os.WriteFile(b.target(), []byte(ofVersion(goodAgent, "0.0.1")), 0o700))
	b.start()
	b.connected()
	t.Cleanup(b.apart.Wait)
	return b, d, b.optionsOf(b.target())
}

// brings puts a new program beside the one that runs.
func (b *bench) brings(text string) conf.Program {
	b.Helper()
	must(b.T, os.WriteFile(stagedName(b.target()), []byte(text), 0o600))
	_, version := versionOf(text)
	return conf.Program{Version: version, SHA256: hexOf(text)}
}

func hexOf(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

func (b *bench) update() conf.Update {
	b.Helper()
	u, err := conf.LoadUpdate(b.files.Update)
	must(b.T, err)
	return u
}

func (b *bench) runsHere(text string) {
	b.Helper()
	is, _ := os.ReadFile(b.target())
	if string(is) != text || !b.works() {
		b.Errorf("the program is %q, runs: %v; want %q\n%s", is, b.works(), text, b.text())
	}
}

func TestWhatCanTakeThePlaceOfTheAgent(t *testing.T) {
	good := ofVersion(goodAgent, "0.0.2")
	right := conf.Program{Version: "0.0.2", SHA256: hexOf(good)}
	for name, c := range map[string]struct {
		file   string
		want   conf.Program
		change func(b *bench)
		says   string // empty: it is agreed to
		code   int
		stays  bool // the file
	}{
		"the version and its file":          {file: good, want: right},
		"only the version":                  {file: good, want: conf.Program{Version: "0.0.2"}},
		"another file of that version":      {file: ofVersion("good, and newer", "0.0.2"), want: right, says: "The file is another one than the one that is meant", code: Wrong, stays: true},
		"another version":                   {file: ofVersion(goodAgent, "0.0.3"), want: conf.Program{Version: "0.0.2"}, says: "The file is dmc-agent 0.0.3, and not 0.0.2", code: Wrong, stays: true},
		"the same version":                  {file: ofVersion(goodAgent, "0.0.1"), want: conf.Program{Version: "0.0.1"}, says: "0.0.1 is not newer than 0.0.1", code: Wrong},
		"the version before that":           {file: ofVersion(goodAgent, "0.0.1-pre"), want: conf.Program{Version: "0.0.1-pre"}, says: "0.0.1-pre is not newer than 0.0.1", code: Wrong},
		"an older version":                  {file: ofVersion(goodAgent, "0.0.0"), want: conf.Program{Version: "0.0.0"}, says: "0.0.0 is not newer than 0.0.1", code: Wrong},
		"one that nobody can compare":       {file: ofVersion(goodAgent, "dev"), want: conf.Program{Version: "dev"}, says: "dev is not newer than 0.0.1", code: Wrong},
		"a protocol the controller has not": {file: ofVersion("of tomorrow", "0.0.2"), want: conf.Program{Version: "0.0.2"}, says: "speaks protocol 9, and the controller only 1", code: Wrong, stays: true},
		"for another system":                {file: ofVersion("of another system", "0.0.2"), want: conf.Program{Version: "0.0.2"}, says: "The new program is for plan9/mips", code: Wrong},
		"another program":                   {file: ofVersion("no agent", "0.0.2"), want: conf.Program{Version: "0.0.2"}, says: `The new program is no dmc-agent: it says "BusyBox v1.36.1"`, code: Wrong},
		"one that does not run":             {file: ofVersion(deadAgent, "0.0.2"), want: conf.Program{Version: "0.0.2"}, says: "The new program does not run here", code: Wrong, stays: true},
		"no file":                           {want: right, says: "There is no new program here: no file ", code: Wrong, stays: true},
		"newer than the controller":         {file: ofVersion(goodAgent, "0.0.3"), want: conf.Program{Version: "0.0.3"}},
		"the agent does not run":            {file: good, want: right, change: (*bench).kill, says: "The agent does not run", code: Away, stays: true},
		"without a connection":              {file: good, want: right, change: func(b *bench) { b.keeps = "nobody answers"; b.agentSays(true, false) }, says: "This computer is not connected to its controller now", code: Away, stays: true},
		"a word in agent.toml that nobody knows": {file: good, want: right, change: func(b *bench) {
			c, err := os.ReadFile(b.files.Config)
			must(b.T, errors.Join(err, os.WriteFile(b.files.Config, append([]byte("colour = \"red\"\n"), c...), 0o600)))
		}, says: "colour", code: Wrong, stays: true},
	} {
		t.Run(name, func(t *testing.T) {
			b, _, o := runsOne(t)
			staged := stagedName(b.target())
			if c.file != "" {
				b.brings(c.file)
			}
			if c.change != nil {
				b.mu.Lock()
				b.mu.Unlock()
				c.change(b)
			}
			if c.file != "" {
				if code := Update(t.Context(), o, c.want, true); code != c.code || b.update().Agreed != nil || !there(staged) {
					t.Errorf("a look ends with %d, and the new file is there: %v\n%s", code, there(staged), b.text())
				}
				b.hasNot("The new file is gone")
			}
			code := Update(t.Context(), o, c.want, false)
			a := b.update().Agreed
			if code != c.code || (a == nil) != (c.says != "") {
				t.Errorf("code %d, want %d; %+v\n%s", code, c.code, a, b.text())
			}
			if a != nil && (a.Program != conf.Program{Version: c.want.Version, SHA256: hexOf(c.file)} || !a.Begun.IsZero() || time.Since(a.At) > time.Minute) {
				t.Errorf("somebody has agreed to %+v", a)
			}
			if b.has(c.says); c.says == "" {
				b.has("dmc-agent " + c.want.Version + " takes the place of 0.0.1 as soon as no job runs here")
			}
			if (name == "newer than the controller") != strings.Contains(b.text(), "is newer than the controller, which is 0.0.2") {
				t.Errorf("what it says about the controller:\n%s", b.text())
			}
			if stays := c.says == "" || c.stays; there(staged) != (stays && c.file != "") || strings.Contains(b.text(), "The new file is gone") == (stays || c.file == "") {
				t.Errorf("the new file is there: %v\n%s", there(staged), b.text())
			}
			if is, _ := os.ReadFile(b.target()); string(is) != ofVersion(goodAgent, "0.0.1") || b.began != 2 {
				t.Errorf("the agent is %q, and was started %d times", is, b.began)
			}
		})
	}
}

// Without a version somebody is asked, and only a person can say yes.
func TestAnUpdateThatAsks(t *testing.T) {
	b, _, o := runsOne(t)
	run := func(want int, says string) {
		t.Helper()
		b.forget()
		if code := Update(t.Context(), o, conf.Program{}, false); code != want {
			t.Errorf("it ends with %d, not %d:\n%s", code, want, b.text())
		}
		b.has(says)
	}
	run(OK, "dmc-agent 0.0.1 runs here, and there is no new version beside it.")
	p := b.brings(ofVersion(goodAgent, "0.0.2"))
	o.Terminal = false
	run(OK, "To agree to that: ")
	if b.update().Agreed != nil {
		t.Error("nobody has agreed")
	}
	o.Terminal, b.answers = true, []string{"\n", "y\n"}
	run(Failed, "Nothing was changed. To take the new file away: ")
	if b.update().Agreed != nil || !there(stagedName(b.target())) {
		t.Error("nobody has agreed, and the file stays")
	}
	run(OK, "dmc-agent 0.0.1 runs here. Put 0.0.2 in its place when no job runs here? [y/N] y")
	if a := b.update().Agreed; a == nil || a.Program != p {
		t.Errorf("%+v", a)
	}
	run(OK, "dmc-agent 0.0.2 waits already")

	// The name of another version is no reason to forget the one that waits.
	if code := Update(t.Context(), o, conf.Program{Version: "0.0.9"}, false); code != Wrong || b.update().Agreed == nil || !there(stagedName(b.target())) {
		t.Errorf("code %d, %+v", code, b.update())
	}

	// It did not work here before. That is said, and somebody may still want it.
	_, err := conf.ChangeUpdate(t.Context(), b.files.Update, func(u *conf.Update) bool { u.End(time.Now(), "it has said nothing", true); return true })
	must(t, err)
	b.answers = []string{"y\n"}
	run(OK, "dmc-agent 0.0.2 was tried here before and did not work: it has said nothing")
	if b.update().Agreed == nil {
		t.Error("it was not agreed to")
	}
}

func TestCancel(t *testing.T) {
	b, _, o := runsOne(t)
	run := func(want int, says string) {
		t.Helper()
		b.forget()
		if code := Cancel(t.Context(), o); code != want {
			t.Errorf("it ends with %d, not %d:\n%s", code, want, b.text())
		}
		b.has(says)
	}
	run(OK, "There is no update to stop.")
	p := b.brings(ofVersion(goodAgent, "0.0.2"))
	run(OK, "Nobody had agreed to an update. The new file is gone.")
	b.brings(ofVersion(goodAgent, "0.0.2"))
	if code := Update(t.Context(), o, p, false); code != OK {
		t.Fatal(b.text())
	}
	run(OK, "dmc-agent 0.0.2 is not put in place, and its file is gone.")
	if u := b.update(); u.Agreed != nil || u.Last == nil || u.Last.Done || u.Last.Broken || there(stagedName(b.target())) {
		t.Errorf("%+v", u)
	}
	b.begun(b.brings(ofVersion(goodAgent, "0.0.2")))
	run(Failed, "It is too late for that")
	if u := b.update(); u.Agreed == nil || !there(stagedName(b.target())) {
		t.Errorf("%+v", u)
	}
	if code := Update(t.Context(), o, p, false); code != Failed {
		t.Errorf("another yes in the middle of it: %d", code)
	}
	b.has("is put in place just now")
}

// begun is what an agent writes down before it starts the program that takes its place away.
func (b *bench) begun(p conf.Program) {
	b.Helper()
	_, err := conf.ChangeUpdate(b.Context(), b.files.Update, func(u *conf.Update) bool {
		u.Agreed = &conf.Agreed{Program: p, At: time.Now().UTC(), Begun: time.Now().UTC()}
		return true
	})
	must(b.T, err)
}

// changes does what an agent does when nothing runs on its computer.
func (b *bench) renews(o Options, p conf.Program) error { return b.renewsWith(NewUpdater(o), p) }

func (b *bench) renewsWith(u host.Updater, p conf.Program) error {
	b.Helper()
	b.begun(p)
	b.forget()
	return u.Begin(b.Context(), p)
}

// Whatever becomes of the new version, an agent runs afterwards, without anybody who types something.
func TestTheOneBeforeChangesTheProgram(t *testing.T) {
	const before = "good, version 0.0.1"
	closes := func(b *bench, d *fakeDoor) { d.close() }
	for name, c := range map[string]struct {
		next   string
		keeps  string // what the new one says that is kept out, or both
		down   func(b *bench, d *fakeDoor)
		back   bool // whatever has kept the new one out does not keep out the one before
		stays  bool
		broken bool
		why    string
	}{
		"a good one":          {next: goodAgent, stays: true},
		"it does not run":     {next: endsAgent, broken: true, why: "it has said nothing within 0 s of its start. The one before is back, and runs"},
		"it does not connect": {next: lostAgent, broken: true, why: "the controller has not used a report of it within 0 s: it is not connected: nobody answers. The one before is back, and runs"},
		"the door is off":     {next: goodAgent, keeps: "cannot connect: connection refused", down: closes, why: "Nobody could tell whether that is because of the new version"},
		"the controller is off": {next: goodAgent, keeps: "the door says: the controller does not answer. Try again later",
			why: "Nobody could tell whether that is because of the new version"},
		"the door does not know this computer": {next: goodAgent, keeps: "the door does not know the key of this computer. It was removed", why: "Nobody could tell"},
		"something keeps both out":             {next: goodAgent, keeps: "what answers is no dmc door", why: "Nobody could tell"},
	} {
		t.Run(name, func(t *testing.T) {
			b, d, o := runsOne(t)
			b.waits = &Waits{Start: 900 * time.Millisecond, Door: 900 * time.Millisecond, Server: time.Second}
			o.Waits = *b.waits
			service := b.service()
			p := b.brings(ofVersion(c.next, "0.0.2"))
			b.mu.Lock()
			b.keeps = c.keeps
			b.mu.Unlock()
			if c.down != nil {
				c.down(b, d)
			}
			err := b.renews(o, p)
			b.updateEnds()
			b.apart.Wait()
			want := before
			if c.stays {
				want = ofVersion(c.next, "0.0.2")
			}
			b.runsHere(want)
			if b.service() != service {
				t.Error("the service was changed")
			}
			if there(stagedName(b.target())) || there(backName(b.target())) {
				t.Error("a file is left")
			}
			if is, _ := os.ReadFile(beforeName(b.target(), 0)); string(is) != before {
				t.Errorf("the one before is kept as %q", is)
			}
			u := b.update()
			if u.Agreed != nil || u.Last == nil || u.Last.Program != p || u.Last.Done != c.stays || u.Last.Broken != c.broken || !strings.Contains(u.Last.Why, c.why) || (u.Last.Why == "") != c.stays {
				t.Errorf("%+v, %v", u.Last, err)
			}
			if reflect.DeepEqual(u.Broken, []conf.Program{p}) != c.broken {
				t.Errorf("broken are %+v", u.Broken)
			}
		})
	}
}

// What ends an update before it has stopped the agent leaves everything as it was, and says why.
func TestAnUpdateThatDoesNotBegin(t *testing.T) {
	short := unitMost
	unitMost = 300 * time.Millisecond
	t.Cleanup(func() { unitMost = short })
	for name, c := range map[string]struct {
		change func(t *testing.T, b *bench, o Options)
		why    string // empty: nothing is written, because nobody waits for it
	}{
		"the file is another one": {func(t *testing.T, b *bench, _ Options) { b.brings(ofVersion("good, and newer", "0.0.2")) }, "the new program is another file now than the one that somebody has agreed to"},
		"the file is gone":        {func(t *testing.T, b *bench, _ Options) { os.Remove(stagedName(b.target())) }, "the new program is not there any more"},
		"another install works": {func(t *testing.T, b *bench, o Options) {
			free, err := takeTurn(b.target(), b.home)
			must(t, err)
			t.Cleanup(free)
		}, "another install, update or uninstall of dmc-agent works here"},
		"a word that nobody knows": {func(t *testing.T, b *bench, _ Options) {
			c, err := os.ReadFile(b.files.Config)
			must(t, errors.Join(err, os.WriteFile(b.files.Config, append([]byte("colour = \"red\"\n"), c...), 0o600)))
		}, "colour"},
		"somebody has replaced the program that runs": {func(t *testing.T, b *bench, _ Options) {
			must(t, errors.Join(os.Remove(b.target()), os.WriteFile(b.target(), []byte("good, version 0.0.1 "), 0o700)))
		}, "is another program now than the one that runs"},
		"the agent has stopped to wait": {func(t *testing.T, b *bench, _ Options) {
			_, err := conf.ChangeUpdate(t.Context(), b.files.Update, func(u *conf.Update) bool { u.Agreed = nil; return true })
			must(t, err)
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			b, _, o := runsOne(t)
			p := b.brings(ofVersion(goodAgent, "0.0.2"))
			before, err := aside(b.target())
			must(t, err)
			b.begun(p)
			c.change(t, b, o)
			is, _ := os.ReadFile(b.target())
			o.Self = before
			b.forget()
			if code := Swap(t.Context(), o, p); code != Failed {
				t.Errorf("it ends with %d:\n%s", code, b.text())
			}
			b.runsHere(string(is))
			if b.began != 2 || len(b.changes()) > 0 {
				t.Errorf("the agent was started %d times, and it has run %q", b.began, b.changes())
			}
			u := b.update()
			if c.why == "" {
				if u.Last != nil {
					t.Errorf("%+v", u.Last)
				}
				return
			}
			if u.Agreed != nil || u.Last == nil || u.Last.Done || u.Last.Broken || !strings.Contains(u.Last.Why, c.why) {
				t.Errorf("%+v", u.Last)
			}
		})
	}
}

// At every moment there is a program at the place of the agent: what is ended in the middle leaves one that can be started.
func TestThereIsAlwaysAProgram(t *testing.T) {
	for _, next := range []string{goodAgent, endsAgent} {
		t.Run(next, func(t *testing.T) {
			b, _, o := runsOne(t)
			over, looked := make(chan struct{}), make(chan string)
			go func() {
				missing, looks := 0, 0
				for {
					select {
					case <-over:
						looked <- map[bool]string{true: fmt.Sprintf("%d of %d looks have found none", missing, looks)}[missing > 0]
						return
					default:
						if looks++; !there(b.target()) {
							missing++
						}
					}
				}
			}()
			b.renews(o, b.brings(ofVersion(next, "0.0.2")))
			b.updateEnds()
			b.apart.Wait()
			close(over)
			if text := <-looked; text != "" {
				t.Error(text)
			}
		})
	}
}

// The computer has slept, or somebody has set its clock, while the new version was looked at: nobody can say that it is broken.
func TestAClockThatJumps(t *testing.T) {
	b, _, o := runsOne(t)
	s := &setup{Options: o, version: "0.0.2", own: b.own()}
	s.Waits.Start, s.Waits.Door = 300*time.Millisecond, 700*time.Millisecond
	elapsed := time.Duration(0)
	s.clock = func() (wall, steady time.Duration) {
		elapsed += 100 * time.Millisecond
		if wall = elapsed; elapsed > 200*time.Millisecond {
			wall += time.Hour
		}
		return wall, elapsed
	}
	if err := s.proves(t.Context()); err == nil || s.verdict != nobody {
		t.Errorf("%v, and the verdict is %q", err, s.verdict)
	}
}

// A version that runs and has no connection is only suspect when the door answers.
func TestADoorThatIsAway(t *testing.T) {
	for want, away := range map[string]bool{silent: false, nobody: true} {
		b, d, o := runsOne(t)
		b.keeps = "nobody answers"
		b.agentSays(true, false)
		if away {
			d.close()
		}
		s := &setup{Options: o, version: "0.0.1", own: b.own()}
		s.Waits.Start, s.Waits.Door = 300*time.Millisecond, 300*time.Millisecond
		if err := s.proves(t.Context()); err == nil || s.verdict != want {
			t.Errorf("the door is away: %v; %v, and the verdict is %q, not %q", away, err, s.verdict, want)
		}
	}
}

// swaps does what the program of before does, in this process.
func (b *bench) swaps(o Options, p conf.Program) (code int) {
	b.Helper()
	before, err := aside(b.target())
	must(b.T, err)
	b.begun(p)
	b.forget()
	o.Self = before
	return Swap(b.Context(), o, p)
}

// startsIt tells whether a command starts the agent, and that is the one with this text.
func (b *bench) startsIt(line, text string) bool {
	is, _ := os.ReadFile(b.target())
	return string(is) == text && (strings.HasSuffix(line, " /run /tn dmc-agent") || strings.HasSuffix(line, " start dmc-agent.service"))
}

// Nobody is there who could type what has not worked, so the way back is gone again until the one before runs.
func TestTheWayBackIsTriedAgain(t *testing.T) {
	const before = "good, version 0.0.1"
	most := backMost
	t.Cleanup(func() { backMost = most })
	for name, c := range map[string]struct {
		times int // so many starts of the one before come to nothing
		err   error
		most  time.Duration
		never bool
	}{
		"one start fails":     {times: 1, err: errors.New("start failed"), most: time.Minute},
		"two starts fail":     {times: 2, err: errors.New("start failed"), most: time.Minute},
		"two starts are lost": {times: 2, most: time.Minute},
		"no start works":      {times: 1000, err: errors.New("start failed"), most: time.Second, never: true},
	} {
		t.Run(name, func(t *testing.T) {
			b, _, o := runsOne(t)
			o.Waits = Waits{Start: 300 * time.Millisecond, Door: 300 * time.Millisecond, Server: time.Second}
			backMost = c.most
			left := c.times
			b.reply = func(line string) (string, error, bool) {
				if left > 0 && b.startsIt(line, before) {
					left--
					return "", c.err, true
				}
				return "", nil, false
			}
			p := b.brings(ofVersion(endsAgent, "0.0.2"))
			code := b.swaps(o, p)
			u := b.update()
			if u.Agreed != nil || u.Last == nil || u.Last.Program != p || u.Last.Done || !u.Last.Broken {
				t.Fatalf("%+v", u.Last)
			}
			if is, _ := os.ReadFile(b.target()); string(is) != before {
				t.Errorf("the program is %q", is)
			}
			if c.never { // the system of Linux starts it once more after a code like this
				if b.works() || code != Away || !strings.Contains(u.Last.Why, "The one before could not be brought back within 1 s: it was not started: start failed. To start it: ") {
					t.Errorf("code %d, %s", code, u.Last.Why)
				}
				return
			}
			b.runsHere(before)
			if code != Failed || left > 0 || !strings.HasSuffix(u.Last.Why, "The one before is back, and runs") {
				t.Errorf("code %d, %d starts are left, %s", code, left, u.Last.Why)
			}
		})
	}
}

// Windows forgets a start that comes while the one before is about to end.
func TestAStartOfTheNewVersionThatIsLost(t *testing.T) {
	b, _, o := runsOne(t)
	o.Waits = Waits{Start: 2 * time.Second, Door: 4 * time.Second, Server: time.Second}
	next, lost := ofVersion(goodAgent, "0.0.2"), 0
	b.reply = func(line string) (string, error, bool) {
		if lost == 0 && b.startsIt(line, next) {
			lost++
			return "", nil, true
		}
		return "", nil, false
	}
	if code := b.swaps(o, b.brings(next)); code != OK || lost != 1 || !b.update().Last.Done {
		t.Errorf("code %d, %+v", code, b.update().Last)
	}
	b.runsHere(next)
}

// The computer does not go to sleep from before the agent stops until all is over, whatever comes of it.
func TestAComputerIsAwakeDuringAnUpdate(t *testing.T) {
	for next, want := range map[string]int{goodAgent: OK, endsAgent: Failed} {
		b, _, o := runsOne(t)
		o.Waits = Waits{Start: 300 * time.Millisecond, Door: 700 * time.Millisecond, Server: time.Second}
		took, freed := 0, 0
		o.Awake = func() (func(), error) {
			if took++; !b.works() {
				t.Error("the agent was stopped before")
			}
			return func() {
				if freed++; !b.works() {
					t.Error("no agent runs yet")
				}
			}, nil
		}
		if code := b.swaps(o, b.brings(ofVersion(next, "0.0.2"))); code != want || took != 1 || freed != 1 {
			t.Errorf("%s: code %d, it was kept awake %d times and freed %d times", next, code, took, freed)
		}
	}
}

// Somebody connects over SSH after the agent has begun it. That is not cut, and the yes counts as before.
func TestSomebodyConnectsAtTheLastMoment(t *testing.T) {
	b, _, o := runsOne(t)
	p := b.brings(ofVersion(goodAgent, "0.0.2"))
	b.mu.Lock()
	b.carried = 1
	b.mu.Unlock()
	b.agentSays(true, true)
	time.Sleep(100 * time.Millisecond)
	if code := b.swaps(o, p); code != Failed {
		t.Errorf("code %d", code)
	}
	if u := b.update(); u.Agreed == nil || u.Agreed.Program != p || !u.Agreed.Begun.IsZero() || u.Last != nil || !there(stagedName(b.target())) {
		t.Errorf("%+v, %+v", u.Agreed, u.Last)
	}
	b.runsHere("good, version 0.0.1")
	if b.began != 2 {
		t.Errorf("the agent was started %d times", b.began)
	}
}

// Somebody has put another program into the place of the one that runs. Nobody knows whether that one works, so it is no way back.
func TestAProgramThatWasReplacedMeanwhile(t *testing.T) {
	b, _, o := runsOne(t)
	u := NewUpdater(o)
	p := b.brings(ofVersion(goodAgent, "0.0.2"))
	must(t, u.Good(p))
	other := "good, version 0.0.1 of somebody else"
	must(t, errors.Join(os.Remove(b.target()), os.WriteFile(b.target(), []byte(other), 0o700)))
	for what, err := range map[string]error{"the last look": u.Good(p), "the begin": b.renewsWith(u, p)} {
		if err == nil || !strings.Contains(err.Error(), "is another program now than the one that runs") {
			t.Errorf("%s: %v", what, err)
		}
	}
	b.updateEnds()
	b.apart.Wait()
	if b.runsHere(other); b.began != 2 || there(beforeName(b.target(), 0)) {
		t.Errorf("the agent was started %d times, or that program is kept as the one before", b.began)
	}
}

// A file that cannot be read for a moment says nothing about the one that somebody has agreed to.
func TestAFileThatCannotBeReadNow(t *testing.T) {
	b, _, o := runsOne(t)
	p := b.brings(ofVersion(goodAgent, "0.0.2"))
	if code := Update(t.Context(), o, p, false); code != OK {
		t.Fatal(b.text())
	}
	release := b.locks(stagedName(b.target()))
	code := Update(t.Context(), o, conf.Program{Version: "0.0.2"}, false)
	release()
	if a := b.update().Agreed; code != Wrong || a == nil || a.Program != p || !there(stagedName(b.target())) {
		t.Errorf("code %d, %+v\n%s", code, a, b.text())
	}
	b.has("The new program cannot be read")

	// Only for a moment: the agent does not give up the yes for that.
	release = b.locks(stagedName(b.target()))
	time.AfterFunc(300*time.Millisecond, release)
	if err := NewUpdater(o).Good(p); err != nil {
		t.Error(err)
	}
}

// Only the agent that is installed can be changed like this.
func TestWhoHasAnUpdater(t *testing.T) {
	b, _, o := runsOne(t)
	if NewUpdater(o) == nil {
		t.Error("the installed one has none")
	}
	o.Self = b.program(goodAgent)
	if NewUpdater(o) != nil {
		t.Error("another program has one")
	}
}

// What is left of an update goes away, but not while an install works: then it is of that one.
func TestWhatIsLeftOfAnUpdate(t *testing.T) {
	b, _, o := runsOne(t)
	b.brings("new")
	u := NewUpdater(o)
	u.Mark()
	free, err := takeTurn(b.target(), b.home)
	must(t, err)
	if u.Clear() || !there(stagedName(b.target())) {
		t.Error("it has taken the file of an install away")
	}
	free()
	if !u.Clear() || there(stagedName(b.target())) {
		t.Error("the file is still there")
	}

	// Somebody brings one before the agent has cleared up: that one stays.
	staged := stagedName(b.target())
	for name, c := range map[string]struct {
		left  bool
		bring func()
	}{
		"none was left":      {false, func() { b.brings("new") }},
		"into the same file": {true, func() { b.brings("new") }},
		"in its place":       {true, func() { must(t, os.Remove(staged)); b.brings("new") }},
	} {
		if os.Remove(staged); c.left {
			b.brings("new")
		}
		u.Mark()
		time.Sleep(20 * time.Millisecond)
		if c.bring(); !u.Clear() || !there(staged) {
			t.Errorf("%s: it has taken the file of somebody away", name)
		}
	}
}

// The new version says what the one before has set up in another way, and changes none of it.
func TestWhatIsNotAsThisVersionSetsItUp(t *testing.T) {
	b, _, o := runsOne(t)
	if list := NewUpdater(o).Lacks(t.Context()); len(list) > 0 {
		t.Errorf("nothing is wrong, and it says %q", list)
	}
	b.spoil()
	b.forget()
	if list := NewUpdater(o).Lacks(t.Context()); len(list) != 1 || !strings.HasSuffix(list[0], ", dmc-agent, is not as this version sets it up") {
		t.Errorf("it says %q", list)
	}
	if len(b.changes()) > 0 {
		t.Errorf("it has run %q", b.changes())
	}
}
