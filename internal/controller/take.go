package controller

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/board"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// take answers one line in the loop, which has come at that time. [Controller.listen] has looked at the role already.
func (c *Controller) take(k *conn, l wire.Line, came time.Time) {
	if !c.conns[k] {
		return // a newer connection has replaced it while the line was on its way
	}
	if why := c.foreign(k, l); why != "" {
		k.answer(l.N, wire.Answer{Code: int(sched.CodeImpossible), Reason: why})
		return
	}
	if l.Kind == wire.KindGauge { // its answer can come later
		c.gauge(k, l)
		return
	}
	c.by = k
	a := c.handle(k, l)
	c.by = nil
	if l.Kind == wire.KindReport {
		a.Took = max(time.Since(came).Microseconds(), 1)
		a.Here, a.Offer = c.here(k), c.offer(k)
	}
	k.answer(l.N, a)
	c.settle() // only now: the lines take as long as the state
}

// handle does what a line asks for.
func (c *Controller) handle(k *conn, l wire.Line) wire.Answer {
	switch l.Kind {
	case wire.KindSubmit:
		return c.submit(k, l)
	case wire.KindWait:
		return c.wait(k, l)
	case wire.KindLeave:
		return c.giveUp(k, l)
	case wire.KindHold:
		return c.hold(k, l)
	case wire.KindDone:
		return c.done(k, l)
	case wire.KindRelease:
		return c.one(l, func(id string) sched.Event { return sched.Release{ID: id} })
	case wire.KindCancel:
		return c.one(l, func(id string) sched.Event { return sched.Cancel{ID: id} })
	case wire.KindDrop:
		return c.drop(k, l)
	case wire.KindPause:
		return c.pause(k, l)
	case wire.KindAllow:
		return c.allow(k, l)
	case wire.KindReport:
		return c.report(k, l)
	case wire.KindSeen:
		return c.seen(l)
	case wire.KindLimited:
		return c.limited(l)
	case wire.KindGauged:
		return c.gauged(k, l)
	}
	return wire.Answer{Code: codeInvalid, Reason: fmt.Sprintf("this controller does not know %q", l.Kind)} // wire.May has more than this
}

// foreign says why a connection may not speak of the job that a line names. A key with a machine speaks only for that one and what
// is inside it: CI for the jobs that were typed there, an agent for the seats there. Every line that names a job has its ID in the
// same field, and it is read here as it is read later; a body that cannot be read, or a job that is not known, is refused there.
func (c *Controller) foreign(k *conn, l wire.Line) string {
	if k.gate.Role == wire.Owner {
		return ""
	}
	var one wire.One
	if json.Unmarshal(l.Body, &one) != nil || one.ID == "" {
		return ""
	}
	j, known := c.now.Load().State.Job(one.ID)
	if !known {
		return ""
	}
	where, what := j.From, "was asked for on"
	if k.gate.Role == wire.Agent {
		where, what = j.Machine, "has its seat on"
	}
	if c.inside(where, k.gate.Machine) {
		return ""
	}
	return fmt.Sprintf("%s %s %s, and this key speaks only for %s", j.ID, what, cmp.Or(where, "no machine"), k.gate.Machine)
}

// body reads the body of a line. problem is empty when it could be read.
func body[T any](l wire.Line) (v T, problem string) {
	if err := json.Unmarshal(l.Body, &v); err != nil {
		return v, fmt.Sprintf("the body of %q cannot be read: %v", l.Kind, err)
	}
	return v, ""
}

