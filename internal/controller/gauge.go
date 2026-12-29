package controller

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/board"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// This is the only place that lets somebody measure how fast a line is, see wire/gauge.go for what is said. The controller neither begins
// a measurement nor carries a byte of it: it says yes to one at a time, and when that has to stop.
//
// Nothing here is stored, and package sched knows nothing of it: a seat never waits for a measurement.

// All times of it.
const (
	gaugeAgain  = 30 * time.Minute // between two begins of one line, whatever became of the first
	gaugeFailed = 4 * time.Hour    // no job waits for a line that has failed before a job
	gaugeKey    = 5 * time.Second  // a key can be used for so long
	gaugeLost   = 5 * time.Second  // after the one who measures has gone without a word: the other end stops by itself in this time
	gaugeHand   = time.Minute      // the same for dmc speedtest: the door measures for longer
	gaugeAgent  = 2 * time.Second  // before a job, for the agent of its machine
	gaugeMost   = time.Minute      // a command has the place: both ends have stopped long before, and it does not say so
	gaugeByHand = 2 * time.Minute  // the same for dmc speedtest

	codeNotNow = 75 // of the answer to somebody who may not measure

	mostPairs = 100     // lines between two computers that are remembered
	mostBits  = 1e12    // more than that is no speed
	mostAgo   = 1 << 40 // milliseconds; a time can hold it
)

// gauges belongs to the loop.
type gauges struct {
	lines map[board.Way]*gaugeLine
	turn  *gaugeTurn   // nil: the place is free
	waits []*gaugeWait // commands that have no answer yet
}

// gaugeLine is what counts for the next time.
type gaugeLine struct {
	begun  time.Time
	failed time.Time // before a job
	cut    bool      // the last one had to make room for a job. That is no failure
}

// gaugeTurn is who has the place.
type gaugeTurn struct {
	way  board.Way
	job  string // it is made before this one begins; empty: before none
	key  string // of an agent, until it is used
	by   *conn  // hears when it has to stop: the gateway or the door of an agent, or a command. nil: the key is not used yet, or it is lost
	who  string // the name of by, when that is a command: it may come again
	told bool   // it has to stop: by has heard it, or will when it is back
	gone int    // how often by was lost

	hand  bool // it is for dmc speedtest
	force bool // likewise: no job ends it
}

// gaugeWait is a command that has asked, and whose answer waits for the agent of the machine.
type gaugeWait struct {
	k     *conn
	n     int64 // of its line
	job   string
	way   board.Way
	begun bool // the agent has a key for it
}

// gauge answers a line that asks for the place.
func (c *Controller) gauge(k *conn, l wire.Line) {
	g, problem := body[wire.Gauge](l)
	agent := k.gate.Role == wire.Agent
	switch {
	case problem != "":
	case g.Key != "":
		problem = "a key is only for the first line of a second connection"
	case agent && (g.Job != "" || g.To != "" || g.Force):
		problem = "an agent does not ask for a job"
	case agent:
	case (g.To != "" || g.Force) && k.gate.Role != wire.Owner: // in the words of [Controller.listen] for a role: dmc speedtest knows them from those of an older controller
		problem = fmt.Sprintf("the role %s may not have a line measured by hand", k.gate.Role)
	case g.To != "" && g.Job == "":
	case g.Job == "" || g.To != "" || g.Force:
		problem = "say for which job"
	}
	switch {
	case problem != "":
		k.answer(l.N, wire.Answer{Code: codeInvalid, Reason: problem})
	case agent:
		c.gaugeOfAgent(k, l.N)
	case g.To != "":
		c.gaugeByHand(k, l.N, g)
	default:
		c.gaugeOfCommand(k, l.N, g.Job)
	}
}

// notNow answers somebody who may not measure at the moment.
func notNow(k *conn, n int64, why string) {
	k.answer(n, wire.Answer{Code: codeNotNow, Reason: why})
}

func (c *Controller) gaugeOfAgent(k *conn, n int64) {
	way := board.Way{From: k.gate.Machine}
	c.live(func(l *board.Live) { l.Gauges[way.From] = true })
	job := ""
	i := slices.IndexFunc(c.gauges.waits, func(w *gaugeWait) bool { return w.way.To == way.From && !w.begun })
	if i >= 0 {
		job = c.gauges.waits[i].job
	}
	if why := c.noGauge(way, job, false); why != "" {
		notNow(k, n, why)
		if i >= 0 {
			c.goesOn(c.gauges.waits[i])
		}
		return
	}
	if i >= 0 {
		c.gauges.waits[i].begun = true
	}
	t := c.begins(way, job)
	t.key = rand.Text()
	k.answer(n, wire.Answer{Key: t.key})
	c.after(gaugeKey, func() {
		if c.gauges.turn == t && t.by == nil && t.key != "" {
			c.freed()
		}
	})
}

