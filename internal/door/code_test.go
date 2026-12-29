package door

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

func wantCheck(secret string) string { return `{"want":"check","secret":"` + secret + `"}` + "\n" }

func wantJoin(secret, user string) string {
	return `{"want":"join","secret":"` + secret + `","user":"` + user + `"}` + "\n"
}

const (
	notValid = "this code is not valid"
	wasUsed  = "this code was used"
)

func TestCheckAndJoin(t *testing.T) {
	work(t, nil, func(d *desk) {
		k := newKey(t)
		secret := d.code("win-3")
		time.Sleep(5 * time.Minute)
		for range 3 { // it stays open
			var got wire.DoorCheck
			d.one(d.signIn(k, wantCheck(secret)), &got)
			if !got.OK || got.Machine != "win-3" || got.LeftS < 590 || got.LeftS > 600 || got.Version != "9.9.9" || !got.Now.Equal(time.Now()) || !got.Controller {
				t.Errorf("check says %+v", got)
			}
			time.Sleep(lastWords)
		}
		d.gone(errors.New("away"))
		if got := d.signIn(k, wantCheck(secret)).text(); !strings.Contains(got, `"controller":false`) {
			t.Errorf("without a controller: %s", got)
		}
		d.gone(nil)

		p := d.signIn(k, wantJoin(secret, "Anna Müller"))
		if got := p.text(); got != `{"ok":true,"machine":"win-3"}`+"\n" {
			t.Errorf("join says %q", got)
		}
		if d.pins.machine(k.Fingerprint()) != "win-3" {
			t.Error("the door does not know the new key")
		}
		_, read, err := openFolder(filepath.Dir(d.pins.path))
		if err != nil || read.machine(k.Fingerprint()) != "win-3" || len(read.list) != 3 {
			t.Errorf("on the disk: %+v, %v", read.list, err)
		}
		if got := d.signIn(k, wantReport).text(); got != `{"ok":true,"machine":"win-3"}`+"\n" {
			t.Errorf("the new agent gets %q", got)
		}

		// A code is good for one. Whoever comes second with it hears that: it is how the owner learns that somebody was faster.
		late := newKey(t)
		for _, k := range []pin.Key{k, late} {
			d.signIn(k, wantJoin(secret, "anna")).refused(wasUsed)
			d.signIn(k, wantCheck(secret)).refused(wasUsed)
		}
		d.signIn(late, wantJoin(pin.Secret{1}.Text(), "anna")).refused(notValid)
		d.signIn(late, wantReport).refused("does not know this key")
		if d.pins.machine(k.Fingerprint()) != "win-3" || len(d.pins.list) != 3 {
			t.Errorf("a used code has changed %+v", d.pins.list)
		}

		// That too has its end with the time of the code.
		time.Sleep(10 * time.Minute)
		if p := d.signIn(late, wantJoin(secret, "anna")); !p.ended() || p.text() != "" {
			t.Errorf("after its time a stranger gets %q", p.text())
		}
		d.signIn(k, wantJoin(secret, "anna")).refused(notValid)
	})
}

// Each check that the door answers is a line in the log of the controller, so there are only so many for a code. Ten times to check, to look
// again and then to stop fit in, and the code itself stays good for who joins.
func TestACodeIsNotCheckedForEver(t *testing.T) {
	work(t, nil, func(d *desk) {
		k := newKey(t)
		secret := d.code("win-3")
		check := func(secret string) *peer {
			p := d.signIn(k, wantCheck(secret))
			p.text()
			time.Sleep(time.Second)
			return p
		}
		for n := range 20 {
			if got := check(secret).text(); !strings.Contains(got, `"ok":true`) {
				t.Fatalf("check %d says %s", n+1, got)
			}
		}
		asked := len(d.names)
		for range 30 {
			p := check(secret)
			p.refused("was checked 20 times")
			if strings.Contains(p.text(), "used") {
				t.Errorf("nobody has used it: %s", p.text())
			}
		}
		if n := len(d.names) - asked; asked != 20 || n != 0 {
			t.Errorf("%d connections to the controller, and then %d more", asked, n)
		}
		if got := d.signIn(k, wantJoin(secret, "anna")).text(); !strings.Contains(got, `"ok":true`) {
			t.Errorf("join says %s", got)
		}
		check(secret).refused(wasUsed)
		if got := check(d.code("win-3")).text(); !strings.Contains(got, `"ok":true`) {
			t.Errorf("a new code: %s", got)
		}
	})
}

