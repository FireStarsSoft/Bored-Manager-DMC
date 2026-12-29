package controller

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/store"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Every line is looked at, and a line that is refused does not end the connection.
func TestWhatEachRoleMaySend(t *testing.T) {
	commands := []string{"submit", "wait", "leave", "hold", "done", "release", "cancel"}
	both := []string{"gauge", "gauged"}
	owners := []string{"drop", "pause", "allow"}
	agents := []string{"report", "seen", "limited"}
	never := []string{"gate", "hello", "welcome", "answer", "seat", "bye", "gauge-stop", "nonsense"}
	work(t, nil, func(d *desk) {
		for role, may := range map[wire.Role][]string{
			wire.Owner: slices.Concat(commands, owners, both, []string{"read"}),
			wire.CI:    slices.Concat(commands, both, []string{"read"}),
			wire.View:  {"read"},
			wire.Agent: slices.Concat(agents, both),
		} {
			p := d.enter(wire.Gate{Role: role, Machine: "linux-1"}, hello("linux-1"))
			if p.expect(wire.KindWelcome); role == wire.Agent {
				p.expect(wire.KindSeats)
			}
			for range 2 { // also after it was refused once
				for _, kind := range slices.Concat(commands, owners, agents, both, never, []string{"read"}) {
					a := p.ask(kind, struct{}{})
					refused := a.Code == 2 && strings.Contains(a.Reason, "may not send")
					if refused == slices.Contains(may, kind) {
						t.Errorf("%s sends %s: code %d, %q", role, kind, a.Code, a.Reason)
					}
				}
			}
		}
	})
}

func TestAGateCountsOnlyAsTheFirstLine(t *testing.T) {
	agent, owner := wire.Gate{Role: wire.Agent, Machine: "linux-1"}, wire.Gate{Role: wire.Owner}
	work(t, nil, func(d *desk) {
		p := d.dial()
		p.say(wire.KindGate, 0, agent)
		p.say(wire.KindGate, 0, owner)
		p.bye(false, "begin with hello")

		p = d.agent("linux-1")
		p.refused(wire.KindGate, owner, 2, "may not send")
		p.refused(wire.KindHello, hello("win-1"), 2, "may not send")
		p.refused(wire.KindDrop, wire.One{ID: "j1"}, 2, "the role agent may not send")
		if a := p.ask(wire.KindReport, round("linux-1")); a.Code != 0 {
			t.Errorf("it is still the agent of linux-1: %s", a.Reason)
		}

		for name, first := range map[string]func(p *peer){
			"hello":     func(p *peer) { p.say(wire.KindHello, 0, hello("win-1")) },
			"a request": func(p *peer) { p.say(wire.KindRead, 1, wire.Read{What: "queue"}) },
			"no JSON":   func(p *peer) { p.Write([]byte("hello\n")) },
			"no body":   func(p *peer) { p.say(wire.KindGate, 0, nil) },
			"too long":  func(p *peer) { p.say(wire.KindGate, 0, strings.Repeat("x", wire.MostCommand)) },
		} {
			t.Log(name)
			p := d.dial()
			first(p)
			p.bye(false, "the first line has to be the one that dmc gateway writes")
		}
		for reason, g := range map[string]wire.Gate{
			`no role "root"`: {Role: "root", Machine: "linux-1"}, `no role ""`: {Machine: "linux-1"},
			"the role ci needs the machine": {Role: wire.CI}, "the role agent needs the machine": {Role: wire.Agent},
		} {
			p := d.dial()
			p.say(wire.KindGate, 0, g)
			p.bye(false, reason)
		}
	})
}

