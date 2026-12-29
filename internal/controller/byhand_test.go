package controller

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/board"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// byHand asks for the place as dmc speedtest does.
func byHand(p *peer, to string, force bool) wire.Answer {
	p.t.Helper()
	return p.call(wire.KindGauge, wire.Gauge{To: to, Force: force})
}

func TestSomebodyTypesAMeasurement(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		c := w.command("s", "win-1")
		for what, g := range map[string]wire.Gauge{"with a job": {To: "linux-1", Job: "j1"}, "only force": {Force: true}} {
			if a := c.call(wire.KindGauge, g); a.Code != 2 {
				t.Errorf("%s: %+v", what, a)
			}
		}
		if a := w.agents["linux-1"].call(wire.KindGauge, wire.Gauge{To: "linux-1"}); a.Code != 2 {
			t.Errorf("an agent: %+v", a)
		}
		ci := w.enter(wire.Gate{Role: wire.CI, Machine: "win-1"}, hello("win-1"))
		ci.expect(wire.KindWelcome)
		for _, g := range []wire.Gauge{{To: "linux-1"}, {Job: "j1", Force: true}} { // dmc speedtest takes this for no old controller
			if a := ci.call(wire.KindGauge, g); a.Code != 2 || a.Reason != "the role ci may not have a line measured by hand" {
				t.Errorf("CI: %+v", a)
			}
		}
		if a := byHand(c, "linux-9", false); a.Code != 3 || a.Reason != "there is no machine linux-9" {
			t.Errorf("%+v", a)
		}
		w.free("nobody has the place", "lab-1", true)
	})

	// Both lines at once: that of the door, and that between the two computers.
	gaugeWork(t, func(o *Options) { o.Conf.SpeedOff = true }, func(w *crew) {
		c := w.command("s", "win-1")
		for range 2 { // neither the half hour nor the configuration stops a person
			if a := byHand(c, "linux-1", false); a.Code != 0 || a.To != "linux-1" || a.There != wire.ThereDmc {
				t.Fatalf("%+v", a)
			}
			if a := byHand(w.command("o", "win-1"), "lab-1", true); a.Code != 75 {
				t.Errorf("two at once: %+v", a)
			}
			if a := c.call(wire.KindGauged, wire.Gauged{To: "lab-1", Bits: 5, Back: 5}); a.Code != 75 {
				t.Errorf("another line: %+v", a)
			}
			if a := c.call(wire.KindGauged, wire.Gauged{To: "linux-1", Door: &wire.Both{Bits: 5}}); a.Code != 2 {
				t.Errorf("half a speed: %+v", a)
			}
			c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 170e6, Back: 160e6, Door: &wire.Both{Bits: 299e6, Back: 390e6}})
		}
		if s := w.knows("win-1", "linux-1"); s.Bits != 170e6 || s.Back != 160e6 || s.Job != "" || !s.At.Equal(time.Now()) {
			t.Errorf("%+v", s)
		}
		if s := w.knows("linux-1", ""); s.Bits != 299e6 || s.Back != 390e6 || !s.At.Equal(time.Now()) {
			t.Errorf("%+v", s)
		}
		// Only that of the door, or nothing: what was known of the other one stays, and the place is free.
		for _, g := range []wire.Gauged{{Door: &wire.Both{Bits: 1, Back: 2}}, {}} {
			byHand(c, "linux-1", false)
			c.good(wire.KindGauged, g)
		}
		if s, d := w.knows("win-1", "linux-1"), w.knows("linux-1", ""); s.Bits != 170e6 || s.Why != "" || d.Bits != 1 {
			t.Errorf("%+v, %+v", s, d)
		}
		if a := byHand(c, "lab-1", false); a.Code != 0 {
			t.Errorf("the place is not free: %+v", a)
		}
	})

	// The computer where it is typed: that is its line to the controller.
	gaugeWork(t, nil, func(w *crew) {
		c := w.command("s", "win-1")
		if a := byHand(c, "win-1", false); a.Code != 0 || a.To != "" || a.There != "" {
			t.Fatalf("%+v", a)
		}
		c.good(wire.KindGauged, wire.Gauged{Bits: 7, Back: 8})
		if s := w.knows("win-1", ""); s.Bits != 7 || s.Back != 8 {
			t.Errorf("%+v", s)
		}
	})
	// A machine inside it has another ssh, so what that one gets is no figure of the computer, and does not keep its agent from measuring.
	gaugeWork(t, nil, func(w *crew) {
		c := w.command("s", "win-1/wsl")
		if a := byHand(c, "win-1", false); a.Code != 0 || a.To != "" || a.There != "" {
			t.Fatalf("%+v", a)
		}
		c.good(wire.KindGauged, wire.Gauged{Bits: 7, Back: 8})
		if s := w.knows("win-1", ""); s.Known() {
			t.Errorf("%+v", s)
		}
		if s := w.knows("win-1/wsl", ""); s.Bits != 7 || s.Back != 8 {
			t.Errorf("%+v", s)
		}
		w.free("after one from a machine inside it", "win-1", true)
	})
	gaugeWork(t, nil, func(w *crew) {
		if a := byHand(w.command("s", "lab-1"), "win-1/wsl", false); a.Code != 0 || a.To != "win-1" {
			t.Errorf("a machine inside another one: %+v", a)
		}
	})
}