// The account for jobs stays known when the door starts again: the owner may ask for it only then.
func TestTheAccountForJobsIsKept(t *testing.T) {
	dir := t.TempDir()
	users := func(d *desk) (out []string) {
		for _, m := range d.answers(`{"want":"who"}` + "\n").Machines {
			out = append(out, m.Machine+": "+m.User)
		}
		return out
	}
	same := func(o *Options) { o.Folder = dir }
	k := newKey(t)
	work(t, same, func(d *desk) {
		d.signIn(k, wantJoin(d.code("win-3"), "anna"))
		d.signIn(newKey(t), wantJoin(d.code("linux-3"), "bob"))
		d.signIn(k, wantJoin(d.code("win-3"), "Anna Müller")) // the same key, another account
		if got := fmt.Sprint(users(d)); got != "[linux-3: bob win-3: Anna Müller]" {
			t.Errorf("who says %s", got)
		}
	})
	work(t, same, func(d *desk) {
		if got := fmt.Sprint(users(d)); got != "[linux-3: bob win-3: Anna Müller]" {
			t.Errorf("after a restart who says %s", got)
		}
	})
}

// The secret is what counts, and all that is wrong with one sounds the same.
func TestCodesThatAreNotValid(t *testing.T) {
	other, err := pin.NewJoin("192.0.2.10:7443", pin.Fingerprint{})
	must(t, err)
	work(t, nil, func(d *desk) {
		k := newKey(t)
		first := d.code("win-3")
		second := d.code("win-3")
		d.signIn(k, wantJoin(first, "anna")).refused(notValid) // a newer one has ended it
		d.signIn(k, wantJoin(other.Secret.Text(), "anna")).refused(notValid)
		for _, text := range []string{"", "x", second[1:], second + "A", strings.ToLower(second)} {
			d.signIn(k, wantJoin(text, "anna")).refused("not")
		}
		for _, user := range []string{"", `anna\nProxyCommand x`, `anna\u001b[2J`, strings.Repeat("a", 257)} {
			d.signIn(k, wantJoin(second, user)).refused("account")
		}
		d.signIn(d.agents["win-2"], wantJoin(second, "anna")).refused("the key of win-2")
		d.signIn(d.agents["win-2"], wantCheck(second)).refused("the key of win-2")

		// None of that has used it up. Time does.
		time.Sleep(15*time.Minute - 40*time.Second)
		if got := d.signIn(k, wantCheck(second)).text(); !strings.Contains(got, `"ok":true`) {
			t.Errorf("shortly before its end: %q", got)
		}
		late := d.signIn(k, "")
		time.Sleep(9 * time.Second)
		if late.ended() {
			t.Error("it was cut too early")
		}
		late.conn.Close()
		time.Sleep(time.Minute)
		if p := d.signIn(k, wantJoin(second, "anna")); !p.ended() || p.text() != "" {
			t.Errorf("after 15 minutes a stranger gets %q", p.text())
		}
		d.signIn(d.agents["win-2"], wantJoin(second, "anna")).refused(notValid)
		if len(d.pins.list) != 2 {
			t.Errorf("%+v", d.pins.list)
		}
		for _, line := range d.said() {
			if strings.Contains(line, first) || strings.Contains(line, second) || strings.Contains(line, "dmc-join") {
				t.Error("a code is in the log")
			}
		}
	})
}

// A code that ends between the handshake and the first line lets nobody in.
func TestACodeThatEndsMeanwhile(t *testing.T) {
	work(t, nil, func(d *desk) {
		secret := d.code("win-3")
		p := d.signIn(newKey(t), "")
		d.code("win-3")
		p.say(wantJoin(secret, "anna"))
		p.refused(notValid)
	})
}

