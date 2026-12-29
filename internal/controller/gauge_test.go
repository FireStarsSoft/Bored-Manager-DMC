package controller

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/board"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// gaugeWork runs f beside a controller with all its agents. change, when it is there, changes the configuration.
func gaugeWork(t *testing.T, change func(o *Options), f func(w *crew)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		d := start(t, &folder{}, change)
		defer d.close()
		f(d.staff())
	})
}

// may asks as the agent of a machine. key is empty when it is not now.
func (w *crew) may(machine string) (key string) {
	w.Helper()
	a := w.agents[machine].call(wire.KindGauge, wire.Gauge{})
	if a.Code != 0 && a.Code != 75 || (a.Code == 0) != (a.Key != "") || (a.Code == 75) != (a.Reason != "") {
		w.Fatalf("%s: %+v", machine, a)
	}
	return a.Key
}

// free makes sure whether somebody else could measure now. That one does not use its key, and is not asked again within half an hour.
func (w *crew) free(what, machine string, want bool) {
	w.Helper()
	if got := w.may(machine) != ""; got != want {
		w.Errorf("%s: %s may measure: %v", what, machine, got)
	}
}

// second is the second connection of an agent, as the gateway makes it.
func (d *desk) second(machine, key string) *peer {
	p := d.dial()
	p.say(wire.KindGate, 0, wire.Gate{Role: wire.Agent, Machine: machine})
	p.say(wire.KindGauge, 0, wire.Gauge{Key: key})
	return p
}

// begins is second with a key that is good.
func (w *crew) begins(machine string) *peer {
	w.Helper()
	key := w.may(machine)
	if key == "" {
		w.Fatalf("%s may not measure", machine)
	}
	p := w.second(machine, key)
	if a := decode[wire.Answer](w.T, p.expect(wire.KindAnswer)); a.Code != 0 {
		w.Fatalf("%s: %+v", machine, a)
	}
	return p
}

// over is the end of a measurement, as the gateway says it.
func (p *peer) over(g wire.Gauged) {
	p.say(wire.KindGauged, 0, g)
	p.Close()
	synctest.Wait()
}

func (p *peer) stopped() bool {
	p.t.Helper()
	return len(p.hears(wire.KindGaugeStop)) > 0
}

var fast = wire.Gauged{Bits: 236e6, Back: 948e6}

// knows returns what the controller knows of a line.
func (d *desk) knows(from, to string) board.Speed {
	synctest.Wait()
	return d.now.Load().Live.Speeds[board.Way{From: from, To: to}]
}

// seat gets a seat on a machine that dmc run waits in. The runner has the name of the machine.
func (w *crew) seat(who, from, runner string) (*peer, string) {
	w.Helper()
	p := w.command(who, from)
	r := request("key of "+who, 1)
	r.Runner = runner
	a := p.good(wire.KindSubmit, r)
	if a.Seat == nil {
		w.Fatalf("no seat: %+v", a.Job)
	}
	return p, a.Job.ID
}

// later is an answer that may take some time.
type later struct {
	answer wire.Answer
	after  time.Duration
}

func (p *peer) asks(job string) <-chan later {
	out, began := make(chan later, 1), time.Now()
	go func() {
		a := p.call(wire.KindGauge, wire.Gauge{Job: job})
		out <- later{a, time.Since(began)}
	}()
	synctest.Wait()
	return out
}

func waits(c <-chan later) bool {
	synctest.Wait()
	return len(c) == 0
}

// marked tells whether the last list of seats has the mark for a job.
func marked(p *peer, job string) bool {
	p.t.Helper()
	lists := p.hears(wire.KindSeats)
	if len(lists) == 0 {
		return false
	}
	for _, s := range parse[wire.Seats](p.t, lists[len(lists)-1]).Seats {
		if s.ID == job {
			return s.Gauge
		}
	}
	return false
}

func TestAnAgentMeasures(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		g := w.begins("linux-1")
		w.free("while it measures", "lab-1", false)
		if g.stopped() {
			t.Error("it was stopped for nothing")
		}
		if w.pass(5 * time.Second); w.owner().queue().Machines[2].Lost {
			t.Error("the second connection has taken the place of the agent")
		}
		g.over(fast)
		w.free("after it", "lab-1", true)
		if s := w.knows("linux-1", ""); s.Bits != 0 {
			t.Errorf("before the agent has said it: %+v", s)
		}
		w.agents["linux-1"].good(wire.KindGauged, fast)
		if s := w.knows("linux-1", ""); s.Bits != 236e6 || s.Back != 948e6 || !s.At.Equal(time.Now()) || s.Why != "" || s.Job != "" {
			t.Errorf("%+v", s)
		}
		// The next one gives nothing. The numbers stay, with their age.
		time.Sleep(time.Minute)
		at := time.Now()
		w.agents["linux-1"].good(wire.KindGauged, wire.Gauged{Bits: 5e6, Back: 6e6, Ago: 1000, Why: "the line stood\x1b[31m still"})
		if s := w.knows("linux-1", ""); s.Bits != 5e6 || !s.At.Equal(at.Add(-time.Second)) || s.Why != "the line stood still" {
			t.Errorf("%+v", s)
		}
		w.agents["linux-1"].good(wire.KindGauged, wire.Gauged{Why: strings.Repeat("no", 100)})
		if s := w.knows("linux-1", ""); s.Bits != 5e6 || len([]rune(s.Why)) > 25 {
			t.Errorf("%+v", s)
		}
	})
}