func TestTheMachineOfAKey(t *testing.T) {
	work(t, nil, func(d *desk) {
		for _, c := range []struct {
			gate   wire.Gate
			name   string
			reason string // empty: it is welcome
		}{
			{wire.Gate{Role: wire.Owner}, "win-1", ""},
			{wire.Gate{Role: wire.Owner}, "laptop", ""}, // it can still look, and use what is reached by ssh
			{wire.Gate{Role: wire.Owner, Machine: "win-1"}, "linux-1", `for the machine "win-1"`},
			{wire.Gate{Role: wire.View}, "lab-1", ""},
			{wire.Gate{Role: wire.CI, Machine: "win-1"}, "win-1", ""},
			{wire.Gate{Role: wire.CI, Machine: "win-1"}, "linux-1", `for the machine "win-1"`},
			{wire.Gate{Role: wire.CI, Machine: "win-1"}, "win-1/wsl", `for the machine "win-1"`},
			{wire.Gate{Role: wire.CI, Machine: "win-1"}, "", `for the machine "win-1"`},
			{wire.Gate{Role: wire.Agent, Machine: "win-1"}, "linux-1", `for the machine "win-1"`},
			{wire.Gate{Role: wire.Agent, Machine: "win-1/wsl"}, "win-1/wsl", "lies inside another machine"},
			{wire.Gate{Role: wire.Agent, Machine: "win-9"}, "win-9", "not configured"},
		} {
			p := d.enter(c.gate, hello(c.name))
			if c.reason != "" {
				p.bye(false, c.reason)
				continue
			}
			p.expect(wire.KindWelcome)
		}
	})
}

// Attach is the way of the agent in the same program. It has no gate, and gets no more than an agent.
func TestAttach(t *testing.T) {
	work(t, nil, func(d *desk) {
		attach := func(first string, body any) *peer {
			here, p := d.pipe()
			d.Attach(here)
			go p.listen()
			p.say(first, 0, body)
			return p
		}
		attach(wire.KindHello, hello("lab-1")).bye(false, `for the machine ""`) // the controller has no machine

		d.o.Conf.Here = "lab-1"
		attach(wire.KindGate, wire.Gate{Role: wire.Owner}).bye(false, "begin with hello")
		attach(wire.KindHello, hello("linux-1")).bye(false, `for the machine "lab-1"`)
		p := attach(wire.KindHello, hello("lab-1"))
		p.expect(wire.KindWelcome)
		p.expect(wire.KindSeats)
		p.refused(wire.KindPause, wire.Pause{Machine: "lab-1"}, 2, "may not send")
		if a := p.ask(wire.KindReport, round("lab-1")); a.Code != 0 {
			t.Error(a.Reason)
		}
	})
}

// j1 was asked for on linux-1, j2 on win-1 with a seat on linux-1, j3 on win-1/wsl with a seat there: see yesterday.
func TestAKeySpeaksOnlyForItsMachine(t *testing.T) {
	work(t, yesterday(t), func(d *desk) {
		for _, c := range []struct {
			gate wire.Gate
			may  string
			not  string
		}{
			{wire.Gate{Role: wire.CI, Machine: "win-1"}, "j2 j3", "j1"},
			{wire.Gate{Role: wire.CI, Machine: "win-1/wsl"}, "j3", "j1 j2"}, // package sched would take win-1 for the same place
			{wire.Gate{Role: wire.CI, Machine: "linux-1"}, "j1", "j2 j3"},
			{wire.Gate{Role: wire.Agent, Machine: "win-1"}, "j3", "j1 j2"},
			{wire.Gate{Role: wire.Agent, Machine: "linux-1"}, "j2", "j1 j3"},
			{wire.Gate{Role: wire.Owner}, "j1 j2 j3", ""},
		} {
			p := d.enter(c.gate, hello(c.gate.Machine))
			kinds := []string{"wait", "leave", "hold", "done", "release", "cancel"}
			if p.expect(wire.KindWelcome); c.gate.Role == wire.Agent {
				p.expect(wire.KindSeats)
				kinds = []string{"seen", "limited"}
			}
			for _, kind := range kinds {
				for _, id := range strings.Fields(c.not) {
					p.refused(kind, wire.One{ID: id}, 3, "speaks only for "+c.gate.Machine)
				}
				for _, id := range append(strings.Fields(c.may), "j9") {
					if a := p.ask(kind, wire.One{ID: id}); strings.Contains(a.Reason, "speaks only for") {
						t.Errorf("%+v, %s %s: %s", c.gate, kind, id, a.Reason)
					}
				}
			}
		}
	})
}

