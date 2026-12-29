package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/board"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/store"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// noGate: the connection still has to say it.
var noGate = wire.Gate{}

// oldest is the oldest language that the controller speaks: the one before its own. The first one is 1.
const oldest = max(wire.Proto-1, 1)

// leastRound is the least that an agent is told as Round, see wire.Welcome.
const leastRound = 5 * time.Second

// listen reads a connection to its end. Every line passes here, so this is where the rights of the role are looked at.
func (c *Controller) listen(k *conn) {
	defer c.on(c.deciding, func() { c.leave(k) })
	defer k.close()
	lines := wire.NewReader(k.rw, wire.MostCommand)
	limit := c.o.Conf.Sched.Times.HolderLost
	silent := time.AfterFunc(limit, func() { k.bye(true, fmt.Sprintf("nothing was heard for %s", view.Lasts(limit))) })
	defer silent.Stop()
	next := func() (wire.Line, error) {
		l, err := lines.Next()
		silent.Reset(limit)
		return l, err
	}

	if k.gate == noGate {
		g, err := opened(next())
		if err != nil {
			c.refuse(k, err)
			c.drain(k)
			return
		}
		if !c.opens(k, g) {
			c.refuse(k, &away{fmt.Sprintf("%d connections with this key are open, more are not taken: try again when some of them have ended", mostOfAKey), true})
			c.drain(k)
			return
		}
	}
	if k.gate.Role == wire.Agent {
		lines.Limit(wire.MostReport)
	}
	first, err := next()
	if k.gate.Role == wire.Agent && err == nil && first.Kind == wire.KindGauge {
		c.second(k, first, next)
		return
	}
	h, err := greeted(first, err)
	if err == nil {
		k.hello = h
		if !c.on(c.deciding, func() { err = c.join(k) }) {
			c.drain(k) // the Bye is on its way
			return
		}
	}
	if err != nil {
		c.refuse(k, err)
		c.drain(k)
		return
	}

	for {
		l, err := next()
		came := time.Now()
		switch {
		case errors.Is(err, wire.ErrForm):
			k.answer(l.N, wire.Answer{Code: codeInvalid, Reason: "this line is not a message"})
		case errors.Is(err, wire.ErrLong):
			k.put(wire.KindAnswer, 0, wire.Answer{Code: codeInvalid, Reason: "the line is too long"}, true)
			c.drain(k)
			return
		case err != nil:
			return
		case !wire.May(k.gate.Role, l.Kind):
			k.answer(l.N, wire.Answer{Code: codeInvalid, Reason: fmt.Sprintf("the role %s may not send %q, or this controller does not know it", k.gate.Role, l.Kind)})
		case l.Kind == wire.KindRead:
			c.on(c.reading, func() { c.look(k, l) })
		default:
			c.on(c.deciding, func() { c.take(k, l, came) })
		}
	}
}

// refuse ends a connection that has not been welcomed. Trying again helps only where an away says so.
func (c *Controller) refuse(k *conn, why error) {
	var v *away
	switch {
	case errors.As(why, &v):
		// The reason stands in the answer too: that is where the other version looks for the code.
		k.say(wire.KindAnswer, 0, wire.Answer{Code: codeAway, Reason: v.reason})
		k.bye(v.again, v.reason)
	default:
		k.bye(false, why.Error())
	}
	c.o.Log(fmt.Sprintf("refused a connection, role %q, machine %q: %v", k.gate.Role, k.hello.Machine, why))
}

// drain throws away what still comes until the connection is closed: a side that is writing would otherwise miss the last line.
func (c *Controller) drain(k *conn) {
	b := make([]byte, 4<<10)
	for {
		if _, err := k.rw.Read(b); err != nil {
			return
		}
	}
}

// errGone: the connection ended before it said who it is.
var errGone = errors.New("it ended before it said who it is")