func TestWhatMakesNoSense(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		a := w.agents["linux-1"]
		for _, g := range []wire.Gauged{{}, {Bits: 1}, {Back: 1}, {Bits: -1, Back: 5}, {Bits: 5, Back: -1}, {Bits: 2e12, Back: 5}, {Bits: 5, Back: 5, Ago: -1}, {Bits: 5, Back: 5, To: "lab-1"}} {
			if r := a.call(wire.KindGauged, g); r.Code != 2 {
				t.Errorf("%+v: %+v", g, r)
			}
		}
		for _, g := range []wire.Gauge{{Key: "x"}, {Job: "j1"}} {
			if r := a.call(wire.KindGauge, g); r.Code != 2 {
				t.Errorf("%+v: %+v", g, r)
			}
		}
		if s := w.knows("linux-1", ""); s != (board.Speed{}) {
			t.Errorf("%+v", s)
		}
		c := w.command("c", "win-1")
		for _, g := range []wire.Gauge{{}, {Key: "x"}} {
			if r := c.call(wire.KindGauge, g); r.Code != 2 {
				t.Errorf("a command, %+v: %+v", g, r)
			}
		}
		if r := c.call(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 5, Back: 5}); r.Code != 75 {
			t.Errorf("it has not asked: %+v", r)
		}
	})
}

func TestTwoAskAtOnce(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		for i, name := range []string{"linux-1", "lab-1"} {
			w.agents[name].say(wire.KindGauge, int64(1000+i), wire.Gauge{})
		}
		got := map[int]int{}
		for _, name := range []string{"linux-1", "lab-1"} {
			for _, b := range w.agents[name].hears(wire.KindAnswer) {
				got[parse[wire.Answer](t, b).Code]++
			}
		}
		if got[0] != 1 || got[75] != 1 {
			t.Errorf("%v", got)
		}
	})
}

// A line does not begin again within half an hour, whatever became of the last time.
func TestHalfAnHour(t *testing.T) {
	for name, does := range map[string]func(w *crew, key string){
		"it was measured":       func(w *crew, key string) { w.second("linux-1", key).over(fast) },
		"it gave nothing":       func(w *crew, key string) { w.second("linux-1", key).over(wire.Gauged{Why: "it took too long"}) },
		"the key was not used":  func(*crew, string) {},
		"the gateway was ended": func(w *crew, key string) { w.second("linux-1", key).Close() },
	} {
		gaugeWork(t, nil, func(w *crew) {
			does(w, w.may("linux-1"))
			w.pass(29*time.Minute + 50*time.Second)
			w.free(name+", before", "linux-1", false)
			w.pass(10 * time.Second)
			w.free(name+", after", "linux-1", true)
		})
	}
	// The controller starts again: the agent says what it knows, and with it when that was.
	gaugeWork(t, nil, func(w *crew) {
		w.agents["linux-1"].good(wire.KindGauged, wire.Gauged{Bits: 5, Back: 5, Ago: (10 * time.Minute).Milliseconds()})
		w.free("after a restart", "linux-1", false)
		w.pass(20 * time.Minute)
		w.free("after a restart, later", "linux-1", true)
	})
}

func TestTheKey(t *testing.T) {
	no := func(w *crew, what string, p *peer) {
		w.Helper()
		if a := decode[wire.Answer](w.T, p.expect(wire.KindAnswer)); a.Code != 75 {
			w.Errorf("%s: %+v", what, a)
		}
		p.bye(false, "")
	}
	gaugeWork(t, nil, func(w *crew) {
		no(w, "nobody has asked", w.second("linux-1", "x"))
		no(w, "no key", w.second("linux-1", ""))
		key := w.may("linux-1")
		no(w, "of another machine", w.second("lab-1", key))
		no(w, "another key", w.second("linux-1", key+"x"))
		no(w, "no key, while one is out", w.second("linux-1", ""))
		time.Sleep(4500 * time.Millisecond)
		g := w.second("linux-1", key)
		g.expect(wire.KindAnswer)
		no(w, "twice", w.second("linux-1", key))
		// The time of the key is over, and that of a measurement too. It is this side that says when it has stopped.
		w.pass(20 * time.Second)
		w.free("as long as the connection is there", "lab-1", false)
		g.over(fast)
		w.free("then", "lab-1", true)
	})
	gaugeWork(t, nil, func(w *crew) {
		key := w.may("linux-1")
		time.Sleep(5100 * time.Millisecond)
		no(w, "too late", w.second("linux-1", key))
		w.free("the key was not used", "lab-1", true)
	})
	// The one who has the place goes without a word. The other end stops by itself, and until then nobody measures.
	gaugeWork(t, nil, func(w *crew) {
		w.begins("linux-1").Close()
		time.Sleep(4900 * time.Millisecond)
		w.free("so soon", "lab-1", false)
		time.Sleep(200 * time.Millisecond)
		w.free("then", "lab-1", true)
	})
	// It is no way around the gate: a command has no second connection of this kind.
	gaugeWork(t, nil, func(w *crew) {
		key := w.may("linux-1")
		p := w.dial()
		p.say(wire.KindGate, 0, wire.Gate{Role: wire.CI, Machine: "linux-1"})
		p.say(wire.KindGauge, 0, wire.Gauge{Key: key})
		p.bye(false, "begin with hello")
	})
}

func TestNoGaugeBesideAJob(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		c, id := w.seat("a", "lab-1", "linux-1")
		w.free("a job of dmc run that has said nothing, as in 0.3", "linux-1", false)
		if s := w.knows("linux-1", ""); !s.Busy {
			t.Errorf("%+v", s)
		}
		w.free("on another computer", "lab-1", true)
		c.good(wire.KindHold, wire.Hold{ID: id})
		w.free("it works", "linux-1", false)
		c.good(wire.KindDone, wire.Done{ID: id, Exit: exit(0)})
		w.pass(30 * time.Second)
		w.free("it has ended", "linux-1", true)
		if s := w.knows("linux-1", ""); s.Busy {
			t.Errorf("%+v", s)
		}
	})
	gaugeWork(t, nil, func(w *crew) {
		w.seat("a", "win-1/wsl", "wsl")
		w.free("on the machine inside", "win-1", false)
	})
	gaugeWork(t, nil, func(w *crew) { // dmc lease
		c := w.command("a", "lab-1")
		r := request("k", 1)
		r.Runs = false
		if a := c.good(wire.KindSubmit, r); a.Seat == nil {
			t.Fatalf("%+v", a)
		}
		w.free("a seat of dmc lease", "linux-1", false)
	})
	gaugeWork(t, func(o *Options) { o.Conf.SpeedOff = true }, func(w *crew) {
		w.free("measure_speed is false", "linux-1", false)
	})
}