func TestTwoSidesWithOneCode(t *testing.T) {
	work(t, nil, func(d *desk) {
		secret := d.code("win-3")
		keys, peers := make([]pin.Key, 20), make([]*peer, 20)
		for i := range keys {
			keys[i] = newKey(t)
			peers[i] = d.signIn(keys[i], "")
		}
		for _, p := range peers {
			go p.say(wantJoin(secret, "anna"))
		}
		in := -1
		for i, p := range peers {
			if p.text() == `{"ok":true,"machine":"win-3"}`+"\n" {
				if in >= 0 {
					t.Error("two were let in")
				}
				in = i
			} else {
				p.refused(wasUsed)
			}
		}
		if in < 0 || d.pins.machine(keys[in].Fingerprint()) != "win-3" || len(d.pins.list) != 3 {
			t.Errorf("number %d was let in, %+v", in, d.pins.list)
		}
	})
}

// While a code is open, a key that is not known gets through the handshake, and no further.
func TestWhatAStrangerMayAsk(t *testing.T) {
	work(t, nil, func(d *desk) {
		k := newKey(t)
		if p := d.signIn(k, wantReport); !p.ended() || p.text() != "" {
			t.Errorf("without a code it gets %q", p.text())
		}
		secret := d.code("win-3")
		stand := d.signIn(d.agents["win-2"], wantStand)
		owner := d.ask(carryTo("win-2"))
		token := d.called(stand, 1)
		for _, want := range []string{"report", "stand", "carry", "speed", "test", "code", "who", "remove", "", "JOIN"} {
			d.signIn(k, fmt.Sprintf(`{"want":%q,"secret":%q,"token":%q,"machine":"win-2","yield":true}`+"\n", want, secret, token)).refused("does not know this key")
		}
		if len(d.names) != 0 || owner.text() != "" {
			t.Error("a stranger has come further")
		}
		d.signIn(k, wantJoin(secret, "anna"))
		d.signIn(k, `{"want":"test"}`+"\n").refused("does not know what")
		d.signIn(k, `{"want":"speed","token":"x"}`+"\n").refused("nobody waits for this token")
	})
}

// A machine that joins again has one key, and nothing that came with the one before goes on.
func TestJoinAgainWithANewKey(t *testing.T) {
	work(t, nil, func(d *desk) {
		agent, inside := d.report(wantReport)
		stand := d.signIn(d.agents["win-2"], wantStand)
		owner, carried := d.carried(stand)
		waits := d.ask(carryTo("win-2"))
		token := d.called(stand, 2)
		shaken := d.signIn(d.agents["win-2"], "")
		other := d.signIn(d.agents["linux-2"], wantStand)
		for range 4 { // it has signed in often, which is not the fault of the new one
			d.signIn(d.agents["win-2"], wantReport).conn.Close()
			synctest.Wait()
		}
		secret, old, k := d.code("win-2"), d.agents["win-2"], newKey(t)

		var before []bool
		for _, p := range []*peer{agent, inside, stand, owner, carried} {
			before = append(before, p.ended())
		}
		if fmt.Sprint(before) != "[false false false false false]" {
			t.Fatalf("before that, ended: %v", before)
		}
		if got := d.signIn(k, wantJoin(secret, "anna")).text(); got != welcome {
			t.Fatalf("join says %q", got)
		}
		d.agents["win-2"] = k
		for i, p := range []*peer{agent, inside, stand, owner, carried} {
			if !p.ended() {
				t.Errorf("connection %d of the old key goes on", i)
			}
		}
		time.Sleep(lastWords)
		waits.refused("win-2")
		shaken.say(wantReport)
		shaken.refused("does not know this key")
		if other.ended() {
			t.Error("another machine was cut")
		}
		d.signIn(k, wantCarry(token)).refused("token")
		for range 2 {
			if got := d.signIn(k, wantReport).text(); got != welcome {
				t.Errorf("the new agent gets %q", got)
			}
		}
		d.signIn(old, wantReport).refused("does not know this key")

		// The same key again is a repair: what it does goes on.
		stand = d.signIn(k, wantStand)
		owner, carried = d.carried(stand)
		if got := d.signIn(k, wantJoin(d.code("win-2"), "anna")).text(); got != welcome {
			t.Errorf("join says %q", got)
		}
		if stand.ended() || owner.ended() || carried.ended() {
			t.Error("the paths of the same key were cut")
		}
	})
}