// report takes in one round of an agent.
func (c *Controller) report(k *conn, l wire.Line) wire.Answer {
	r, problem := body[wire.Report](l)
	if problem == "" {
		problem = c.bounded(&r)
	}
	root := k.gate.Machine
	computer, ping := known(r.Computer), time.Duration(0)
	if r.Ping > 0 && r.Ping < time.Hour.Microseconds() { // only shown, as the computer
		ping = time.Duration(r.Ping) * time.Microsecond
	}
	var killed map[string]map[string]int64
	used := false
	res, err := c.change(func(n *board.Now) sched.Result {
		res := sched.Result{Code: sched.CodeInvalid, Reason: problem}
		if problem == "" {
			res = apply(n, c.event(k, r, n.Made))
		}
		n.Live = copied(n.Live)
		if used = len(res.Used) > 0; used {
			// Of a report that names a twin only the other machines count, here as in package sched.
			r.Readings = slices.DeleteFunc(r.Readings, func(in wire.Reading) bool { return !slices.Contains(res.Used, in.Machine) })
			r.NotRunning = slices.DeleteFunc(r.NotRunning, func(m string) bool { return !slices.Contains(res.Used, m) })
			seen(n, r)
			killed = c.kills(n, r)
		}
		if computer == nil {
			computer = n.Live.Agents[root].Computer
		}
		n.Live.Agents[root] = board.Heard{Version: k.hello.Version, Outdated: k.outdated, Refused: cut(res.Reason), Computer: computer, Ping: ping, Direct: r.Direct, At: n.Made}
		return res
	})
	if err != nil {
		// Nothing of it counts, but the agent is there: for as long as nothing can be stored it would look lost.
		n := *c.now.Load()
		n.Live = copied(n.Live)
		h := n.Live.Agents[root]
		h.Ping, h.At = ping, c.o.Now()
		n.Live.Agents[root] = h
		c.now.Store(&n)
		return unstored(err)
	}
	if used {
		k.reported = true
		maps.Copy(c.oom, killed)
		for _, in := range r.Readings {
			c.used[in.Machine] = in.Used
		}
		c.giveBack(k, r.Works)
	}
	return wire.Answer{Code: int(res.Code), Reason: res.Reason}
}

// known takes from an agent what it says of its computer. It is only shown, so what makes no sense is left out and refuses nothing.
func known(said *wire.Computer) *wire.Computer {
	if said == nil {
		return nil
	}
	out := &wire.Computer{Addresses: []string{}}
	if len(said.Host) <= longestHost {
		out.Host = said.Host
	}
	for _, text := range said.Addresses[:min(len(said.Addresses), wire.MostAddresses)] {
		if a, err := netip.ParseAddr(text); err == nil && a.Zone() == "" { // a zone can be any text
			out.Addresses = append(out.Addresses, a.String())
		}
	}
	return out
}

// longestHost is that of a name in DNS.
const longestHost = 253

// offFor is how long a machine has to be seen off before its jobs are over.
const offFor = 5 * time.Second

// offNow tells whether package sched shall hear that a machine is off. It ends the jobs there with the second report of it in a row,
// and with a short refresh time those two can lie in one hiccup. So the first ones become a trouble, which closes the machine too, until
// the second one falls at the end of offFor.
func (c *Controller) offNow(k *conn, machine string, at time.Time) bool {
	since, before := k.off[machine]
	if !before {
		if k.off == nil {
			k.off = map[string]time.Time{}
		}
		k.off[machine], since = at, at
	}
	return at.Sub(since) >= offFor-c.o.Conf.Timing.Refresh
}

// event makes the report that package sched knows. That one refuses it when it names a machine of another agent.
func (c *Controller) event(k *conn, r wire.Report, at time.Time) sched.Report {
	maps.DeleteFunc(k.off, func(m string, _ time.Time) bool { return !slices.Contains(r.NotRunning, m) })
	off, notYet := []string(nil), []string(nil)
	for _, m := range r.NotRunning {
		if c.offNow(k, m, at) {
			off = append(off, m)
		} else {
			notYet = append(notYet, m)
		}
	}
	ev := sched.Report{Machine: k.gate.Machine, NewConnection: !k.reported, NotRunning: off}
	for _, in := range r.Readings {
		ev.Readings = append(ev.Readings, sched.Reading{Machine: in.Machine, Boot: in.Boot, Docker: in.Docker,
			Total: sched.Level(in.Total), Used: sched.Level(in.Used), FreeDisk: in.Disk, TempC: in.TempC})
	}
	for _, t := range r.Troubles {
		ev.Troubles = append(ev.Troubles, sched.Trouble(t))
	}
	if k.outdated {
		ev.Troubles = nil // in their place: of two for one machine the whole report would be refused
		for _, w := range c.watched(k.gate.Machine) {
			if !slices.Contains(r.NotRunning, w.Name) {
				ev.Troubles = append(ev.Troubles, sched.Trouble{Machine: w.Name, Reason: "its agent needs an update"})
			}
		}
	}
	for _, m := range notYet {
		ev.Troubles = append(ev.Troubles, sched.Trouble{Machine: m, Reason: "it does not run"})
	}
	for _, w := range r.Works {
		j := sched.JobReading{ID: w.ID, Use: sched.Amount(w.Use)}
		for _, p := range w.Parts {
			j.Work = append(j.Work, p.Name)
		}
		ev.Jobs = append(ev.Jobs, j)
	}
	return ev
}