// Somebody has stopped dmc speedtest in the middle, and it is still there: others get the place all the same.
func TestAMeasurementByHandThatSaysNothing(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		c := w.command("s", "win-1")
		if a := byHand(c, "linux-1", true); a.Code != 0 {
			t.Fatalf("%+v", a)
		}
		w.pass(60 * time.Second)
		c.good(wire.KindRead, wire.Read{What: "machines"}) // its connection is alive
		w.pass(55 * time.Second)
		w.free("so soon", "lab-1", false)
		w.pass(10 * time.Second)
		w.free("then", "lab-1", true)
		if r := c.call(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 5, Back: 5}); r.Code != 75 {
			t.Errorf("so late: %+v", r)
		}
	})
}

// Without its agent nobody knows what is at the other end, and nothing is said about the line.
func TestAMeasurementWithoutTheAgentThere(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		w.seat("a", "lab-1", "linux-1")
		w.agents["linux-1"].Close()
		c := w.command("s", "win-1")
		for _, force := range []bool{false, true} {
			if a := byHand(c, "linux-1", force); a.Code != 69 || a.Reason != "no agent is connected on linux-1" {
				t.Errorf("force %v: %+v", force, a)
			}
		}
		w.free("nobody has the place", "win-1", true)
		if s := w.knows("win-1", "linux-1"); s != (board.Speed{}) {
			t.Errorf("%+v", s)
		}
	})
	gaugeWork(t, nil, func(w *crew) { // its own line needs no agent
		w.agents["linux-1"].Close()
		if a := byHand(w.command("s", "linux-1"), "linux-1", false); a.Code != 0 {
			t.Errorf("%+v", a)
		}
	})
}

func TestAMeasurementBesideAJob(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		_, id := w.seat("a", "lab-1", "linux-1")
		c := w.command("s", "win-1")
		if a := byHand(c, "linux-1", false); a.Code != 75 || a.Reason != id+" has a seat on one of the two computers" {
			t.Errorf("%+v", a)
		}
		if a := byHand(c, "linux-1", true); a.Code != 0 {
			t.Fatalf("with force: %+v", a)
		}
		w.seat("b", "win-1", "win-1")
		if c.stopped() {
			t.Error("a new seat has stopped it, although it has force")
		}
	})
	gaugeWork(t, nil, func(w *crew) {
		c := w.command("s", "win-1")
		byHand(c, "linux-1", false)
		w.seat("b", "lab-1", "linux-1")
		if !c.stopped() {
			t.Error("a new seat has not stopped it")
		}
		c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Why: "the line was cut"})
		if s := w.knows("win-1", "linux-1"); s != (board.Speed{Speed: s.Speed}) || s.Why != "" {
			t.Errorf("%+v", s)
		}
	})
	// Its connection is cut. The door may go on for longer than an agent does.
	gaugeWork(t, nil, func(w *crew) {
		c := w.command("s", "win-1")
		byHand(c, "linux-1", false)
		c.Close()
		w.pass(55 * time.Second)
		w.free("so soon", "lab-1", false)
		w.pass(10 * time.Second)
		w.free("then", "lab-1", true)
	})
}

// Its connection drops for a moment. The command asks again when it has not heard the yes, and each loss has a time of its own.
func TestAMeasurementByHandComesBack(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		c := w.command("s", "win-1")
		first := byHand(c, "linux-1", false)
		c.Close()
		c = w.command("s", "win-1")
		if a := byHand(c, "linux-1", false); a.Code != 0 || a.There != first.There || a.To != first.To || a.To != "linux-1" {
			t.Errorf("%+v, and before %+v", a, first)
		}
		if a := byHand(c, "lab-1", false); a.Code != 75 {
			t.Errorf("another line: %+v", a)
		}
		if a := byHand(w.command("o", "win-1"), "linux-1", false); a.Code != 75 {
			t.Errorf("another command: %+v", a)
		}
		c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 7, Back: 8})
		w.free("then", "lab-1", true)
	})
	// A job has got a seat meanwhile. The command hears that it has to stop, and so ends it as every other one.
	gaugeWork(t, nil, func(w *crew) {
		c := w.command("s", "win-1")
		byHand(c, "linux-1", false)
		c.Close()
		synctest.Wait()
		w.seat("b", "lab-1", "linux-1")
		c = w.command("s", "win-1")
		if a := byHand(c, "linux-1", false); a.Code != 0 || !c.stopped() {
			t.Errorf("%+v", a)
		}
		c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Why: "the line was cut"})
		w.free("then", "lab-1", true)
	})
	gaugeWork(t, nil, func(w *crew) {
		c := w.command("s", "win-1")
		byHand(c, "linux-1", false)
		c.Close()
		w.pass(50 * time.Second)
		c = w.command("s", "win-1")
		w.pass(5 * time.Second)
		c.Close()
		w.pass(55 * time.Second)
		w.free("so soon", "lab-1", false)
		w.pass(10 * time.Second)
		w.free("then", "lab-1", true)
	})
}