func TestAnAgentReportsOnlyItsMachines(t *testing.T) {
	work(t, yesterday(t), func(d *desk) {
		a, o := d.agent("linux-1"), d.owner()
		foreign := round("linux-1", "win-1")
		foreign.Strays = []view.Stray{{Machine: "linux-1", Name: "maps-db"}}
		a.refused(wire.KindReport, foreign, 2, "may not report win-1")
		if q := o.queue(); !strings.Contains(q.Machines[2].Refused, "may not report win-1") || !q.Machines[2].Read.IsZero() || len(q.Strays) != 0 {
			t.Errorf("after a report that was refused: %+v, %v", q.Machines[2], q.Strays)
		}
		a.refused(wire.KindReport, "nonsense", 2, "cannot be read")
		if m := o.queue().Machines[2]; !strings.Contains(m.Refused, "cannot be read") {
			t.Errorf("after a report that cannot be read: %+v", m)
		}

		r := round("linux-1")
		part := func(name string) []view.Part { return []view.Part{{Kind: "container", Name: name}} }
		r.Works = []wire.Work{{ID: "j2", Use: view.Amount{CPU: 500}, Parts: part("shop-j2")}, {ID: "j3", Use: view.Amount{CPU: 700}, Parts: part("shop-j3")}, {ID: "j9", Parts: part("shop-j9")}}
		r.Strays = []view.Stray{{Machine: "linux-1", Name: "maps-db"}, {Machine: "win-1", Name: "chat"}}
		if answer := a.call(wire.KindReport, r); answer.Code != 0 {
			t.Fatal(answer.Reason)
		}
		q := o.queue()
		if q.Machines[2].Refused != "" || q.Machines[2].Read.IsZero() {
			t.Errorf("after a report that was used: %+v", q.Machines[2])
		}
		if j := q.Running[0]; j.ID != "j2" || len(j.Parts) != 1 || j.Used == nil || j.Used.CPU != 500 || j.Phase != "running" {
			t.Errorf("its own job: %+v", j)
		}
		if j := q.Running[1]; j.ID != "j3" || len(j.Parts) != 0 || j.Used != nil {
			t.Errorf("the job of another machine: %+v", j)
		}
		if len(q.Strays) != 1 || q.Strays[0].Name != "maps-db" || len(d.now.Load().Live.Parts) != 1 {
			t.Errorf("strays %+v, parts %+v", q.Strays, d.now.Load().Live.Parts)
		}
	})
}

// What was seen stays until the same machine is read again, whoever else speaks meanwhile.
func TestWhatWasSeenOfEachMachine(t *testing.T) {
	names := func(o *peer) string {
		var all []string
		q := o.queue()
		for _, s := range q.Strays {
			all = append(all, s.Name)
		}
		for _, j := range q.Running {
			for _, p := range j.Parts {
				all = append(all, p.Name)
			}
		}
		return strings.Join(all, " ")
	}
	work(t, yesterday(t), func(d *desk) {
		linux, win, o := d.agent("linux-1"), d.agent("win-1"), d.owner()
		say := func(a *peer, r wire.Report, want string) {
			t.Helper()
			if answer := a.call(wire.KindReport, r); answer.Code != 0 {
				t.Fatal(answer.Reason)
			}
			if got := names(o); got != want {
				t.Errorf("seen: %q, want %q", got, want)
			}
		}
		r := round("linux-1")
		r.Strays = []view.Stray{{Machine: "linux-1", Name: "maps-db"}}
		say(linux, r, "maps-db")
		w := round("win-1", "win-1/wsl")
		w.Strays = []view.Stray{{Machine: "win-1/wsl", Name: "chat"}}
		w.Works = []wire.Work{{ID: "j3", Parts: []view.Part{{Name: "shop-db"}}}}
		say(win, w, "chat maps-db shop-db") // in the order of the configuration
		say(linux, r, "chat maps-db shop-db")
		say(win, round("win-1"), "chat maps-db shop-db") // wsl could not be read
		say(linux, round("linux-1"), "chat shop-db")
		off := round("win-1")
		off.NotRunning = []string{"win-1/wsl"}
		say(win, off, "")
	})
}

