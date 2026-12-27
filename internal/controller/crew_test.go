package controller

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/sched"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// call sends a request and returns the answer to it. What the controller says on its own meanwhile is kept in told.
func (p *peer) call(kind string, body any) wire.Answer {
	p.t.Helper()
	p.n++
	p.say(kind, p.n, body)
	for l := range p.lines {
		if l.Kind == wire.KindAnswer && l.N == p.n {
			return decode[wire.Answer](p.t, l)
		}
		p.told = append(p.told, l)
	}
	p.t.Fatalf("the connection ended before %s was answered: %v", kind, p.told)
	return wire.Answer{}
}

// good is call for something that has to go well.
func (p *peer) good(kind string, body any) wire.Answer {
	p.t.Helper()
	a := p.call(kind, body)
	if a.Code != 0 {
		p.t.Fatalf("%s %+v: code %d, %s", kind, body, a.Code, a.Reason)
	}
	return a
}

// hears returns what the controller has said on its own since the last time, of one kind.
func (p *peer) hears(kind string) (out []string) {
	p.t.Helper()
	synctest.Wait()
	for more := true; more; {
		select {
		case l, open := <-p.lines:
			if more = open; open {
				p.told = append(p.told, l)
			}
		default:
			more = false
		}
	}
	for _, l := range p.told {
		if l.Kind == kind {
			out = append(out, string(l.Body))
		}
	}
	p.told = nil
	return out
}

func parse[T any](t *testing.T, body string) T {
	t.Helper()
	return decode[T](t, wire.Line{Body: json.RawMessage(body)})
}

// crew are the agents of all machines, and commands that send their signs.
type crew struct {
	*desk
	agents map[string]*peer
	works  map[string][]wire.Work // by agent: what each sees
	beats  []func()               // every 30 seconds
	off    []string               // inner machines that do not run
	boot   string                 // another one: the machines have restarted
	silent map[string]bool        // agents that say nothing
	sent   int
}

// staff connects all agents and lets them report until the machines are open.
func (d *desk) staff() *crew {
	d.Helper()
	w := &crew{desk: d, agents: map[string]*peer{}, works: map[string][]wire.Work{}, silent: map[string]bool{}}
	for _, name := range []string{"win-1", "linux-1", "lab-1"} {
		w.agents[name] = d.agent(name)
	}
	w.pass(70 * time.Second)
	for _, m := range d.owner().queue().Machines {
		if !m.Open {
			d.Fatalf("%s is closed: %+v", m.Name, m.Closed)
		}
	}
	return w
}

// pass lets time go by, with a round of every agent each 5 seconds.
func (w *crew) pass(long time.Duration) {
	w.Helper()
	for end := time.Now().Add(long); time.Now().Before(end); {
		time.Sleep(5 * time.Second)
		w.round()
		if w.sent++; w.sent%6 == 0 {
			for _, beat := range w.beats {
				beat()
			}
		}
	}
	synctest.Wait()
}

func (w *crew) round() {
	w.Helper()
	for _, name := range []string{"win-1", "linux-1", "lab-1"} {
		if w.silent[name] {
			continue
		}
		machines := []string{name}
		if name == "win-1" && w.off == nil {
			machines = append(machines, "win-1/wsl")
		}
		r := round(machines...)
		for i := range r.Readings {
			r.Readings[i].Boot += w.boot
		}
		r.NotRunning, r.Works = nil, w.works[name]
		if name == "win-1" {
			r.NotRunning = w.off
		}
		w.agents[name].good(wire.KindReport, r)
	}
}

// command connects a command, with a name of its own.
func (d *desk) command(who, machine string) *peer {
	d.Helper()
	h := hello(machine)
	h.Who = who
	p := d.enter(wire.Gate{Role: wire.Owner}, h)
	p.expect(wire.KindWelcome)
	return p
}

// request is a job for linux-1, which has 62 GiB for jobs.
func request(key string, mem int64) wire.Submit {
	return wire.Submit{Key: key, Runs: true, Project: "shop", Name: "test", Description: "A test", Asked: view.Amount{CPU: 1000, Mem: mem << 30}, Runner: "linux-1"}
}

// job returns a job of the overview, or an ended one.
func (d *desk) job(id string) view.Job {
	d.Helper()
	p := d.owner()
	defer p.Close()
	a := p.good(wire.KindRead, wire.Read{What: "job", ID: id})
	var v view.Answer
	if err := json.Unmarshal(a.View, &v); err != nil {
		d.Fatal(err)
	}
	return *v.Job
}

// phase makes sure of the phase of a job, or of its result when it has ended.
func (d *desk) phase(id, want string) {
	d.Helper()
	j := d.job(id)
	if got := j.Phase + j.Result; got != want && j.Result != want {
		d.Errorf("%s is %s %s (%s), want %s", id, j.Phase, j.Result, j.Why, want)
	}
}

// steps are the words of all moments of a job.
func (d *desk) steps(id string) (out []string) {
	d.Helper()
	for _, m := range d.job(id).Moments {
		out = append(out, m.What)
	}
	return out
}

func seen1(id, name string) []wire.Work {
	return []wire.Work{{ID: id, Use: view.Amount{CPU: 2000, Mem: 3 << 30}, Parts: []view.Part{{Kind: "container", Name: name}}}}
}

func exit(code int64) *int64 { return &code }

// seatsIn lists the seats of a stored state.
func seatsIn(d interface{ Fatal(...any) }, f *folder) (out []sched.Job) {
	f.mu.Lock()
	last := f.last
	f.mu.Unlock()
	if last == nil {
		return nil
	}
	s, err := sched.Restore(office().Sched, last.Sched)
	if err != nil {
		d.Fatal(err)
	}
	for _, j := range s.Jobs() {
		if j.Machine != "" && j.Phase != sched.PhaseEnded {
			out = append(out, j)
		}
	}
	return out
}