// opened reads the Gate. It is taken only as the first line of a connection: that one is written by the gateway, and all others by
// the program behind it.
func opened(l wire.Line, err error) (g wire.Gate, _ error) {
	switch {
	case err != nil && !errors.Is(err, wire.ErrForm) && !errors.Is(err, wire.ErrLong):
		return g, errGone
	case err != nil || l.Kind != wire.KindGate || json.Unmarshal(l.Body, &g) != nil:
		return noGate, errors.New("the first line has to be the one that dmc gateway writes")
	}
	switch g.Role {
	case wire.Owner, wire.View:
		return g, nil
	case wire.CI, wire.Agent:
		if g.Machine == "" { // it would speak for every machine
			return noGate, fmt.Errorf("the role %s needs the machine of its key: dmc gateway --role %s --machine <name>", g.Role, g.Role)
		}
		return g, nil
	}
	return noGate, fmt.Errorf("there is no role %q", g.Role)
}

func greeted(l wire.Line, err error) (h wire.Hello, _ error) {
	switch {
	case err != nil && !errors.Is(err, wire.ErrForm) && !errors.Is(err, wire.ErrLong):
		return h, errGone
	case err != nil || l.Kind != wire.KindHello || json.Unmarshal(l.Body, &h) != nil:
		return h, errors.New("the program has to begin with hello")
	case len(h.Who) > sched.LongestName || len(h.Machine) > sched.LongestName || len(h.Version) > sched.LongestName:
		return h, fmt.Errorf("the command, the machine and the version in hello must have names of at most %d bytes", sched.LongestName)
	}
	return h, nil
}

// away refuses a connection with code 69: the two programs do not understand each other, or there are too many connections.
type away struct {
	reason string
	again  bool
}

func (v *away) Error() string { return v.reason }

// join welcomes a connection, in the loop. An error refuses it, and then the one that has its name now stays.
func (c *Controller) join(k *conn) error {
	agent, h := k.gate.Role == wire.Agent, k.hello
	bound := agent || k.gate.Role == wire.CI || k.gate.Machine != ""
	switch {
	case bound && h.Machine != k.gate.Machine:
		return fmt.Errorf("this key is for the machine %q, but client.toml there says %q", k.gate.Machine, h.Machine)
	case agent && c.node(h.Machine) < 0:
		return fmt.Errorf("the machine %q is not configured on the controller", h.Machine)
	case agent && c.o.Conf.Sched.Machines[c.node(h.Machine)].Parent != "":
		return fmt.Errorf("%s lies inside another machine, and the agent of that one reads it", h.Machine)
	case h.Proto > wire.Proto:
		// An agent stays and tries again: the controller will be updated.
		return &away{fmt.Sprintf("this dmc (%s) is too new for the controller (%s): update the controller", h.Version, c.o.Version), agent}
	case h.Proto < oldest && !agent:
		return &away{fmt.Sprintf("this dmc (%s) is too old for the controller (%s): update it", h.Version, c.o.Version), false}
	}
	k.outdated = h.Proto < oldest
	if name := k.name(); name != "" {
		if older := c.names[name]; older != nil {
			if older.gate.Role != k.gate.Role || older.hello.Machine != h.Machine {
				return errors.New("another command has this name, with another key or on another machine")
			}
			c.lost(older)
			older.bye(false, "a newer connection with the same name has taken its place")
			delete(c.conns, older) // what it still says is not used
		}
		c.names[name] = k
	}
	c.conns[k] = true

	t := c.o.Conf.Timing
	w := wire.Welcome{Proto: wire.Proto, Version: c.o.Version, Beat: t.Beat.Milliseconds(), Answer: t.Answer.Milliseconds(), Round: t.Refresh.Milliseconds(), Offset: c.o.Conf.Offset}
	if !agent {
		k.say(wire.KindWelcome, 0, w)
		c.back(k)
		return nil
	}
	c.live(func(l *board.Live) { delete(l.Gauges, h.Machine) }) // it may be another version now
	w.Round, w.Refresh = max(leastRound, t.Refresh).Milliseconds(), t.Refresh.Milliseconds()
	w.Watch = c.watched(h.Machine)
	k.say(wire.KindWelcome, 0, w)
	c.show(k) // also when there is none: the agent does not report before
	c.agents(func(a map[string]board.Heard) {
		a[h.Machine] = board.Heard{Version: h.Version, Outdated: k.outdated, At: c.o.Now()}
	})
	c.owe(store.Event{Time: c.now.Load().Made.UTC().Round(0), What: "agent", Machine: h.Machine, Text: h.Version})
	c.settle()
	c.o.Log(fmt.Sprintf("the agent on %s is here, version %s", h.Machine, h.Version))
	return nil
}