// gaugeByHand is for dmc speedtest. A line that is typed out is measured at once, whatever was before; only one that is measured already and,
// without force, a job are in its way.
func (c *Controller) gaugeByHand(k *conn, n int64, g wire.Gauge) {
	if c.node(g.To) < 0 {
		k.answer(n, wire.Answer{Code: int(sched.CodeImpossible), Reason: "there is no machine " + g.To})
		return
	}
	way := board.Way{From: k.hello.Machine, To: c.outermost(g.To)}
	there := c.there(way.To)
	switch {
	case c.outermost(way.From) == way.To: // where it is typed. A machine inside that computer has another ssh, so its line is one of its own
		way.To, there = "", ""
	case there == "":
		k.answer(n, wire.Answer{Code: codeAway, Reason: "no agent is connected on " + way.To})
		return
	}
	if t := c.gauges.turn; t != nil && t.by == k && t.hand && t.way == way { // the yes was lost with the connection before
		k.answer(n, wire.Answer{There: there, To: way.To})
		return
	}
	if other := c.jobAt(way, ""); other != "" && !g.Force {
		notNow(k, n, other+" has a seat on one of the two computers")
		return
	}
	if c.gauges.turn != nil {
		notNow(k, n, "another line is measured just now. Try again in some seconds")
		return
	}
	t := c.begins(way, "")
	t.by, t.who, t.hand, t.force = k, k.name(), true, g.Force
	k.answer(n, wire.Answer{There: there, To: way.To})
	c.most(t, gaugeByHand)
}

// most takes the place from a command that has it for too long and says nothing.
func (c *Controller) most(t *gaugeTurn, long time.Duration) {
	c.after(long, func() {
		if c.gauges.turn == t {
			c.stop(t)
			c.fails(t)
			c.freed()
		}
	})
}

// gaugeOfCommand is asked before a job begins. When its agent has a line that is worth a measurement, that comes first, and the answer
// later: the loop does not wait for it.
func (c *Controller) gaugeOfCommand(k *conn, n int64, job string) {
	// Those lines have the job in another field than all others, so whether it may be named is looked at here.
	id, _ := json.Marshal(wire.One{ID: job})
	if why := c.foreign(k, wire.Line{Body: id}); why != "" {
		k.answer(n, wire.Answer{Code: int(sched.CodeImpossible), Reason: why})
		return
	}
	j, known := c.now.Load().State.Job(job)
	if !known {
		k.answer(n, wire.Answer{Code: codeGone, Reason: "there is no ticket or seat " + job})
		return
	}
	w := &gaugeWait{k: k, n: n, job: job, way: board.Way{From: k.hello.Machine, To: c.outermost(j.Machine)}}
	why := c.cannot(w)
	if why == "" && slices.ContainsFunc(c.gauges.waits, func(o *gaugeWait) bool { return o.k == k || o.job == job }) {
		notNow(k, n, "this command waits for an answer already")
		return
	}
	if t := c.gauges.turn; why == "" && t != nil && t.by == k && t.job == job { // as in gaugeByHand
		k.answer(n, wire.Answer{There: c.there(w.way.To), To: w.way.To})
		return
	}
	line := board.Way{From: w.way.To}
	agent := c.names["agent "+line.From]
	if why != "" || agent == nil || !c.now.Load().Live.Gauges[line.From] || c.noGauge(line, job, true) != "" {
		c.goesOn(w)
		return
	}
	c.gauges.waits = append(c.gauges.waits, w)
	c.show(agent) // with the mark for this seat
	c.after(gaugeAgent, func() { c.tooLong(w) })
}

// tooLong ends the time of the agent. One that has not even begun says nothing about its line.
func (c *Controller) tooLong(w *gaugeWait) {
	switch t := c.gauges.turn; {
	case !slices.Contains(c.gauges.waits, w):
	case w.begun && t != nil && t.job == w.job:
		c.gauges.lines[t.way].failed = c.o.Now()
		c.stop(t) // the answer comes when it has stopped
	default:
		c.goesOn(w)
	}
}