func TestASeatEndsAGauge(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		g := w.begins("linux-1")
		w.seat("a", "win-1", "lab-1")
		if g.stopped() {
			t.Error("a seat on another computer has stopped it")
		}
		w.seat("b", "win-1", "linux-1")
		if !g.stopped() {
			t.Error("a seat has not stopped it")
		}
		w.free("until it has stopped", "win-1", false)
		g.over(wire.Gauged{Why: "the line was cut"})
		w.free("then", "win-1", true)
		w.agents["linux-1"].good(wire.KindGauged, wire.Gauged{Why: "the line was cut"})
		if s := w.knows("linux-1", ""); s.Why != "" {
			t.Errorf("that was no failure: %+v", s)
		}
	})
	// Nobody has used the key yet. Then nobody can any more, and the place is free.
	gaugeWork(t, nil, func(w *crew) {
		key := w.may("linux-1")
		w.seat("b", "win-1", "linux-1")
		w.free("then", "win-1", true)
		p := w.second("linux-1", key)
		if a := decode[wire.Answer](t, p.expect(wire.KindAnswer)); a.Code != 75 {
			t.Errorf("%+v", a)
		}
	})
}

// agentPart is what the agent of linux-1 does before a job that waits: it has seen the mark, asks, and measures so long.
func (w *crew) agentPart(id string, long time.Duration, g wire.Gauged) {
	w.Helper()
	a := w.agents["linux-1"]
	if !marked(a, id) {
		w.Fatal("the agent does not hear that a job waits")
	}
	w.agentMeasures(long, g)
}

func (w *crew) agentMeasures(long time.Duration, g wire.Gauged) {
	w.Helper()
	p := w.begins("linux-1")
	time.Sleep(long)
	p.over(g)
	w.agents["linux-1"].good(wire.KindGauged, g)
}

// asksOnce lets the controller know that the agent of linux-1 is one that measures, and lets half an hour go by.
func (w *crew) asksOnce() {
	w.Helper()
	w.begins("linux-1").over(fast)
	w.agents["linux-1"].good(wire.KindGauged, fast)
	w.pass(31 * time.Minute)
	w.agents["linux-1"].hears(wire.KindSeats)
}

func TestBeforeAJob(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		w.asksOnce()
		c, id := w.seat("a", "win-1", "linux-1")
		answer := c.asks(id)
		time.Sleep(200 * time.Millisecond)
		// The answer waits for the agent, and nobody else does.
		if a := w.owner().ask(wire.KindRead, wire.Read{What: "queue"}); a.Code != 0 {
			t.Error(a.Reason)
		}
		began := time.Now()
		w.command("b", "lab-1").refused(wire.KindWait, wire.Wait{ID: "j999"}, 4, "")
		w.free("in the meantime", "lab-1", true) // it does not use it
		time.Sleep(time.Millisecond)
		if took := time.Since(began); took > 100*time.Millisecond || !waits(answer) {
			t.Errorf("%s, %v", took, waits(answer))
		}
		<-answer
	})
	gaugeWork(t, nil, func(w *crew) {
		w.asksOnce()
		c, id := w.seat("a", "win-1", "linux-1")
		answer := c.asks(id)
		w.agentPart(id, time.Second, wire.Gauged{Bits: 5e8, Back: 6e8})
		if got := <-answer; got.answer.Code != 0 || got.answer.There != wire.ThereDmc || got.after != time.Second {
			t.Errorf("%+v", got)
		}
		if marked(w.agents["linux-1"], id) {
			t.Error("the mark stays")
		}
		w.free("the command measures", "lab-1", false)
		if c.stopped() {
			t.Error("it was stopped for nothing")
		}
		c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 1e8, Back: 2e8})
		if s := w.knows("win-1", "linux-1"); s.Bits != 1e8 || s.Back != 2e8 || s.Job != id || !s.At.Equal(time.Now()) {
			t.Errorf("%+v", s)
		}
		if s := w.knows("linux-1", ""); s.Bits != 5e8 {
			t.Errorf("%+v", s)
		}
		w.free("it has ended", "lab-1", true)
		if r := c.call(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 1, Back: 1}); r.Code != 75 {
			t.Errorf("a second time: %+v", r)
		}
		c.good(wire.KindHold, wire.Hold{ID: id})
		c.good(wire.KindDone, wire.Done{ID: id, Exit: exit(0)})

		// The numbers are new, so the next job begins at once.
		w.pass(29 * time.Minute)
		w.agents["linux-1"].hears(wire.KindSeats)
		c, id = w.seat("b", "win-1", "linux-1")
		if got := <-c.asks(id); got.answer.Code != 75 || got.after != 0 {
			t.Errorf("%+v", got)
		}
		if marked(w.agents["linux-1"], id) {
			t.Error("the agent shall measure again")
		}
	})
}

// An agent of 0.3 never asks. Nobody waits for it, and nothing is sent to it that it does not know.
func TestBeforeAJobWithAnOldAgent(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		w.agents["linux-1"].hears(wire.KindSeats)
		c, id := w.seat("a", "win-1", "linux-1")
		if got := <-c.asks(id); got.answer.Code != 0 || got.after != 0 {
			t.Errorf("%+v", got)
		}
		for _, list := range w.agents["linux-1"].hears(wire.KindSeats) {
			if strings.Contains(list, "gauge") {
				t.Error(list)
			}
		}
	})
}