// leave forgets a connection that has ended, in the loop.
func (c *Controller) leave(k *conn) {
	c.lost(k)
	if !c.conns[k] {
		return // never welcomed, or replaced
	}
	delete(c.conns, k)
	if name := k.name(); name != "" {
		delete(c.names, name)
	}
	if k.gate.Role == wire.Agent {
		c.agents(func(a map[string]board.Heard) { delete(a, k.hello.Machine) })
		c.owe(store.Event{Time: c.now.Load().Made.UTC().Round(0), What: "agent-gone", Machine: k.hello.Machine})
		c.settle()
		c.o.Log("the agent on " + k.hello.Machine + " is gone")
	}
}

// agents changes the list of the agents that are connected. It stands only in Live, which is not stored, so this goes past
// [Controller.change] and also when the disk takes nothing.
func (c *Controller) agents(f func(a map[string]board.Heard)) {
	n := *c.now.Load()
	n.Made, n.Live = c.o.Now(), copied(n.Live)
	f(n.Live.Agents)
	c.now.Store(&n)
}

// node returns the index of a machine in the configuration, or -1.
func (c *Controller) node(name string) int {
	return slices.IndexFunc(c.o.Conf.Sched.Machines, func(m sched.MachineConfig) bool { return m.Name == name })
}

// inside tells whether a machine is outer or lies in it. One that is not configured is only itself.
func (c *Controller) inside(name, outer string) bool {
	for name != "" && name != outer {
		i := c.node(name)
		if i < 0 {
			return false
		}
		name = c.o.Conf.Sched.Machines[i].Parent
	}
	return name != ""
}

// outermost returns the machine around a machine, or itself.
func (c *Controller) outermost(name string) string {
	for i := c.node(name); i >= 0 && c.o.Conf.Sched.Machines[i].Parent != ""; i = c.node(name) {
		name = c.o.Conf.Sched.Machines[i].Parent
	}
	return name
}

// watched lists the machines that the agent on this one reads.
func (c *Controller) watched(root string) (out []wire.Watched) {
	for i, m := range c.o.Conf.Sched.Machines {
		if c.inside(m.Name, root) {
			docker := slices.ContainsFunc(c.o.Conf.Sched.Runners, func(r sched.RunnerConfig) bool {
				return r.Machine == m.Name && slices.Contains(r.Labels, "docker")
			})
			out = append(out, wire.Watched{Name: m.Name, Kind: c.o.Conf.Kinds[i], Temp: m.MaxTempC > 0, Docker: docker})
		}
	}
	return out
}

// seats lists the seats on a machine and inside it, in the order in which they were given.
func (c *Controller) seats(root string) []wire.Watch {
	n, out := c.now.Load(), []wire.Watch{}
	for _, j := range n.State.Jobs() {
		if j.Phase == sched.PhaseEnded || !c.inside(j.Machine, root) { // a ticket has no machine
			continue
		}
		w := wire.Watch{ID: j.ID, Project: j.Project, Machine: j.Machine, Given: view.Amount(j.Given), Containers: j.Containers, Compose: j.ComposeProject,
			Name: j.Name, Started: shown(n, j.Started), Gauge: slices.ContainsFunc(c.gauges.waits, func(o *gaugeWait) bool { return o.job == j.ID })}
		if len(w.Containers) > 0 || w.Compose != "" {
			w.Old = n.Side.Jobs[j.ID].Old
			w.Look = w.Old == nil
		}
		out = append(out, w)
	}
	return out
}