// A call that waits while the machine gets a new key can be made again. One to a machine that is removed cannot.
func TestACallWhileTheKeyGoes(t *testing.T) {
	for want, end := range map[string]func(*desk){
		LacksAgent:   func(d *desk) { d.signIn(newKey(t), wantJoin(d.code("win-2"), "anna")) },
		LacksMachine: func(d *desk) { d.answers(`{"want":"remove","machine":"win-2"}` + "\n") },
	} {
		work(t, nil, func(d *desk) {
			stand := d.signIn(d.agents["win-2"], wantStand)
			owner := d.ask(carryTo("win-2"))
			d.called(stand, 1)
			end(d)
			time.Sleep(lastWords)
			var a Answer
			if d.one(owner, &a); a.OK || !strings.HasPrefix(a.Why, "win-2 ") || a.Lacks != want {
				t.Errorf("%+v, want %s", a, want)
			}
		})
	}
}

func TestAJoinThatTheDiskDoesNotTake(t *testing.T) {
	work(t, nil, func(d *desk) {
		agent, _ := d.report(wantReport)
		secret, path := d.code("win-2"), d.pins.path
		d.pins.path = filepath.Join(filepath.Dir(path), "gone", pinsName)
		p := d.signIn(newKey(t), wantJoin(secret, "anna"))
		p.refused("could not write")
		if strings.Contains(p.text(), "gone") {
			t.Errorf("a stranger learns %q", p.text())
		}
		if said := fmt.Sprint(d.said()); !strings.Contains(said, "gone") {
			t.Errorf("the log has only %s", said)
		}
		if agent.ended() {
			t.Error("the machine has lost its old key, and has no new one")
		}

		// The code is used up all the same.
		d.pins.path = path
		d.signIn(newKey(t), wantJoin(secret, "anna")).refused(wasUsed)
	})
}

func TestARestartEndsTheCode(t *testing.T) {
	var secret, dir string
	work(t, func(o *Options) { dir = o.Folder }, func(d *desk) {
		secret = d.code("win-3")
		files, err := os.ReadDir(dir)
		must(t, err)
		for _, f := range files { // it is only in memory, not even its hash is written
			b, err := os.ReadFile(filepath.Join(dir, f.Name()))
			must(t, err)
			if s := string(b); strings.Contains(s, "win-3") || strings.Contains(s, secret) {
				t.Errorf("%s knows of the code", f.Name())
			}
		}
	})
	work(t, nil, func(d *desk) {
		if p := d.signIn(newKey(t), wantJoin(secret, "anna")); !p.ended() || p.text() != "" {
			t.Errorf("a stranger gets %q", p.text())
		}
	})
}

func TestWhatTheOwnerAsks(t *testing.T) {
	work(t, nil, func(d *desk) {
		for line, why := range map[string]string{
			"nonsense\n":                     "not what the door expects",
			"{}\n":                           `"code"`,
			`{"want":"speed"}` + "\n":        "machine",
			`{"want":"test"}` + "\n":         `"speed"`,
			`{"want":"code"}` + "\n":         "machine",
			`{"want":"carry"}` + "\n":        "machine",
			`{"want":"remove"}` + "\n":       "machine",
			`{"want":"end"}` + "\n":          "machine",
			strings.Repeat("x", 2000):        "longer than",
			carryTo("win-2"):                 "win-2",
			carryTo("win-9"):                 "win-9",
			`{"want":"report"}` + "\nmore\n": `"report"`,
			`{"want":"stand"}` + "\nmore\n":  `"stand"`,
		} {
			if a := d.answers(line); a.OK || !strings.Contains(a.Why, why) {
				t.Errorf("%.40q: %+v, want %q", line, a, why)
			}
		}
		at := time.Now()
		silent := d.ask("{")
		<-silent.over
		if took := silent.at.Sub(at); took != 10*time.Second {
			t.Errorf("a silent one is cut after %s", took)
		}

		who := func() string {
			t.Helper()
			a := d.answers(`{"want":"who"}` + "\n")
			var s []string
			for _, m := range a.Machines {
				if m.Since.IsZero() {
					t.Errorf("%s has no time", m.Machine)
				}
				s = append(s, fmt.Sprint(m.Machine, m.User, m.Reports, m.Stands, m.Carries))
			}
			return strings.Join(s, "; ")
		}
		if got := who(); got != "win-20 false 0; linux-20 false 0" {
			t.Errorf("nobody is there: %q", got)
		}
		d.report(wantReport)
		stand := d.signIn(d.agents["win-2"], wantStand)
		d.carried(stand)
		d.signIn(newKey(t), wantJoin(d.code("win-3"), "Anna Müller"))
		if got := who(); got != "win-21 true 1; linux-20 false 0; win-3Anna Müller0 false 0" {
			t.Errorf("who says %q", got)
		}
	})
}