// An agent and a command of 0.3.1, with the lines that they have written, letter by letter, from their first one to the end of a job. The
// controller answers both as before, stays with the kinds that they know, and says nothing of all this to them.
func TestTheLinesOfAnOlderVersion(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		heard := map[*peer][]string{}
		says := func(p *peer, text string) {
			t.Helper()
			if _, err := p.Write([]byte(text + "\n")); err != nil {
				t.Fatal(err)
			}
			for _, l := range drained(p) {
				heard[p] = append(heard[p], l.Kind+" "+string(l.Body))
			}
		}
		last := func(p *peer) string {
			t.Helper()
			if len(heard[p]) == 0 {
				t.Fatal("it has heard nothing")
			}
			return heard[p][len(heard[p])-1]
		}
		agent, command := w.dial(), w.dial()
		says(agent, `{"t":"gate","b":{"role":"agent","machine":"linux-1"}}`)
		says(agent, `{"t":"hello","b":{"proto":1,"version":"0.3.1","machine":"linux-1"}}`)
		const report = `{"t":"report","n":%d,"b":{"computer":{"host":"linux-1","addresses":["192.0.2.13"]},"ping_us":630,"readings":[{"machine":"linux-1","boot":"boot of linux-1",` +
			`"total":{"cpu_milli":16000,"mem_bytes":68719476736},"used":{"cpu_milli":1000,"mem_bytes":1073741824},"disk_free_bytes":107374182400,"temp_c":50}],"works":[],"strays":[]}}`
		n := 0
		round := func() {
			t.Helper()
			n++
			says(agent, fmt.Sprintf(report, n))
			if got := last(agent); !strings.Contains(got, `"code":0`) {
				t.Errorf("a report: %s", got)
			}
		}
		for range 12 { // a minute, in which one of now would have asked
			round()
			time.Sleep(5 * time.Second)
		}
		says(command, `{"t":"gate","b":{"role":"owner"}}`)
		says(command, `{"t":"hello","b":{"proto":1,"version":"0.3.1","machine":"win-1","who":"5f1c9e0ab7d24c61"}}`)
		says(command, `{"t":"submit","n":1,"b":{"key":"5f1c9e0ab7d24c61","runs":true,"project":"shop","name":"unit","description":"Unit tests","asked":{"cpu_milli":1000,"mem_bytes":1073741824},"runner":"linux-1"}}`)
		var a struct{ Seat struct{ ID string } }
		if json.Unmarshal([]byte(strings.TrimPrefix(last(command), "answer ")), &a); a.Seat.ID == "" {
			t.Fatal(last(command))
		}
		// A command of now asks for a measurement beside it: nothing of that comes to these two.
		other, id := w.seat("new", "win-1", "linux-1")
		if got := <-other.asks(id); got.answer.Code != 75 || got.after != 0 {
			t.Errorf("%+v", got)
		}
		round()
		says(command, `{"t":"hold","n":2,"b":{"id":"`+a.Seat.ID+`"}}`)
		round()
		says(command, `{"t":"done","n":3,"b":{"id":"`+a.Seat.ID+`","exit":0}}`)
		round()
		for p, kinds := range map[*peer]string{agent: "welcome seats answer", command: "welcome answer queue seat ended"} {
			for _, line := range heard[p] {
				kind, body, _ := strings.Cut(line, " ")
				if !slices.Contains(strings.Fields(kinds), kind) || strings.Contains(body, "gauge") || strings.Contains(body, `"there"`) ||
					kind == wire.KindAnswer && !strings.Contains(body, `"code":0`) {
					t.Error(line)
				}
			}
		}
		listed, err := board.Build(w.now.Load(), w.past, wire.Read{What: "machines", Project: "shop"}, "win-1")
		if err != nil {
			t.Fatal(err)
		}
		if s := listed.Speeds; !slices.ContainsFunc(s, func(s view.Speed) bool { return s.From == "linux-1" && s.Why == "its agent is 0.3.1" }) {
			t.Errorf("%+v", s)
		}
	})
}

func TestWhoMayMeasureBeforeAJob(t *testing.T) {
	no := func(w *crew, what string, got later, code int) {
		w.Helper()
		if got.answer.Code != code || got.answer.Reason == "" || got.after != 0 {
			w.Errorf("%s: %+v", what, got)
		}
	}
	gaugeWork(t, nil, func(w *crew) {
		c, id := w.seat("a", "win-1/wsl", "linux-1")
		no(w, "another command", <-w.command("b", "win-1").asks(id), 75)
		no(w, "no such job", <-c.asks("j999"), 4)
		// A job on the computer around the one where it was typed.
		w.seat("o", "win-1", "win-1")
		no(w, "a job where it was typed", <-c.asks(id), 75)
	})
	gaugeWork(t, nil, func(w *crew) {
		c, id := w.seat("a", "win-1/wsl", "win-1")
		no(w, "the same computer", <-c.asks(id), 75)
	})
	gaugeWork(t, nil, func(w *crew) {
		c, id := w.seat("a", "win-1", "linux-1")
		c.good(wire.KindHold, wire.Hold{ID: id})
		no(w, "it works already", <-c.asks(id), 75)
	})
	gaugeWork(t, func(o *Options) { o.Conf.SpeedOff = true }, func(w *crew) {
		c, id := w.seat("a", "win-1", "linux-1")
		no(w, "measure_speed is false", <-c.asks(id), 75)
	})
	gaugeWork(t, nil, func(w *crew) {
		_, id := w.seat("a", "win-1", "linux-1")
		ci := func(machine, who string) *peer {
			h := hello(machine)
			h.Who = who
			p := w.enter(wire.Gate{Role: wire.CI, Machine: machine}, h)
			p.expect(wire.KindWelcome)
			return p
		}
		no(w, "CI for a job of another machine", <-ci("lab-1", "x").asks(id), 3)
		p := ci("lab-1", "y")
		r := request("ci", 1)
		a := p.good(wire.KindSubmit, r)
		no(w, "CI, and another job is there", <-p.asks(a.Job.ID), 75)
	})
	gaugeWork(t, nil, func(w *crew) {
		h := hello("lab-1")
		h.Who = "y"
		p := w.enter(wire.Gate{Role: wire.CI, Machine: "lab-1"}, h)
		p.expect(wire.KindWelcome)
		a := p.good(wire.KindSubmit, request("ci", 1))
		if got := <-p.asks(a.Job.ID); got.answer.Code != 0 {
			t.Errorf("CI for its own job: %+v", got)
		}
	})
}

