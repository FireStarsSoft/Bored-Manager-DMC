package door

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/speed"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

func speedOf(machine string) string { return `{"want":"speed","machine":"` + machine + `"}` + "\n" }

func wantSpeed(token string) string { return `{"want":"speed","token":"` + token + `"}` + "\n" }

// lives is an agent of win-2 that stands and says so, until the test is over.
func (d *desk) lives() *peer {
	d.Helper()
	p := d.signIn(d.agents["win-2"], wantStand)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for err := error(nil); err == nil; {
			select {
			case <-time.After(30 * time.Second):
				_, err = io.WriteString(p.conn, ping)
			case <-d.Context().Done():
				return
			}
		}
	}()
	d.Cleanup(func() { <-ended })
	return p
}

// measures returns the last of so many calls for a measurement that an agent has got.
func (d *desk) measures(stand *peer, n int) (l wire.DoorLine) {
	d.Helper()
	many := 0
	for line := range strings.Lines(stand.text()) {
		var one wire.DoorLine
		if err := json.Unmarshal([]byte(line), &one); err != nil {
			d.Fatal(err)
		}
		if one.Do == wire.DoSpeed {
			many, l = many+1, one
		}
	}
	if many != n || len(l.Token) < 22 || l.Way != []string{wire.WayFrom, wire.WayTo}[n%2] {
		d.Fatalf("%d calls, want %d; the last: %+v", many, n, l)
	}
	return l
}

// wire16 is the connection of an agent over a line of 16 kB in each 10 ms, which is some 13 Mbit/s.
type wire16 struct{ *tls.Conn }

func (w wire16) Read(b []byte) (int, error) {
	time.Sleep(10 * time.Millisecond)
	return w.Conn.Read(b)
}

func (w wire16) Write(b []byte) (n int, err error) {
	for n < len(b) && err == nil {
		time.Sleep(10 * time.Millisecond)
		var k int
		k, err = w.Conn.Write(b[n:min(n+16<<10, len(b))])
		n += k
	}
	return n, err
}

// comes is the agent of win-2 that comes with a token, up to the answer of the door.
func (d *desk) comes(token string) wire16 {
	d.Helper()
	t := d.tls(d.agents["win-2"])
	if _, err := io.WriteString(t, wantSpeed(token)); err != nil {
		d.Fatal(err)
	}
	if line, _, err := firstLine(t); err != nil || string(line)+"\n" != welcome {
		d.Fatalf("the answer is %q, %v", line, err)
	}
	return wire16{t}
}

// whole is what an agent does for a measurement whose first call is number n.
func (d *desk) whole(stand *peer, n int) {
	d.Helper()
	to := d.comes(d.measures(stand, n).Token)
	if err := speed.Echo(to); err != nil {
		d.Fatal(err)
	}
	speed.Take(to, speed.Bytes)
	to.NetConn().Close()
	from := d.comes(d.measures(stand, n+1).Token)
	speed.Give(from, speed.Bytes)
	from.NetConn().Close()
}

// last reads what an owner has got: first a yes, when it had begun, and then this.
func (d *desk) last(p *peer, began bool) (a Answer) {
	d.Helper()
	text := p.text()
	if began != strings.HasPrefix(text, ownerOK) || strings.Count(text, "\n") != map[bool]int{true: 2, false: 1}[began] {
		d.Fatalf("the owner has got %q", text)
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(text, ownerOK)), &a); err != nil {
		d.Fatal(err)
	}
	return a
}

func TestSpeed(t *testing.T) {
	work(t, nil, func(d *desk) {
		stand := d.lives()
		owner := d.ask(speedOf("win-2"))
		if owner.text() != "" {
			t.Errorf("before the agent has come, the owner has %q", owner.text())
		}
		began := time.Now()
		d.whole(stand, 1)
		a := d.last(owner, true)
		r := a.Speed
		if !a.OK || r == nil || r.Format != 1 || r.Machine != "win-2" || r.Streams != 1 || r.RoundTrip < 10000 || r.RoundTrip > 21000 ||
			r.To.Bits < 12e6 || r.To.Bits > 14e6 || r.From.Bits < 12e6 || r.From.Bits > 14e6 || time.Since(began) > 18*time.Second {
			t.Errorf("after %s: %+v, %+v", time.Since(began), a, r)
		}
		if !owner.ended() {
			time.Sleep(lastWords)
			if !owner.ended() {
				t.Error("the door leaves the connection of the owner open")
			}
		}

		// It rests, for every machine.
		d.signIn(d.agents["linux-2"], wantStand)
		for _, machine := range []string{"win-2", "linux-2"} {
			if a := d.answers(speedOf(machine)); a.OK || a.Lacks != LacksTime || !strings.Contains(a.Why, "Try again in ") {
				t.Errorf("%s: %+v", machine, a)
			}
		}
		time.Sleep(54 * time.Second)
		if a := d.answers(speedOf("win-2")); a.OK || a.Lacks != LacksTime {
			t.Errorf("before a minute is over: %+v", a)
		}
		time.Sleep(5 * time.Second)
		d.ask(speedOf("win-2"))
		d.measures(stand, 3)
	})
}