// goesOn answers a command now: the agent has done its part, or there is none.
func (c *Controller) goesOn(w *gaugeWait) {
	c.gauges.waits = slices.DeleteFunc(c.gauges.waits, func(o *gaugeWait) bool { return o == w })
	if agent := c.names["agent "+w.way.To]; agent != nil {
		c.show(agent)
	}
	if !c.conns[w.k] {
		return
	}
	why := c.cannot(w)
	if why == "" {
		why = c.noGauge(w.way, w.job, true)
	}
	if why != "" {
		notNow(w.k, w.n, why)
		return
	}
	t := c.begins(w.way, w.job)
	t.by, t.who = w.k, w.k.name()
	w.k.answer(w.n, wire.Answer{There: c.there(w.way.To), To: w.way.To})
	c.most(t, gaugeMost)
}

// cannot says why a command can never measure for this job. Who measures is the one that is about to do its work, and nobody else.
func (c *Controller) cannot(w *gaugeWait) string {
	j, _ := c.now.Load().State.Job(w.job)
	switch {
	case j.Phase != sched.PhaseGranted || !j.Started.IsZero() || w.k.hello.Who == "" || j.Holder != w.k.hello.Who:
		return w.job + " does not wait for this command"
	case c.outermost(w.way.From) == w.way.To:
		return "it is the same computer"
	case c.there(w.way.To) == "":
		return "no agent is connected there"
	}
	return ""
}

// there names the program at the other end. A dmc-agent comes through the door; every other agent is dmc itself.
func (c *Controller) there(machine string) string {
	agent := c.names["agent "+machine]
	switch {
	case agent == nil:
		return ""
	case !agent.gate.Door:
		return wire.ThereDmc
	case c.o.Conf.Kinds[c.node(machine)] == view.KindWindows:
		return wire.ThereWindows
	}
	return wire.ThereAgent
}

// noGauge says why a line may not be measured now. job is the one that waits for it and does not count as one that is there. before: a job
// waits for the line itself.
func (c *Controller) noGauge(w board.Way, job string, before bool) string {
	if c.o.Conf.SpeedOff {
		return "measure_speed is false in machines.toml"
	}
	now := c.o.Now()
	if l := c.gauges.lines[w]; l != nil {
		switch {
		case !l.begun.IsZero() && now.Sub(l.begun) < gaugeAgain:
			return "this line was tried less than half an hour ago"
		case before && !l.failed.IsZero() && now.Sub(l.failed) < gaugeFailed:
			return "this line failed before a job, less than four hours ago"
		}
	}
	if other := c.jobAt(w, job); other != "" {
		c.speed(w, func(s *board.Speed) { s.Busy = true })
		return other + " has a seat on one of the two computers"
	}
	if c.gauges.turn != nil {
		return "another line is measured just now"
	}
	return ""
}

// touches tells whether a machine lies on one of the two computers of a line.
func (c *Controller) touches(w board.Way, machine string) bool {
	to := w.To
	if to == "" {
		to = c.o.Conf.Here
	}
	root := c.outermost(machine)
	return root == c.outermost(w.From) || to != "" && root == to
}

// jobAt returns a job with a seat on one of the two computers, but not this one.
func (c *Controller) jobAt(w board.Way, but string) string {
	for _, j := range c.now.Load().State.Jobs() {
		if j.Machine != "" && j.Phase != sched.PhaseEnded && j.ID != but && c.touches(w, j.Machine) {
			return j.ID
		}
	}
	return ""
}

func (c *Controller) begins(w board.Way, job string) *gaugeTurn {
	l := c.gaugeLine(w)
	l.begun, l.cut = c.o.Now(), false
	c.speed(w, func(s *board.Speed) { s.Busy = false })
	c.gauges.turn = &gaugeTurn{way: w, job: job}
	return c.gauges.turn
}

// gaugeLine returns the line. The names of computers without an agent come from outside, so the oldest of too many is forgotten.
func (c *Controller) gaugeLine(w board.Way) *gaugeLine {
	if l := c.gauges.lines[w]; l != nil {
		return l
	}
	if w.To != "" {
		var pairs []board.Way
		for o := range c.gauges.lines {
			if o.To != "" {
				pairs = append(pairs, o)
			}
		}
		if len(pairs) >= mostPairs {
			old := slices.MinFunc(pairs, func(a, b board.Way) int { return c.gauges.lines[a].begun.Compare(c.gauges.lines[b].begun) })
			delete(c.gauges.lines, old)
			c.live(func(l *board.Live) { delete(l.Speeds, old) })
		}
	}
	if c.gauges.lines == nil {
		c.gauges.lines = map[board.Way]*gaugeLine{}
	}
	l := &gaugeLine{}
	c.gauges.lines[w] = l
	return l
}