// Which program is at the other end follows from the outermost machine and from how its agent came.
func TestWhatIsThere(t *testing.T) {
	ssh := func(o *Options) {
		for i := range o.Conf.Sched.Runners {
			o.Conf.Sched.Runners[i].SSH = "alias"
		}
	}
	for _, c := range []struct {
		runner, machine, want string
		door                  bool
	}{
		{"linux-1", "linux-1", wire.ThereDmc, false}, {"linux-1", "linux-1", wire.ThereAgent, true},
		{"win-1", "win-1", wire.ThereWindows, true}, {"wsl", "win-1", wire.ThereWindows, true}, {"wsl", "win-1", wire.ThereDmc, false},
	} {
		gaugeWork(t, ssh, func(w *crew) {
			if c.door {
				p := w.enter(wire.Gate{Role: wire.Agent, Machine: c.machine, Door: true}, hello(c.machine))
				p.expect(wire.KindWelcome)
				p.expect(wire.KindSeats)
				w.agents[c.machine] = p
				w.pass(5 * time.Second)
			}
			p, id := w.seat("a", "lab-1", c.runner)
			if got := <-p.asks(id); got.answer.Code != 0 || got.answer.There != c.want {
				t.Errorf("%+v: %+v", c, got)
			}
			p.good(wire.KindGauged, wire.Gauged{To: c.machine, Bits: 5, Back: 5})
			if w.knows("lab-1", c.machine).Bits != 5 {
				t.Errorf("%+v", w.now.Load().Live.Speeds)
			}
		})
	}
}

// The agent has two seconds. When it has not ended by then, the answer waits until it has stopped, and other jobs do not wait for it for
// four hours.
func TestTheAgentTakesTooLong(t *testing.T) {
	ends := func(w *crew, c *peer, id string) {
		c.good(wire.KindHold, wire.Hold{ID: id})
		c.good(wire.KindDone, wire.Done{ID: id, Exit: exit(0)})
	}
	// waited is the next job, some time later: does it wait for the agent?
	n := 0
	waited := func(w *crew, long time.Duration) bool {
		w.Helper()
		w.pass(long)
		n++
		w.agents["linux-1"].hears(wire.KindSeats)
		c, id := w.seat(fmt.Sprint("next ", n), "win-1", "linux-1")
		answer := c.asks(id)
		does := marked(w.agents["linux-1"], id)
		<-answer
		ends(w, c, id)
		return does
	}
	gaugeWork(t, nil, func(w *crew) {
		w.asksOnce()
		c, id := w.seat("a", "win-1", "linux-1")
		answer := c.asks(id)
		g := w.begins("linux-1")
		time.Sleep(1900 * time.Millisecond)
		if g.stopped() {
			t.Error("stopped too soon")
		}
		time.Sleep(200 * time.Millisecond)
		if !g.stopped() || !waits(answer) {
			t.Error("after two seconds it must be stopped, and only then the command may measure")
		}
		time.Sleep(300 * time.Millisecond)
		g.over(wire.Gauged{Why: "the line was cut"})
		if got := <-answer; got.answer.Code != 0 || got.after != 2400*time.Millisecond {
			t.Errorf("%+v", got)
		}
		c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 5, Back: 5})
		ends(w, c, id)
		if waited(w, 35*time.Minute) || waited(w, 3*time.Hour) {
			t.Error("the next job waits for it")
		}
		if !waited(w, time.Hour) {
			t.Error("after four hours it is tried again")
		}
	})
	// It has a key, and its ssh hangs.
	gaugeWork(t, nil, func(w *crew) {
		w.asksOnce()
		c, id := w.seat("a", "win-1", "linux-1")
		answer := c.asks(id)
		w.may("linux-1")
		if got := <-answer; got.answer.Code != 0 || got.after != 2*time.Second {
			t.Errorf("%+v", got)
		}
		c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 5, Back: 5})
		ends(w, c, id)
		if waited(w, 35*time.Minute) {
			t.Error("the next job waits for it")
		}
	})
	// It has not even begun, such as when it hangs in a reading. That says nothing about the line.
	gaugeWork(t, nil, func(w *crew) {
		w.asksOnce()
		c, id := w.seat("a", "win-1", "linux-1")
		if got := <-c.asks(id); got.answer.Code != 0 || got.after != 2*time.Second {
			t.Errorf("%+v", got)
		}
		c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 5, Back: 5})
		ends(w, c, id)
		if !waited(w, 35*time.Minute) {
			t.Error("it counts as a failure")
		}
	})
	// It says that it does not measure now, because it keeps its own half hour.
	gaugeWork(t, nil, func(w *crew) {
		w.asksOnce()
		c, id := w.seat("a", "win-1", "linux-1")
		answer := c.asks(id)
		time.Sleep(100 * time.Millisecond)
		w.agents["linux-1"].good(wire.KindGauged, wire.Gauged{Why: "it took too long"})
		if got := <-answer; got.answer.Code != 0 || got.after != 100*time.Millisecond {
			t.Errorf("%+v", got)
		}
	})
	// The command goes while it waits.
	gaugeWork(t, nil, func(w *crew) {
		w.asksOnce()
		c, id := w.seat("a", "win-1", "linux-1")
		c.say(wire.KindGauge, 77, wire.Gauge{Job: id})
		synctest.Wait()
		c.Close()
		w.pass(10 * time.Second)
		w.free("then", "lab-1", true)
	})
}