func TestWhyTheSpeedIsNotMeasured(t *testing.T) {
	work(t, nil, func(d *desk) {
		no := func(what, line, why, lacks string) {
			t.Helper()
			if a := d.answers(line); a.OK || !strings.Contains(a.Why, why) || a.Lacks != lacks {
				t.Errorf("%s: %+v", what, a)
			}
		}
		busy := strings.Replace(speedOf("win-2"), "}", `,"busy":true}`, 1)
		no("another machine", speedOf("linux-9"), "no machine with the name linux-9 has joined at the door", LacksMachine)
		no("another machine with a job", strings.Replace(busy, "win-2", "linux-9", 1), "linux-9 has joined", LacksMachine)
		no("no agent", speedOf("win-2"), "no agent of win-2 waits at the door", LacksAgent)
		no("a job", busy, "a job has a seat on win-2", LacksTime)

		stand := d.lives()
		waits := d.ask(speedOf("win-2"))
		time.Sleep(10 * time.Second)
		if a := d.last(waits, false); a.OK || !strings.Contains(a.Why, "has not come within 10s") || a.Lacks != LacksAgent {
			t.Errorf("it does not come: %+v", a)
		}
		for n, c := range []struct{ says, why, lacks string }{
			{wire.NoSpeed, "win-2 says: " + wire.NoSpeed, LacksSpeed},
			{wire.NoMore, "win-2 says: " + wire.NoMore, LacksTime},
			{"this version of dmc-agent cannot measure the speed yet", "the agent there is too old. win-2 says: ", LacksAgent},
			{wire.NoIdea + `does not know what "speed" is`, "the agent there is too old. win-2 says: ", LacksAgent},
			{"no", "win-2 says: no", ""},
		} {
			owner := d.ask(speedOf("win-2")) // the door does not rest, because nothing was measured
			l := d.lastCall(stand)
			b, _ := json.Marshal(wire.DoorLine{No: c.says, Token: l.Token})
			stand.say(string(b) + "\n")
			if a := d.last(owner, false); a.OK || !strings.HasPrefix(a.Why, c.why) || a.Lacks != c.lacks {
				t.Errorf("number %d: %+v", n, a)
			}
		}

		// One at a time.
		owner := d.ask(speedOf("win-2"))
		synctest.Wait() // until this one has the place
		no("while it is measured", speedOf("win-2"), "the speed of win-2 is measured just now", LacksTime)
		if owner.text() != "" {
			t.Errorf("the first one has got %q", owner.text())
		}
	})
}

// lastCall is the last call, whatever it is for.
func (d *desk) lastCall(stand *peer) (l wire.DoorLine) {
	d.Helper()
	for line := range strings.Lines(stand.text()) {
		var one wire.DoorLine
		if json.Unmarshal([]byte(line), &one); one.Do != "" {
			l = one
		}
	}
	return l
}