func TestVersions(t *testing.T) {
	work(t, nil, func(d *desk) {
		older := func(p *peer, again bool, reason string) {
			t.Helper()
			if a := decode[wire.Answer](t, p.expect(wire.KindAnswer)); a.Code != 69 || !strings.Contains(a.Reason, reason) {
				t.Errorf("the answer is %+v, want %q", a, reason)
			}
			p.bye(again, reason)
		}
		at := func(proto int, machine string) wire.Hello {
			h := hello(machine)
			h.Proto = proto
			return h
		}
		linux := wire.Gate{Role: wire.Agent, Machine: "linux-1"}
		older(d.enter(wire.Gate{Role: wire.Owner}, at(wire.Proto+1, "win-1")), false, "update the controller")
		older(d.enter(wire.Gate{Role: wire.Owner}, at(oldest-1, "win-1")), false, "too old for the controller (0.2.0): update it")
		older(d.enter(linux, at(wire.Proto+1, "linux-1")), true, "update the controller")
		if m := d.owner().queue().Machines[2]; m.Agent != "" || m.Update != "" || !m.Lost {
			t.Errorf("an agent that is too new for the controller is not connected: %+v", m)
		}

		// An agent that is too old stays, but its machines take no job.
		a := d.enter(linux, at(oldest-1, "linux-1"))
		a.expect(wire.KindWelcome)
		a.expect(wire.KindSeats)
		needs := func(when string) {
			t.Helper()
			if m := d.owner().queue().Machines[2]; m.Agent != "0.1.0" || m.Update != "0.2.0" || !m.Outdated {
				t.Errorf("%s: %q, %q, %v", when, m.Agent, m.Update, m.Outdated)
			}
		}
		needs("before its first report")
		r := round("linux-1")
		r.Troubles = []wire.Trouble{{Machine: "linux-1", Reason: "Docker does not answer"}}
		if answer := a.ask(wire.KindReport, r); answer.Code != 0 {
			t.Error(answer.Reason)
		}
		if m := d.owner().queue().Machines[2]; m.Closed == nil || m.Closed.Why != "linux-1: its agent needs an update" {
			t.Errorf("the machine is closed: %+v", m.Closed)
		}
		needs("after a report")
		a = d.enter(wire.Gate{Role: wire.Agent, Machine: "win-1"}, at(oldest-1, "win-1"))
		a.expect(wire.KindWelcome)
		a.expect(wire.KindSeats)
		r = round("win-1")
		r.NotRunning = []string{"win-1/wsl"}
		if answer := a.ask(wire.KindReport, r); answer.Code != 0 {
			t.Error(answer.Reason)
		}
		time.Sleep(time.Second)
		synctest.Wait()
	})
}

// An older version with a language that the controller speaks is only said: its report counts, and it closes nothing.
func TestAnOlderAgentWorksOn(t *testing.T) {
	work(t, nil, func(d *desk) {
		a := d.enter(wire.Gate{Role: wire.Agent, Machine: "linux-1"}, hello("linux-1"))
		a.expect(wire.KindWelcome)
		a.expect(wire.KindSeats)
		if answer := a.ask(wire.KindReport, round("linux-1")); answer.Code != 0 {
			t.Error(answer.Reason)
		}
		m := d.owner().queue().Machines[2]
		if m.Agent != "0.1.0" || m.Update != "0.2.0" || m.Outdated {
			t.Errorf("%q, %q, %v", m.Agent, m.Update, m.Outdated)
		}
		if m.Closed != nil && m.Closed.Kind == "trouble" {
			t.Errorf("closed for its version: %+v", m.Closed)
		}
	})
}

// A name is taken over only from the same role on the same machine. With another key somebody who has seen it could end a command.
func TestANameBelongsToItsRoleAndMachine(t *testing.T) {
	work(t, nil, func(d *desk) {
		at := func(role wire.Role, gate, machine string) *peer {
			h := hello(machine)
			h.Who = "5f1c"
			return d.enter(wire.Gate{Role: role, Machine: gate}, h)
		}
		first := at(wire.Owner, "", "win-1")
		first.expect(wire.KindWelcome)
		at(wire.CI, "win-1", "win-1").bye(false, "another command has this name")
		at(wire.Owner, "", "linux-1").bye(false, "another command has this name")
		first.queue()
		at(wire.Owner, "", "win-1").expect(wire.KindWelcome)
		first.bye(false, "a newer connection")
	})
}

func TestLongNamesInHello(t *testing.T) {
	work(t, nil, func(d *desk) {
		long := strings.Repeat("n", 129)
		for _, h := range []wire.Hello{{Who: long, Machine: "win-1"}, {Machine: long}, {Version: long, Machine: "win-1"}} {
			h.Proto = wire.Proto
			d.enter(wire.Gate{Role: wire.Owner}, h).bye(false, "at most 128 bytes")
		}
		h := hello("win-1")
		h.Who = long[1:]
		d.enter(wire.Gate{Role: wire.Owner}, h).expect(wire.KindWelcome)
	})
}