// cases of a command that measures already.
func TestACommandMeasures(t *testing.T) {
	begin := func(w *crew) (*peer, string) {
		w.Helper()
		c, id := w.seat("a", "win-1", "linux-1")
		if got := <-c.asks(id); got.answer.Code != 0 {
			w.Fatalf("%+v", got)
		}
		return c, id
	}
	// next is another job, more than half an hour later: may it measure?
	next := func(w *crew, c *peer, id string, long time.Duration) bool {
		w.Helper()
		c.good(wire.KindHold, wire.Hold{ID: id})
		c.good(wire.KindDone, wire.Done{ID: id, Exit: exit(0)})
		w.pass(long)
		c, id = w.seat("n"+long.String(), "win-1", "linux-1")
		got := <-c.asks(id)
		return got.answer.Code == 0
	}
	for name, machine := range map[string]string{"where it was typed": "win-1", "there": "linux-1"} {
		gaugeWork(t, nil, func(w *crew) {
			c, id := begin(w)
			o, other := w.seat("o", machine, machine)
			if !c.stopped() {
				t.Errorf("a seat %s does not stop it", name)
			}
			w.free("until it says so", "lab-1", false)
			c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Why: "the line was cut"})
			w.free("then", "lab-1", true)
			o.good(wire.KindHold, wire.Hold{ID: other})
			o.good(wire.KindDone, wire.Done{ID: other, Exit: exit(0)})
			if s := w.knows("win-1", "linux-1"); s.Why != "" || !next(w, c, id, 35*time.Minute) {
				t.Errorf("%s: that counts as a failure: %+v", name, s)
			}
		})
	}
	gaugeWork(t, nil, func(w *crew) {
		c, id := begin(w)
		c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Why: "it took too long"})
		if s := w.knows("win-1", "linux-1"); s.Why != "it took too long" || s.Bits != 0 {
			t.Errorf("%+v", s)
		}
		if next(w, c, id, 35*time.Minute) {
			t.Error("the next job measures again")
		}
	})
	gaugeWork(t, nil, func(w *crew) {
		c, id := begin(w)
		c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Why: "it took too long"})
		if !next(w, c, id, 4*time.Hour+time.Minute) {
			t.Error("after four hours no job measures")
		}
	})
	// Somebody has pressed Ctrl+C in the middle of it. That says nothing about the line.
	gaugeWork(t, nil, func(w *crew) {
		c, id := begin(w)
		c.good(wire.KindGauged, wire.Gauged{To: "linux-1"})
		w.free("then", "lab-1", true)
		if s := w.knows("win-1", "linux-1"); s.Why != "" || s.Known() {
			t.Errorf("%+v", s)
		}
		if !next(w, c, id, 31*time.Minute) {
			t.Error("that counts as a failure")
		}
	})
	// Its time is over, and the job begins before it has said what became of the measurement.
	gaugeWork(t, nil, func(w *crew) {
		c, id := begin(w)
		if a := c.good(wire.KindHold, wire.Hold{ID: id}); a.Seat == nil {
			t.Errorf("%+v", a)
		}
		if !c.stopped() {
			t.Error("the job has begun, and it measures on")
		}
		c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Why: "it took too long"})
		if next(w, c, id, 35*time.Minute) {
			t.Error("that is a failure")
		}
	})
	gaugeWork(t, nil, func(w *crew) {
		c, id := begin(w)
		w.owner().good(wire.KindDrop, wire.One{ID: id})
		if !c.stopped() {
			t.Error("the job has ended, and it measures on")
		}
	})
	// It is gone. A new connection of it can still say how it was.
	gaugeWork(t, nil, func(w *crew) {
		c, _ := begin(w)
		c.Close()
		time.Sleep(4900 * time.Millisecond)
		w.free("so soon", "lab-1", false)
		time.Sleep(200 * time.Millisecond)
		w.free("then", "lab-1", true)
	})
	gaugeWork(t, nil, func(w *crew) {
		c, _ := begin(w)
		again := w.command("a", "win-1")
		c.Close()
		again.good(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 7, Back: 7})
		if s := w.knows("win-1", "linux-1"); s.Bits != 7 {
			t.Errorf("%+v", s)
		}
		w.free("then", "lab-1", true)
	})
}

// A command that has the place and never says that it has stopped does not keep it for ever.
func TestACommandThatSaysNothing(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		c, id := w.seat("a", "win-1", "linux-1")
		if got := <-c.asks(id); got.answer.Code != 0 {
			t.Fatalf("%+v", got)
		}
		c.good(wire.KindHold, wire.Hold{ID: id}) // it works for hours, and gives its signs
		w.pass(55 * time.Second)
		w.free("so soon", "lab-1", false)
		w.pass(10 * time.Second)
		w.free("then", "lab-1", true)
		if r := c.call(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 5, Back: 5}); r.Code != 75 {
			t.Errorf("so late: %+v", r)
		}
		c.good(wire.KindDone, wire.Done{ID: id, Exit: exit(0)})
		w.pass(35 * time.Minute)
		c, id = w.seat("b", "win-1", "linux-1")
		if got := <-c.asks(id); got.answer.Code != 75 {
			t.Errorf("that is no failure: %+v", got)
		}
	})
}