// stop tells the one who has the place to end it. The place is free when that one has stopped, and at once when nobody has used the key:
// then nobody can any more. A command whose connection is lost hears it when it is back.
func (c *Controller) stop(t *gaugeTurn) {
	switch {
	case t.by == nil && t.key != "":
		c.freed()
	case !t.told:
		t.told = true
		if t.by != nil {
			t.by.say(wire.KindGaugeStop, 0, struct{}{})
		}
	}
}

// makesRoom stops a measurement for a job, which is no failure. When it was told to stop before that, the reason was another one.
func (c *Controller) makesRoom(t *gaugeTurn) {
	if !t.told {
		c.gauges.lines[t.way].cut = true
	}
	c.stop(t)
}

// freed makes the place free, and goes on with the command that has waited for that.
func (c *Controller) freed() {
	c.gauges.turn = nil
	for _, w := range slices.Clone(c.gauges.waits) {
		if w.begun {
			c.goesOn(w)
		}
	}
}

// granted is called when a job has got a seat.
func (c *Controller) granted(job string) {
	t := c.gauges.turn
	if j, _ := c.now.Load().State.Job(job); t != nil && !t.force && job != t.job && c.touches(t.way, j.Machine) {
		c.makesRoom(t)
	}
}

// noneFor answers the command that waits for an agent before this job, when the agent has not begun. It would measure beside the job.
func (c *Controller) noneFor(job string) {
	for _, w := range slices.Clone(c.gauges.waits) {
		if w.job == job && !w.begun {
			c.goesOn(w)
		}
	}
}

// starts is called when the work of a job begins. A measurement before it that still goes on has taken too long.
func (c *Controller) starts(job string) {
	c.noneFor(job)
	if t := c.gauges.turn; t != nil && t.job == job {
		if l := c.gauges.lines[t.way]; !l.cut {
			l.failed = c.o.Now()
		}
		c.stop(t)
	}
}

// ended is called when a job is over.
func (c *Controller) ended(job string) {
	c.noneFor(job)
	if t := c.gauges.turn; t != nil && t.job == job {
		c.makesRoom(t)
	}
}

// lost is called when a connection has ended or was replaced.
func (c *Controller) lost(k *conn) {
	c.gauges.waits = slices.DeleteFunc(c.gauges.waits, func(w *gaugeWait) bool { return w.k == k })
	t := c.gauges.turn
	if t == nil || t.by != k {
		return
	}
	t.by = nil
	t.gone++
	gone, long := t.gone, gaugeLost
	if t.hand {
		long = gaugeHand
	}
	c.after(long, func() {
		if c.gauges.turn == t && t.by == nil && t.gone == gone { // else it was back meanwhile, and lost again
			c.fails(t)
			c.freed()
		}
	})
}

// back is called when a connection is welcomed. It can be the new one of a command that measures.
func (c *Controller) back(k *conn) {
	t := c.gauges.turn
	if t == nil || t.by != nil || t.who == "" || t.who != k.name() {
		return
	}
	if t.by = k; t.told {
		k.say(wire.KindGaugeStop, 0, struct{}{})
	}
}

// fails notes a failure before a job, unless the measurement had to make room.
func (c *Controller) fails(t *gaugeTurn) {
	if l := c.gauges.lines[t.way]; t.job != "" && !l.cut {
		l.failed = c.o.Now()
	}
}

// second is the second connection of an agent, with the key as its first line. While it lives the place is taken.
func (c *Controller) second(k *conn, l wire.Line, next func() (wire.Line, error)) {
	g, _ := body[wire.Gauge](l)
	good := false
	if !c.on(c.deciding, func() {
		t := c.gauges.turn
		if good = t != nil && t.key != "" && g.Key == t.key && t.way.From == k.gate.Machine; good {
			t.key, t.by = "", k
			k.answer(l.N, wire.Answer{})
		}
	}) {
		c.drain(k) // the Bye is on its way
		return
	}
	if !good {
		const why = "nobody waits for this key"
		notNow(k, l.N, why)
		k.bye(false, why)
		c.drain(k)
		return
	}
	for {
		l, err := next()
		if err != nil {
			return
		}
		if l.Kind != wire.KindGauged {
			continue
		}
		g, _ := body[wire.Gauged](l)
		c.on(c.deciding, func() {
			if t := c.gauges.turn; t != nil && t.by == k {
				if g.Why != "" {
					c.fails(t)
				}
				c.freed()
			}
		})
	}
}