// A key of CI that has used up its share stops neither the owner nor CI on another machine.
func TestTheShareOfACIKey(t *testing.T) {
	work(t, nil, func(d *desk) {
		commands := 0
		ci := func(machine string) *peer {
			h := hello(machine)
			commands++
			h.Who = fmt.Sprint("w", commands)
			p := d.enter(wire.Gate{Role: wire.CI, Machine: machine}, h)
			p.expect(wire.KindWelcome)
			return p
		}
		c := ci("win-1")
		for i := range 50 {
			c.good(wire.KindSubmit, request(fmt.Sprint("k", i), 1))
		}
		if a := c.call(wire.KindSubmit, request("more", 1)); a.Code != 2 || !strings.Contains(a.Reason, "50 jobs that keys like this one asked for on win-1 wait or have a seat, none of them is parked, and no more are taken") {
			t.Errorf("one more: %d, %s", a.Code, a.Reason)
		}
		c.good(wire.KindSubmit, request("k7", 1)) // sent again
		d.command("o", "win-1").good(wire.KindSubmit, request("owner", 1))
		ci("linux-1").good(wire.KindSubmit, request("other", 1))

		for range 98 {
			ci("win-1")
		}
		last := d.enter(wire.Gate{Role: wire.CI, Machine: "win-1"}, hello("win-1"))
		last.expect(wire.KindWelcome)
		over := d.enter(wire.Gate{Role: wire.CI, Machine: "win-1"}, hello("win-1"))
		if a := decode[wire.Answer](t, over.expect(wire.KindAnswer)); a.Code != 69 {
			t.Errorf("the answer is %+v", a)
		}
		over.bye(true, "100 connections with this key are open")
		for range 101 { // the owner has no such limit
			d.owner()
		}
		d.owner().queue()
		ci("linux-1").queue()
		last.Close()
		synctest.Wait()
		ci("win-1").queue()
	})
}

// Runs of CI that were cancelled leave parked tickets behind. They make room for later ones, and those of people on that machine stay.
func TestParkedJobsOfCIMakeRoom(t *testing.T) {
	work(t, nil, func(d *desk) { // no machine is open, so all of them wait
		d.command("o", "win-1").good(wire.KindSubmit, request("owner", 1))
		ci := func(who string) *peer {
			h := hello("win-1")
			h.Who = who
			p := d.enter(wire.Gate{Role: wire.CI, Machine: "win-1"}, h)
			p.expect(wire.KindWelcome)
			return p
		}
		c := ci("w1")
		for i := range 50 {
			c.good(wire.KindSubmit, request(fmt.Sprint("k", i), 1))
		}
		c.Close()
		time.Sleep(4 * time.Minute)
		d.phase("j2", "parked")

		c = ci("w2")
		if a := c.good(wire.KindSubmit, request("more", 1)); a.Job.ID != "j52" || a.Job.Phase != "queued" {
			t.Errorf("one more: %+v", a.Job)
		}
		d.phase("j1", "parked")
		d.phase("j2", "expired")
		d.phase("j3", "parked")
		if jobs := read[view.Job](t, d.files, store.Jobs); len(jobs) != 1 || jobs[0].ID != "j2" || jobs[0].Result != "expired" || len(jobs[0].Moments) != 3 {
			t.Errorf("the history has %+v", jobs)
		}
		back := ci("w1")
		back.refused(wire.KindWait, wire.Wait{ID: "j2", Runs: true}, 4, "j2 has ended: expired")
		if a := back.good(wire.KindSubmit, request("k0", 1)); a.Job.ID != "j2" || a.Job.Result != "expired" {
			t.Errorf("sent again: %+v", a.Job)
		}

		for i := range 49 {
			c.good(wire.KindSubmit, request(fmt.Sprint("n", i), 1))
		}
		c.refused(wire.KindSubmit, request("over", 1), 2, "none of them is parked")
		d.phase("j1", "parked")
		if jobs := read[view.Job](t, d.files, store.Jobs); len(jobs) != 50 || jobs[49].ID != "j51" {
			t.Errorf("%d have ended", len(jobs))
		}
	})
}