// The agent has a key and says why it cannot use it. Nobody waits for that any longer.
func TestTheAgentGivesUp(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		w.asksOnce()
		c, id := w.seat("a", "win-1", "linux-1")
		answer := c.asks(id)
		w.may("linux-1")
		time.Sleep(100 * time.Millisecond)
		w.agents["linux-1"].good(wire.KindGauged, wire.Gauged{Bits: 5, Back: 5, Ago: 1000, Why: "the day's amount is used"})
		if got := <-answer; got.answer.Code != 0 || got.after != 100*time.Millisecond {
			t.Errorf("%+v", got)
		}
		c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 5, Back: 5})
		c.good(wire.KindHold, wire.Hold{ID: id})
		c.good(wire.KindDone, wire.Done{ID: id, Exit: exit(0)})
		w.pass(35 * time.Minute)
		w.agents["linux-1"].hears(wire.KindSeats)
		c, id = w.seat("b", "win-1", "linux-1")
		answer = c.asks(id)
		if marked(w.agents["linux-1"], id) {
			t.Error("the next job waits for it: that is a failure as every other one")
		}
		<-answer
	})
	gaugeWork(t, nil, func(w *crew) {
		key := w.may("linux-1")
		w.agents["lab-1"].good(wire.KindGauged, wire.Gauged{Why: "no second connection"})
		w.free("another agent has said something", "win-1", false)
		w.agents["linux-1"].good(wire.KindGauged, wire.Gauged{Why: "no second connection"})
		w.free("without a job", "win-1", true)
		if a := decode[wire.Answer](t, w.second("linux-1", key).expect(wire.KindAnswer)); a.Code != 75 {
			t.Errorf("the key is still good: %+v", a)
		}
	})
	// It has used the key: then the gateway says when it has stopped, and not the agent.
	gaugeWork(t, nil, func(w *crew) {
		g := w.begins("linux-1")
		w.agents["linux-1"].good(wire.KindGauged, wire.Gauged{Why: "the line was cut"})
		w.free("until the gateway says so", "win-1", false)
		g.over(wire.Gauged{Why: "the line was cut"})
		w.free("then", "win-1", true)
	})
}

// Whoever asks gets an answer, also when somebody asks for the same job again.
func TestTheSameJobTwice(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		w.asksOnce()
		c, id := w.seat("a", "win-1", "linux-1")
		answer := c.asks(id)
		if got := <-w.command("b", "win-1").asks(id); got.answer.Code != 75 || got.after != 0 {
			t.Errorf("another command: %+v", got)
		}
		if !marked(w.agents["linux-1"], id) {
			t.Error("the agent does not hear any more that the first one waits")
		}
		w.agentMeasures(time.Second, fast)
		if got := <-answer; got.answer.Code != 0 || got.after != time.Second {
			t.Errorf("the first one: %+v", got)
		}
	})
	gaugeWork(t, nil, func(w *crew) {
		w.asksOnce()
		c, id := w.seat("a", "win-1", "linux-1")
		c.say(wire.KindGauge, 701, wire.Gauge{Job: id})
		c.say(wire.KindGauge, 702, wire.Gauge{Job: id})
		time.Sleep(3 * time.Second)
		codes := map[int64]int{}
		for {
			synctest.Wait()
			if len(c.lines) == 0 {
				break
			}
			if l := <-c.lines; l.Kind == wire.KindAnswer {
				codes[l.N] = decode[wire.Answer](t, l).Code
			}
		}
		if first, ok := codes[701]; !ok || first != 0 || codes[702] != 75 {
			t.Errorf("the codes of the two answers are %v", codes)
		}
	})
}

// The job begins, or ends, while its command still waits for an agent that has not asked yet. From then on nobody measures for it.
func TestTheJobDoesNotWait(t *testing.T) {
	for name, does := range map[string]func(w *crew, c *peer, id string){
		"it begins": func(_ *crew, c *peer, id string) { c.good(wire.KindHold, wire.Hold{ID: id}) },
		"it ends":   func(w *crew, _ *peer, id string) { w.owner().good(wire.KindDrop, wire.One{ID: id}) },
	} {
		gaugeWork(t, nil, func(w *crew) {
			w.asksOnce()
			c, id := w.seat("a", "win-1", "linux-1")
			c.say(wire.KindGauge, 701, wire.Gauge{Job: id})
			synctest.Wait()
			does(w, c, id)
			synctest.Wait()
			if marked(w.agents["linux-1"], id) {
				t.Errorf("%s: the mark stays", name)
			}
			answered := false
			for _, l := range append(c.told, drained(c)...) {
				if l.Kind == wire.KindAnswer && l.N == 701 {
					answered = decode[wire.Answer](t, l).Code == 75
				}
			}
			if !answered {
				t.Errorf("%s: no answer to the command that has waited", name)
			}
			if name == "it begins" {
				w.free(name, "linux-1", false)
			}
		})
	}
}

// drained takes all lines that are there.
func drained(p *peer) (list []wire.Line) {
	for {
		synctest.Wait()
		if len(p.lines) == 0 {
			return list
		}
		if l, open := <-p.lines; open {
			list = append(list, l)
		} else {
			return list
		}
	}
}