// gauged takes in what somebody has measured.
func (c *Controller) gauged(k *conn, l wire.Line) wire.Answer {
	g, problem := body[wire.Gauged](l)
	some := g.Bits != 0 || g.Back != 0
	wrong := func(bits, back int64) bool { return bits <= 0 || back <= 0 || bits > mostBits || back > mostBits }
	switch {
	case problem != "":
	case k.gate.Role == wire.Agent && !some && g.Why == "", some && wrong(g.Bits, g.Back), g.Door != nil && wrong(g.Door.Bits, g.Door.Back), g.Ago < 0 || g.Ago > mostAgo:
		problem = "this is no speed"
	case k.gate.Role == wire.Agent && g.Door != nil:
		problem = "an agent measures only with the controller"
	case k.gate.Role == wire.Agent && g.To != "":
		problem = "an agent measures only the way to the controller"
	}
	if problem != "" {
		return wire.Answer{Code: codeInvalid, Reason: problem}
	}
	at := c.o.Now().Add(-time.Duration(g.Ago) * time.Millisecond)
	w, t := board.Way{From: k.gate.Machine}, c.gauges.turn
	job := ""
	if k.gate.Role != wire.Agent {
		if t == nil || g.To != "" && g.To != t.way.To || t.way.To == "" && !t.hand || t.by != k {
			return wire.Answer{Code: codeNotNow, Reason: "nothing is measured by this command"}
		}
		w, job = t.way, t.job
		if g.Why != "" {
			c.fails(t)
		}
		if g.Door != nil && t.hand && w.To != "" {
			c.measuredBy(board.Way{From: w.To}, *g.Door, at)
		}
		if !some && g.Why == "" { // the line itself was not tried, or somebody has stopped the command
			c.freed()
			return wire.Answer{}
		}
	}
	line := c.gaugeLine(w)
	c.speed(w, func(s *board.Speed) {
		if some && !at.Before(s.At) {
			s.Bits, s.Back, s.At, s.Job = g.Bits, g.Back, at, job
		}
		if s.Why = ""; !line.cut {
			s.Why = view.Clean(g.Why, board.MostWhy)
		}
	})
	if some && at.After(line.begun) { // this controller has started since
		line.begun = at
	}
	if k.gate.Role != wire.Agent {
		c.freed()
		return wire.Answer{}
	}
	if some {
		c.live(func(l *board.Live) { l.Gauges[w.From] = true })
	}
	if t != nil && t.way == w && t.by == nil && t.key != "" { // it has given up before it could use the key
		if g.Why != "" {
			c.fails(t)
		}
		c.freed()
	}
	for _, o := range slices.Clone(c.gauges.waits) {
		if o.way.To == w.From && !o.begun { // it keeps its own half hour, and does not come
			c.goesOn(o)
		}
	}
	return wire.Answer{}
}

// measuredBy takes in what somebody else than the two ends of a line has measured on it.
func (c *Controller) measuredBy(w board.Way, b wire.Both, at time.Time) {
	c.gaugeLine(w).begun = c.o.Now()
	c.speed(w, func(s *board.Speed) { s.Bits, s.Back, s.At, s.Job, s.Why, s.Busy = b.Bits, b.Back, at, "", "", false })
}

// speed changes what is known of a line.
func (c *Controller) speed(w board.Way, f func(s *board.Speed)) {
	c.live(func(l *board.Live) {
		s := l.Speeds[w]
		s.From, s.To = w.From, w.To
		f(&s)
		l.Speeds[w] = s
	})
}

// live changes something that is not stored, as [Controller.agents] does.
func (c *Controller) live(f func(l *board.Live)) {
	n := *c.now.Load()
	n.Live = copied(n.Live)
	n.Live.Speeds, n.Live.Gauges = maps.Clone(n.Live.Speeds), maps.Clone(n.Live.Gauges)
	if n.Live.Speeds == nil {
		n.Live.Speeds = map[board.Way]board.Speed{}
	}
	if n.Live.Gauges == nil {
		n.Live.Gauges = map[string]bool{}
	}
	f(n.Live)
	c.now.Store(&n)
}

// after lets the loop do something later.
func (c *Controller) after(d time.Duration, f func()) {
	time.AfterFunc(d, func() { c.on(c.deciding, f) })
}