func TestRemove(t *testing.T) {
	const remove = `{"want":"remove","machine":"win-2"}` + "\n"
	work(t, nil, func(d *desk) {
		agent, inside := d.report(wantReport)
		stand := d.signIn(d.agents["win-2"], wantStand)
		owner, carried := d.carried(stand)
		secret := d.code("win-2")
		at := time.Now()
		if a := d.answers(remove); !a.OK {
			t.Errorf("%+v", a)
		}
		for i, p := range []*peer{agent, inside, stand, owner, carried} {
			if !p.ended() || p.at.Sub(at) > time.Second {
				t.Errorf("connection %d goes on", i)
			}
		}
		if p := d.signIn(d.agents["win-2"], wantReport); !p.ended() || p.text() != "" {
			t.Errorf("the key still gets %q", p.text())
		}
		d.signIn(d.agents["linux-2"], wantJoin(secret, "anna")).refused(notValid)
		_, read, err := openFolder(filepath.Dir(d.pins.path))
		if err != nil || len(read.list) != 1 || read.list[0].Machine != "linux-2" {
			t.Errorf("on the disk: %+v, %v", read.list, err)
		}
		if a := d.answers(remove); !a.OK { // so that the command can be typed again
			t.Errorf("again: %+v", a)
		}
	})
}

// The machine is tested and opens: whoever still has the code comes too late. All that has joined stays as it is.
func TestTheEndOfACode(t *testing.T) {
	end := func(d *desk, machine string) {
		t.Helper()
		if a := d.answers(`{"want":"end","machine":"` + machine + `"}` + "\n"); !a.OK {
			t.Errorf("%s: %+v", machine, a)
		}
	}
	work(t, nil, func(d *desk) {
		agent, _ := d.report(wantReport)
		k := newKey(t)
		secret := d.code("win-2")
		end(d, "win-3") // another one
		if got := d.signIn(k, wantCheck(secret)).text(); !strings.Contains(got, `"ok":true`) {
			t.Errorf("the code of another machine has ended: %q", got)
		}
		end(d, "win-2")
		if p := d.signIn(k, wantJoin(secret, "anna")); !p.ended() || p.text() != "" {
			t.Errorf("a stranger gets %q", p.text())
		}
		d.signIn(d.agents["win-2"], wantJoin(secret, "anna")).refused(notValid)
		if agent.ended() || len(d.pins.list) != 2 || d.pins.machine(k.Fingerprint()) != "" {
			t.Errorf("the agent was cut: %v, the keys are %+v", agent.ended(), d.pins.list)
		}
		end(d, "win-2") // so that the command can be typed again

		// Who comes second with one that was used still hears that.
		secret = d.code("win-3")
		d.signIn(k, wantJoin(secret, "anna"))
		end(d, "win-3")
		d.signIn(newKey(t), wantJoin(secret, "anna")).refused(wasUsed)
	})
}

// Otherwise the one who ends the code would not hear of a computer that is just joining with it.
func TestTheEndOfACodeWaitsForAJoin(t *testing.T) {
	d := &Door{code: &code{machine: "win-2"}}
	d.change.Lock() // as take does
	done := make(chan struct{})
	go func() { d.endCode("win-2"); close(done) }()
	select {
	case <-done:
		t.Error("it does not wait")
	case <-time.After(50 * time.Millisecond):
	}
	d.change.Unlock()
	if <-done; d.code != nil {
		t.Error("the code is still there")
	}
}