// The connection of a command that measures drops for a moment. The new one has the place, and hears that it has to stop.
func TestACommandComesBack(t *testing.T) {
	begin := func(w *crew) (*peer, string) {
		w.Helper()
		c, id := w.seat("a", "win-1", "linux-1")
		if got := <-c.asks(id); got.answer.Code != 0 {
			w.Fatalf("%+v", got)
		}
		c.Close()
		synctest.Wait()
		return c, id
	}
	gaugeWork(t, nil, func(w *crew) {
		begin(w)
		time.Sleep(time.Second)
		again := w.command("a", "win-1")
		if again.stopped() {
			t.Error("it was stopped for nothing")
		}
		w.seat("o", "lab-1", "linux-1")
		if !again.stopped() {
			t.Error("a seat after it was back does not stop it")
		}
	})
	gaugeWork(t, nil, func(w *crew) {
		begin(w)
		w.seat("o", "lab-1", "linux-1")
		w.seat("p", "win-1", "win-1") // a second one: it had to make room all the same
		again := w.command("a", "win-1")
		if !again.stopped() {
			t.Error("a seat before it was back does not stop it")
		}
		w.free("until it says so", "lab-1", false)
		again.good(wire.KindGauged, wire.Gauged{To: "linux-1", Why: "the line was cut"})
		w.free("then", "lab-1", true)
		if l := w.gauges.lines[board.Way{From: "win-1", To: "linux-1"}]; !l.failed.IsZero() {
			t.Error("that counts as a failure")
		}
	})
	// It is back in time, so the end of the time of the one that was lost is not its own.
	gaugeWork(t, nil, func(w *crew) {
		begin(w)
		time.Sleep(4 * time.Second)
		again := w.command("a", "win-1")
		time.Sleep(2 * time.Second)
		w.free("it is back", "lab-1", false)
		again.good(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 7, Back: 7})
		if s := w.knows("win-1", "linux-1"); s.Bits != 7 {
			t.Errorf("%+v", s)
		}
	})
	// Its yes was lost with the connection, so it asks again. It has the place already, and gets the same answer.
	gaugeWork(t, nil, func(w *crew) {
		_, id := begin(w)
		again := w.command("a", "win-1")
		if got := <-again.asks(id); got.answer.Code != 0 || got.answer.There != wire.ThereDmc || got.answer.To != "linux-1" || got.after != 0 {
			t.Errorf("%+v", got)
		}
		w.free("it has the place", "lab-1", false)
		again.good(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 7, Back: 7})
		again.good(wire.KindHold, wire.Hold{ID: id})
		if l, s := w.gauges.lines[board.Way{From: "win-1", To: "linux-1"}], w.knows("win-1", "linux-1"); !l.failed.IsZero() || s.Bits != 7 {
			t.Errorf("failed %v, %+v", l.failed, s)
		}
		w.free("then", "lab-1", true)
	})
	// It is lost a second time: that has a time of its own, and the end of the first one is not its end.
	gaugeWork(t, nil, func(w *crew) {
		begin(w)
		time.Sleep(4 * time.Second)
		again := w.command("a", "win-1")
		time.Sleep(500 * time.Millisecond)
		again.Close()
		time.Sleep(4900 * time.Millisecond)
		w.free("so soon", "lab-1", false)
		time.Sleep(200 * time.Millisecond)
		w.free("then", "lab-1", true)
	})
	// Another command of the same machine is not it.
	gaugeWork(t, nil, func(w *crew) {
		begin(w)
		other := w.command("b", "win-1")
		w.seat("o", "lab-1", "linux-1")
		if other.stopped() {
			t.Error("another command was stopped")
		}
		if r := other.call(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 7, Back: 7}); r.Code != 75 {
			t.Errorf("%+v", r)
		}
	})
}

// Two jobs get a seat one after the other before a measurement has stopped. It had to make room, and that is no failure.
func TestTwoSeatsEndAGauge(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		c, id := w.seat("a", "win-1", "linux-1")
		if got := <-c.asks(id); got.answer.Code != 0 {
			t.Fatalf("%+v", got)
		}
		w.seat("o", "lab-1", "linux-1")
		w.seat("p", "win-1", "win-1")
		c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Why: "the line was cut"})
		if l := w.gauges.lines[board.Way{From: "win-1", To: "linux-1"}]; !l.failed.IsZero() {
			t.Error("that counts as a failure")
		}
		if s := w.knows("win-1", "linux-1"); s.Why != "" {
			t.Errorf("%+v", s)
		}
	})
}

// Names of computers come from outside, so they are not kept without an end.
func TestTheMostPairs(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		for i := range 105 {
			name := fmt.Sprint("laptop-", i)
			c, id := w.seat(name, name, "linux-1")
			if got := <-c.asks(id); got.answer.Code != 0 {
				t.Fatalf("%+v", got)
			}
			c.good(wire.KindGauged, wire.Gauged{To: "linux-1", Bits: 5, Back: 5})
			c.good(wire.KindHold, wire.Hold{ID: id})
			c.good(wire.KindDone, wire.Done{ID: id, Exit: exit(0)})
			c.Close()
			w.pass(20 * time.Second)
		}
		n := w.now.Load().Live.Speeds
		if len(n) != 100 || n[board.Way{From: "laptop-0", To: "linux-1"}].Bits != 0 || n[board.Way{From: "laptop-104", To: "linux-1"}].Bits != 5 {
			t.Errorf("%d", len(n))
		}
	})
}

// What was known of an agent stays when it goes, but nobody waits for one that has not shown that it measures.
func TestTheAgentComesAgain(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		w.asksOnce()
		w.agents["linux-1"] = w.agent("linux-1")
		w.pass(5 * time.Second)
		if s := w.knows("linux-1", ""); s.Bits != 236e6 {
			t.Errorf("%+v", s)
		}
		c, id := w.seat("a", "win-1", "linux-1")
		if got := <-c.asks(id); got.answer.Code != 0 || got.after != 0 {
			t.Errorf("%+v", got)
		}
	})
}

// The state on the disk has nothing of it.
func TestNoSpeedIsStored(t *testing.T) {
	gaugeWork(t, nil, func(w *crew) {
		w.agents["linux-1"].good(wire.KindGauged, wire.Gauged{Bits: 123454321, Back: 5})
		w.pass(time.Minute)
		w.files.mu.Lock()
		defer w.files.mu.Unlock()
		b, _ := json.Marshal(w.files.last)
		if strings.Contains(string(b), "123454321") || strings.Contains(string(w.files.last.Side), "123454321") || strings.Contains(string(w.files.last.Sched), "123454321") {
			t.Error("it is in the state")
		}
	})
}
