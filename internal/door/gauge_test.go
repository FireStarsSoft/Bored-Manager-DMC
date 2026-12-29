package door

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
)

const (
	wantGauge = `{"want":"gauge","key":"k1"}` + "\n"
	keySaid   = `{"t":"gauge","b":{"key":"k1"}}` + "\n"
	yes       = `{"t":"answer","b":{"code":0}}` + "\n"
)

// gaugeOf is the agent of win-2 up to the answer of the door, and the controller that has said yes.
func (d *desk) gaugeOf() (agent wire16, inside *peer) {
	d.Helper()
	t := d.tls(d.agents["win-2"])
	if _, err := io.WriteString(t, wantGauge); err != nil {
		d.Fatal(err)
	}
	synctest.Wait()
	if name := <-d.names; name != "win-2" {
		d.Errorf("the door says that this is %q", name)
	}
	inside = <-d.inside
	if got := inside.text(); got != keySaid {
		d.Fatalf("the controller hears %q", got)
	}
	inside.say(yes)
	if line, _, err := firstLine(t); err != nil || string(line)+"\n" != welcome {
		d.Fatalf("the answer is %q, %v", line, err)
	}
	return wire16{t}, inside
}

type gaugeEnd struct {
	b    speed.Both
	err  error
	took time.Duration
}

func gaugeWith(c wire16) <-chan gaugeEnd {
	out, began := make(chan gaugeEnd, 1), time.Now()
	go func() {
		b, _, err := speed.Gauge(context.Background(), c, func() { c.NetConn().Close() }, speed.GaugeBytes)
		c.NetConn().Close()
		out <- gaugeEnd{b, err, time.Since(began)}
	}()
	return out
}

func TestTheDoorMeasures(t *testing.T) {
	work(t, nil, func(d *desk) {
		c, inside := d.gaugeOf()
		done := gaugeWith(c)
		time.Sleep(300 * time.Millisecond)
		if a := d.answers(speedOf("win-2")); a.OK || a.Lacks != LacksTime {
			t.Errorf("a speedtest at the same time: %+v", a)
		}
		if a := d.answers(`{"want":"who"}` + "\n"); a.Machines[0].Reports != 0 || a.Machines[0].Carries != 0 {
			t.Errorf("it counts as something else: %+v", a.Machines[0])
		}
		got := <-done
		if to, back := got.b.To.Rate().Bits, got.b.Back.Rate().Bits; got.err != nil || to < 11e6 || to > 15e6 || back < 9e6 || back > 15e6 { // wire16 also takes its time to read what is short
			t.Errorf("%+v: %d, %d", got, to, back)
		}
		if text := inside.text(); text != keySaid+`{"t":"gauged","b":{}}`+"\n" || !inside.ended() {
			t.Errorf("the controller has heard %q, ended: %v", text, inside.ended())
		}
		// The door does not rest after it.
		stand := d.lives()
		d.ask(speedOf("win-2"))
		d.measures(stand, 1)
		d.signIn(d.agents["win-2"], wantGauge).refused("measured just now")
	})
}

func TestTheDoorDoesNotMeasure(t *testing.T) {
	work(t, nil, func(d *desk) {
		p := d.signIn(d.agents["win-2"], wantGauge)
		inside := <-d.inside
		inside.say(`{"t":"answer","b":{"code":75,"reason":"nobody waits for this key"}}` + "\n")
		p.refused("the controller says: nobody waits for this key")
		if !inside.ended() {
			t.Error("the connection to the controller stays")
		}
		d.gone(errors.New("no socket"))
		d.signIn(d.agents["win-2"], wantGauge).refused("the controller does not answer")
		d.gone(nil)
		d.signIn(newKey(t), wantGauge).conn.Close()
		// It has given the place back each time.
		d.gaugeOf()
	})
	// The controller has another seat to give in the moment in which it says yes, and the agent has not even read that.
	work(t, nil, func(d *desk) {
		c := d.tls(d.agents["win-2"])
		io.WriteString(c, wantGauge)
		synctest.Wait()
		inside := <-d.inside
		inside.say(yes + `{"t":"gauge-stop","b":{}}` + "\n")
		synctest.Wait()
		if text := inside.text(); !strings.Contains(text, `"t":"gauged","b":{"why":`) || !inside.ended() {
			t.Errorf("%q", text)
		}
		c.SetReadDeadline(time.Now().Add(time.Second))
		if b, _ := io.ReadAll(c); strings.Contains(string(b), `"ok":false`) {
			t.Errorf("after a yes the agent hears %q", b)
		}
	})
	// A controller that says nothing, and one that is gone.
	work(t, nil, func(d *desk) {
		p := d.signIn(d.agents["win-2"], wantGauge)
		<-d.inside
		time.Sleep(speed.GaugeTime + time.Millisecond)
		p.refused("the controller does not answer")
		p = d.signIn(d.agents["win-2"], wantGauge)
		(<-d.inside).conn.Close()
		p.refused("the controller does not answer")
	})
	// An agent that comes again and again.
	work(t, nil, func(d *desk) {
		for range DefaultLimits().SignIns {
			p := d.signIn(d.agents["win-2"], wantGauge)
			(<-d.inside).conn.Close()
			p.refused("the controller does not answer")
		}
		d.signIn(d.agents["win-2"], wantGauge).refused("Try again in a minute")
	})
}

// Whoever ends it, no byte goes on after that.
func TestTheDoorStopsMeasuring(t *testing.T) {
	for name, stop := range map[string]func(d *desk, inside *peer){
		"the controller says so": func(_ *desk, inside *peer) { inside.say(`{"t":"gauge-stop","b":{}}` + "\n") },
		"the controller is gone": func(_ *desk, inside *peer) { inside.conn.Close() },
		"the machine is removed": func(d *desk, _ *peer) { d.answers(`{"want":"remove","machine":"win-2"}` + "\n") },
		"the door stops":         func(d *desk, _ *peer) { d.stop() },
	} {
		work(t, nil, func(d *desk) {
			c, inside := d.gaugeOf()
			done := gaugeWith(c)
			time.Sleep(300 * time.Millisecond)
			stop(d, inside)
			if got := <-done; got.err == nil || got.took > 350*time.Millisecond {
				t.Errorf("%s: %+v", name, got)
			}
			if !inside.ended() {
				t.Errorf("%s: the connection to the controller stays", name)
			}
			if name == "the controller says so" && !strings.HasSuffix(inside.text(), `{"t":"gauged","b":{"why":"the line was cut"}}`+"\n") {
				t.Errorf("%q", inside.text())
			}
		})
	}
	// An agent that never says anything after the yes.
	work(t, nil, func(d *desk) {
		_, inside := d.gaugeOf()
		time.Sleep(speed.GaugeTime + time.Millisecond)
		if text := inside.text(); !strings.Contains(text, `"why":"it took too long"`) || !inside.ended() {
			t.Errorf("%q", text)
		}
	})
}