func TestTheTokenOfAMeasurement(t *testing.T) {
	work(t, nil, func(d *desk) {
		const nobody = "nobody waits for this token"
		stand := d.signIn(d.agents["win-2"], wantStand)
		sign := func(k pin.Key, text string) *peer { return d.signIn(k, text) }
		sign(d.agents["win-2"], wantSpeed("MADEUPMADEUPMADEUPMADEUP22")).refused(nobody)
		sign(d.agents["win-2"], wantSpeed("")).refused(nobody)

		carried := d.ask(carryTo("win-2"))
		sign(d.agents["win-2"], wantSpeed(d.called(stand, 1))).refused(nobody) // it was for something else
		carried.conn.Close()

		owner := d.ask(speedOf("win-2"))
		token := d.measures(stand, 1).Token
		sign(d.agents["linux-2"], wantSpeed(token)).refused(nobody)
		sign(d.agents["win-2"], wantCarry(token)).refused(nobody)
		c := d.comes(token)
		sign(d.agents["win-2"], wantSpeed(token)).refused(nobody)
		c.NetConn().Close()
		if a := d.last(owner, true); a.OK || a.Lacks != LacksAgent || !strings.Contains(a.Why, "the speed to win-2 was not measured") {
			t.Errorf("%+v", a)
		}
		sign(d.agents["win-2"], wantSpeed(token)).refused(nobody)
	})
}

// A measurement is none of the connections that are carried, and takes no place of theirs.
func TestSpeedBesideSSH(t *testing.T) {
	work(t, func(o *Options) { o.Limits.Carries, o.Limits.AllCarries = 1, 1 }, func(d *desk) {
		stand := d.signIn(d.agents["win-2"], wantStand)
		d.carried(stand)
		d.ask(speedOf("win-2"))
		d.measures(stand, 1)
		if m := d.answers(`{"want":"who"}` + "\n").Machines[0]; m.Carries != 1 {
			t.Errorf("%+v", m)
		}
	})
	work(t, func(o *Options) { o.Limits.Carries, o.Limits.AllCarries = 1, 1 }, func(d *desk) {
		stand := d.signIn(d.agents["win-2"], wantStand)
		d.ask(speedOf("win-2"))
		d.measures(stand, 1)
		d.carried(stand)
	})
}

// Whoever goes in the middle, the measurement ends, and the next one is possible after the rest.
func TestAMeasurementIsCut(t *testing.T) {
	work(t, nil, func(d *desk) {
		stand := d.lives()
		begin := func() (owner *peer, over chan time.Duration) {
			t.Helper()
			owner = d.ask(speedOf("win-2"))
			if d.lastCall(stand).Way != wire.WayTo {
				t.Fatalf("no call: %q", stand.text())
			}
			c := d.comes(d.lastCall(stand).Token)
			over = make(chan time.Duration, 1)
			began := time.Now()
			go func() { // it takes all, and never says what it has got
				speed.Echo(c)
				for err := error(nil); err == nil; {
					_, err = c.Read(make([]byte, 16<<10))
				}
				over <- time.Since(began)
				c.NetConn().Close()
			}()
			time.Sleep(3 * time.Second)
			return owner, over
		}
		is := func(what string, got, want time.Duration) {
			t.Helper()
			if got < want-100*time.Millisecond || got > want+300*time.Millisecond {
				t.Errorf("%s: it was cut after %s", what, got)
			}
			time.Sleep(time.Minute)
		}
		owner, over := begin()
		owner.conn.Close()
		is("the owner goes", <-over, 3*time.Second)

		owner, over = begin()
		is("the agent does not say what it has got", <-over, speed.Time)
		if a := d.last(owner, true); a.OK || a.Lacks != LacksAgent || !strings.Contains(a.Why, "did not end within 13s") {
			t.Errorf("%+v", a)
		}

		// The agent gives on after it was measured. That does no harm to the result.
		owner = d.ask(speedOf("win-2"))
		to := d.comes(d.lastCall(stand).Token)
		speed.Echo(to)
		speed.Take(to, speed.Bytes)
		to.NetConn().Close()
		synctest.Wait()
		from := d.comes(d.lastCall(stand).Token)
		began := time.Now()
		go io.Copy(io.Discard, from.Conn)
		for err := error(nil); err == nil; {
			_, err = from.Write(make([]byte, 16<<10))
		}
		took := time.Since(began)
		if a := d.last(owner, true); !a.OK || a.Speed.From.Bits < 12e6 {
			t.Errorf("%+v", a)
		}
		is("the agent does not stop", took, speed.Time)

		owner, over = begin()
		if a := d.answers(`{"want":"remove","machine":"win-2"}` + "\n"); !a.OK {
			t.Fatalf("%+v", a)
		}
		if took := <-over; took > 3100*time.Millisecond {
			t.Errorf("the machine is removed: it was cut after %s", took)
		}
		if a := d.last(owner, true); a.OK {
			t.Errorf("%+v", a)
		}
	})
}