// seen puts the work of a report that was used in the place of what was seen on the same machines before. Of a machine that was not
// read, the last work stays, as in package sched.
func seen(n *board.Now, r wire.Report) {
	read := slices.Clone(r.NotRunning)
	for _, in := range r.Readings {
		read = append(read, in.Machine)
	}
	here := func(id string) bool {
		j, known := n.State.Job(id)
		return !known || j.Phase == sched.PhaseEnded || slices.Contains(read, j.Machine)
	}
	maps.DeleteFunc(n.Live.Parts, func(id string, _ []view.Part) bool { return here(id) })
	maps.DeleteFunc(n.Live.Held, func(id string, _ board.Held) bool { return here(id) })
	for _, w := range r.Works {
		if j, _ := n.State.Job(w.ID); j.Phase != sched.PhaseEnded && slices.Contains(read, j.Machine) {
			n.Live.Parts[w.ID] = w.Parts
			if h := held(w); h != (board.Held{}) {
				n.Live.Held[w.ID] = h
			}
		}
	}
	n.Live.Strays = slices.DeleteFunc(n.Live.Strays, func(s view.Stray) bool { return slices.Contains(read, s.Machine) })
	for _, s := range r.Strays {
		if slices.Contains(read, s.Machine) {
			n.Live.Strays = append(n.Live.Strays, s)
		}
	}
	at := func(s view.Stray) int {
		return slices.IndexFunc(n.Conf.Sched.Machines, func(m sched.MachineConfig) bool { return m.Name == s.Machine })
	}
	// Whichever agent spoke last, the list looks the same.
	slices.SortStableFunc(n.Live.Strays, func(a, b view.Stray) int { return cmp.Compare(at(a), at(b)) })
	// The last list of a machine that cannot be read would say of drives that are gone that they are there. Its reason names them.
	for _, t := range r.Troubles {
		delete(n.Live.Drives, t.Machine)
	}
	for _, in := range r.Readings {
		if list := knownDrives(in.Drives); list != nil {
			n.Live.Drives[in.Machine] = list
		} else {
			delete(n.Live.Drives, in.Machine)
		}
		// Like the free space from the same reading, it stays while the machine cannot be read. A size that makes no sense is left out.
		if len(in.Drives) == 0 && in.DiskSize > 0 && in.DiskSize >= in.Disk {
			n.Live.Sizes[in.Machine] = in.DiskSize
		} else {
			delete(n.Live.Sizes, in.Machine)
		}
	}
}

// knownDrives takes from an agent what it says of its drives. As its computer they are only shown, so a list that makes no sense refuses
// nothing. But it is left out whole: without one of its drives it would say that this one does not exist.
func knownDrives(said []view.Drive) (list []view.Drive) {
	if len(said) > conf.MostDrives {
		return nil
	}
	for _, d := range said {
		if key, _ := conf.WrongDrive(d.Name, d.Kind); key != "" || slices.ContainsFunc(list, func(o view.Drive) bool { return o.Name == d.Name }) {
			return nil
		}
		switch {
		case d.Gone:
			d.Size, d.Free = 0, nil
		case d.Size <= 0 || d.Free == nil || *d.Free < 0:
			return nil
		}
		list = append(list, d)
	}
	return list
}

// copied returns a Live whose lists can be changed.
func copied(l *board.Live) *board.Live {
	return &board.Live{Agents: maps.Clone(l.Agents), Parts: maps.Clone(l.Parts), Strays: slices.Clone(l.Strays), Drives: maps.Clone(l.Drives), Sizes: maps.Clone(l.Sizes),
		Held: maps.Clone(l.Held), Speeds: l.Speeds, Gauges: l.Gauges}
}
