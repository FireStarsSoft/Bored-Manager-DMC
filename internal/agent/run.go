package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Run reads and reports until ctx ends, which is no error, or until the controller does not want this agent. The caller closes the
// Link.
//
// This goroutine owns the agent and its readers. Another one sends one batch at a time and touches nothing but that batch, so a slow answer
// never holds up the readings. A third one measures the line now and then, see [Gauge].
func Run(ctx context.Context, o Options) error {
	ctx, stop := context.WithCancel(ctx)
	a := &agent{o: o, sent: make(chan batch, 1), memory: map[string]*memory{}, every: defaultRound, patience: defaultAnswer}
	a.gauges.over = make(chan gaugeEnd, 1)
	defer func() {
		stop()
		if a.sending {
			<-a.sent
		}
		if a.gauges.on {
			<-a.gauges.over
		}
		for _, m := range a.machines {
			m.close()
		}
	}()
	if o.Computer == nil {
		a.o.Computer = computer
	}
	if o.Clock == nil {
		a.o.Clock = read.Clock
	}
	tick := time.NewTicker(a.every)
	defer tick.Stop()
	for ctx.Err() == nil && a.end == nil {
		select {
		case <-ctx.Done():
		case w, ok := <-o.Link.Up():
			a.up(w, ok)
		case l, ok := <-o.Link.Lines():
			a.line(l, ok)
		case b := <-a.sent:
			a.answered(b)
		case e := <-a.gauges.over:
			a.gauged(e)
		case <-tick.C:
			if err := o.Link.State().Err; errors.Is(err, link.ErrBye) {
				a.end = err
				continue
			}
			a.round(ctx)
			select {
			case <-tick.C: // it fell into this round. The next one comes at its own time, or a slow machine would be read without a pause
			default:
			}
		}
		if a.begin && ctx.Err() == nil && a.end == nil {
			// CPU needs two rounds. The first one now saves the time of a whole one.
			a.begin = false
			tick.Reset(a.every)
			a.round(ctx)
		}
		if ctx.Err() == nil && a.end == nil {
			a.gauge(ctx)
		}
	}
	return a.end
}

// What counts when the controller gives no usable time.
const (
	defaultRound  = 5 * time.Second
	defaultAnswer = 20 * time.Second
)

// notStored is the code with which the controller says that it could not keep what it was told: say it again.
const notStored = 69

type agent struct {
	o        Options
	every    time.Duration // between two rounds
	home     home
	patience time.Duration // for an answer
	machines []*machine
	memory   map[string]*memory // by the name of the machine
	begin    bool               // a new machine is there, or another time between rounds: begin with a round now

	seats []*seat
	kills []*kill
	// known: the seats came over the connection that is there now. Until then the agent goes on reading, but it neither reports nor
	// limits: a seat may have ended meanwhile, and work without its seat would count twice.
	known   bool
	ever    bool // seats have come before in the life of this agent
	changes int  // counts the lines about seats and the new connections

	notes   []*note
	ping    time.Duration // of the last report over the connection that is there now; 0: not known
	sending bool
	sent    chan batch
	refused string // why the last report was not used
	shown   Shown
	gauges  gauging
	fresh   bool // no report over the connection that is there now has been answered
	end     error
}

// seat is a seat with what the agent itself knows about it.
type seat struct {
	wire.Watch
	// before are the containers that were there before the agent heard of the seat. The controller says the same in Old, but only
	// of those with a fixed name. This holds also when the controller is wrong.
	before []string
	// there are the containers that may be older than the seat, as far as the agent itself can tell. Work among them is still that of
	// the job: this agent may have started later. But none of them ever gets a limit, whatever the controller says.
	there []string
	busy  bool  // the last good round has shown work of it
	waits bool  // for the first list of Docker on its machine: all of that goes into there
	asked bool  // the round that goes on now began after the controller asked to look
	look  *note // the answer to Look: what the first look found
}

// kill is a container of a job that has stopped because it was killed for memory. Its cgroup is gone with the count in it, so it is
// reported once more, as a part that uses nothing.
type kill struct {
	id, job, machine string
	part             view.Part
}

// note is a line that has to arrive. It is sent with every batch until it is answered.
type note struct {
	kind string
	body any
	told bool
}

// batch is what is sent together.
type batch struct {
	report  *wire.Report // nil: none
	kills   []*kill      // those in the report
	notes   []*note
	told    []*note // those of the notes that were answered
	used    bool    // the report has arrived and counts
	ping    time.Duration
	refused string // the report was not used: why
	here    []wire.Here
	offer   *wire.Offer
	err     error
}

// up takes a new connection.
func (a *agent) up(w wire.Welcome, ok bool) {
	if !ok {
		a.end = closed(a.o.Link)
		return
	}
	a.known, a.ping, a.fresh = false, 0, true
	a.gauges.tells, a.gauges.waits, a.gauges.strange, a.gauges.next = true, false, false, time.Time{}
	a.changes++
	a.patience = millis(w.Answer, defaultAnswer)
	if every := millis(w.Refresh, millis(w.Round, defaultRound)); every != a.every {
		a.every, a.begin = every, true
	}
	var next []*machine
	more := ""
	for _, watched := range w.Watch {
		// This computer has one machine of each kind. More of them would be read twice, or without end when the controller is captured.
		if slices.ContainsFunc(next, func(m *machine) bool { return m.Kind == watched.Kind }) {
			more = watched.Name
			continue
		}
		i := slices.IndexFunc(a.machines, func(m *machine) bool { return m.Watched == watched })
		if i >= 0 {
			next = append(next, a.machines[i])
			continue
		}
		if a.memory[watched.Name] == nil {
			a.memory[watched.Name] = &memory{}
		}
		next = append(next, &machine{Watched: watched, memory: a.memory[watched.Name]})
		a.begin = true
	}
	for _, m := range a.machines {
		if !slices.Contains(next, m) {
			m.close()
		}
	}
	a.machines = next
	if more != "" {
		a.log("the controller names more than one machine of a kind: only the first is read, and " + more + " is not")
	}
}

// line takes what the controller says on its own.
func (a *agent) line(l wire.Line, ok bool) {
	if !ok {
		a.end = closed(a.o.Link)
		return
	}
	// The line may be the first of a new connection. That has to be known first, or its seats would be thrown away.
	select {
	case w, ok := <-a.o.Link.Up():
		if a.up(w, ok); a.end != nil {
			return
		}
	default:
	}
	switch l.Kind {
	case wire.KindSeats:
		var s wire.Seats
		if err := json.Unmarshal(l.Body, &s); err != nil {
			a.log("the seats from the controller cannot be read: " + err.Error())
			return
		}
		a.take(s.Seats)
	case wire.KindBye:
		var b wire.Bye
		if err := json.Unmarshal(l.Body, &b); err == nil && !b.Again {
			a.end = fmt.Errorf("%w: %s", link.ErrBye, b.Reason)
		}
	}
}

// take replaces the seats. One that is known already keeps what the agent knows about it.
func (a *agent) take(list []wire.Watch) {
	next := make([]*seat, 0, len(list))
	for _, w := range list {
		if w.Gauge && !slices.ContainsFunc(a.shown.Seats, func(old wire.Watch) bool { return old.ID == w.ID && old.Gauge }) {
			a.gauges.waits = true
		}
		s := &seat{Watch: w, waits: true}
		if i := slices.IndexFunc(a.seats, func(old *seat) bool { return same(old.Watch, w) }); i >= 0 {
			old := a.seats[i]
			s.before, s.there, s.busy, s.waits, s.look = old.before, old.there, old.busy, old.waits, old.look
		} else if m := a.machine(w.Machine); m != nil {
			s.there, s.waits = m.ids, !m.listed
			if a.ever { // not for the first seats of all: this agent may have started while their jobs were running
				s.before = m.ids
			}
		}
		if s.Look && s.look != nil {
			s.look.told = false // the controller asks again: it has lost the answer
		}
		next = append(next, s)
	}
	a.seats, a.known, a.ever = next, true, true
	a.changes++
	a.shown.Seats = list
	a.show()
}

// same tells whether two seats are one, with the same names to look for.
func same(a, b wire.Watch) bool {
	return a.ID == b.ID && a.Machine == b.Machine && a.Project == b.Project && a.Compose == b.Compose && slices.Equal(a.Containers, b.Containers)
}

// drain takes everything that has come in, without waiting.
func (a *agent) drain() {
	for a.end == nil {
		select {
		case w, ok := <-a.o.Link.Up():
			a.up(w, ok)
		case l, ok := <-a.o.Link.Lines():
			a.line(l, ok)
		default:
			return
		}
	}
}

// readMost is the least that one reader may take, however short the time between two rounds is: Docker and WSL need it.
const readMost = 5 * time.Second

// round reads all machines, one after the other, and tells the controller.
func (a *agent) round(ctx context.Context) {
	type result struct {
		m   *machine
		r   read.Round
		err error
	}
	for _, s := range a.seats {
		s.asked = s.Look && s.look == nil
	}
	var results []result
	for _, m := range a.machines {
		// To look for older containers Docker has to be asked: a stopped one shows nowhere else. And before a seat ends because nothing
		// of it runs: a container whose cgroup is not in the usual place shows only there too.
		// The first has to be known now, once for each seat; for the second it is enough every few seconds.
		now := time.Now()
		quiet := now.Sub(m.fresh) >= read.Usual-read.Jitter
		fresh := slices.ContainsFunc(a.seats, func(s *seat) bool { return (s.asked || !s.busy && quiet) && s.Machine == m.Name })
		if fresh {
			m.fresh = now
		}
		r, err := m.read(ctx, a.o.Open, max(readMost, a.every), fresh)
		results = append(results, result{m, r, err})
	}
	// Seats that came meanwhile count from here on. What the round before has seen is older than they are.
	a.drain()
	if ctx.Err() != nil || a.end != nil {
		return
	}

	rep := &wire.Report{Computer: a.home.get(a.o.Computer, time.Now()), Ping: a.ping.Microseconds(), Works: []wire.Work{}, Strays: []view.Stray{}}
	rep.Direct = a.o.Direct != nil && a.o.Direct()
	type task struct {
		m       *machine
		r       read.Round
		bound   []string
		stopped []*kill
	}
	var later []task
	var early []wire.Trouble // of machines without numbers yet
	var held []Held
	if a.o.Held != nil {
		held = a.o.Held()
	}
	for _, x := range results {
		m, r := x.m, x.r
		if !slices.Contains(a.machines, m) {
			continue // no longer watched
		}
		var of []string // the computer itself: those inside it are closed with it
		if a.o.Trouble != nil && m.Kind != view.KindWSL {
			of = a.o.Trouble()
		}
		unread := ""
		switch {
		case errors.Is(x.err, read.ErrFirst):
			if why := trouble(of...); why != "" {
				early = append(early, wire.Trouble{Machine: m.Name, Reason: why})
			}
			continue
		case errors.Is(x.err, read.ErrOff):
			rep.NotRunning = append(rep.NotRunning, m.Name)
		case x.err != nil:
			unread = "cannot be read: " + x.err.Error()
		case r.NoDocker != nil && (m.Docker || m.ids != nil): // where it has answered before, a job may have its containers there
			unread = "Docker does not answer: " + r.NoDocker.Error()
			if !m.Docker { // no runner needs it, so it may have been removed: only a new agent does not know that it was there
				unread += ". If it is gone from this machine for good, start the agent again"
			}
		}
		if why := trouble(append([]string{unread}, of...)...); why != "" {
			rep.Troubles = append(rep.Troubles, wire.Trouble{Machine: m.Name, Reason: why})
		}
		if unread != m.trouble && unread != "" {
			a.log(m.Name + ": " + unread)
		}
		m.trouble = unread
		if x.err != nil || unread != "" {
			continue // without numbers: what was not read well would say that the jobs have ended
		}
		var stopped []*kill
		if r.NoDocker == nil {
			a.look(m, r)
			stopped = a.stopped(m, r)
			m.saw(r)
			for _, s := range a.seats {
				if s.waits && s.Machine == m.Name {
					s.there, s.waits = slices.Concat(s.there, m.ids), false
				}
			}
		}
		f := Match(m.Name, a.watches(), r)
		for _, s := range a.seats {
			if s.Machine == m.Name {
				s.busy = slices.ContainsFunc(f.Works, func(w wire.Work) bool { return w.ID == s.ID })
			}
		}
		f.join(m.Name, a.watches(), held)
		rep.Readings = append(rep.Readings, m.reading(r))
		rep.Works = append(rep.Works, f.Works...)
		rep.Strays = append(rep.Strays, f.Strays...)
		if r.NoDocker == nil {
			later = append(later, task{m, r, f.Bound, stopped})
		}
	}
	if len(rep.Readings)+len(rep.Troubles)+len(rep.NotRunning) == 0 {
		rep = nil // the first round
	} else {
		// It is about a machine inside. Without a word of the one around it, that one would take jobs until the next round.
		rep.Troubles = append(rep.Troubles, early...)
	}
	a.send(ctx, rep)
	// Only now, and with one deadline for all: a slow Docker must not hold up what the controller hears of every machine. What comes of
	// it goes with the next report.
	ctx, cancel := context.WithTimeout(ctx, limitMost)
	defer cancel()
	for _, x := range later {
		for _, k := range x.stopped {
			if x.m.reader.Killed(ctx, k.id) {
				a.kills = append(a.kills, k)
			}
		}
	}
	at := a.changes
	for _, x := range later {
		if a.known && at == a.changes {
			a.limit(ctx, x.m, x.r, x.bound)
		}
	}
}

// watches returns the seats for Match, with all containers that are known to be older.
func (a *agent) watches() []wire.Watch {
	list := make([]wire.Watch, len(a.seats))
	for i, s := range a.seats {
		list[i] = s.Watch
		list[i].Old = slices.Concat(s.Old, s.before)
	}
	return list
}

// look finds the containers that had a fixed name of a job before its seat. The first look counts, also when the controller asks
// again: later ones could find those of the job itself.
func (a *agent) look(m *machine, r read.Round) {
	for _, s := range a.seats {
		if !s.asked || !s.Look || s.look != nil || s.Machine != m.Name {
			continue
		}
		ids := []string{}
		for _, c := range r.Containers {
			if len(fixedNames(s.Watch, c)) > 0 {
				ids = append(ids, c.ID)
			}
		}
		s.before = slices.Concat(s.before, ids)
		s.look = &note{kind: wire.KindSeen, body: wire.Seen{ID: s.ID, Containers: ids}}
	}
}

// stopped returns the containers of jobs that have run in the last round with Docker and do not run any more.
func (a *agent) stopped(m *machine, r read.Round) (list []*kill) {
	seats := on(m.Name, a.watches())
	for _, c := range r.Containers {
		killed, ran := m.ran[c.ID]
		if c.Running || !ran {
			continue
		}
		if i, _ := containerOwner(seats, c); i >= 0 {
			// The same kill may have been counted while the container was still there. So it adds nothing to a number that was seen.
			list = append(list, &kill{c.ID, seats[i].ID, m.Name, view.Part{Kind: "container", Name: c.Name, OOM: max(killed, 1)}})
		}
	}
	return list
}

// again puts the kills into a report whose machine was read, and returns those. A kill whose seat has ended is forgotten.
func (a *agent) again(rep *wire.Report) (in []*kill) {
	a.kills = slices.DeleteFunc(a.kills, func(k *kill) bool {
		return !slices.ContainsFunc(a.seats, func(s *seat) bool { return s.ID == k.job && s.Machine == k.machine })
	})
	for _, k := range a.kills {
		if !slices.ContainsFunc(rep.Readings, func(r wire.Reading) bool { return r.Machine == k.machine }) {
			continue
		}
		i := slices.IndexFunc(rep.Works, func(w wire.Work) bool { return w.ID == k.job })
		if i < 0 {
			i = len(rep.Works)
			rep.Works = append(rep.Works, wire.Work{ID: k.job})
		}
		rep.Works[i].Parts = append(rep.Works[i].Parts, k.part)
		in = append(in, k)
	}
	return in
}

// send gives a batch to the goroutine that sends. Without a connection, or while the batch before has no answer, the report is
// dropped: the next one says more. The notes stay.
func (a *agent) send(ctx context.Context, rep *wire.Report) {
	if a.sending || !a.known || !a.o.Link.State().Up {
		return
	}
	b := batch{report: rep}
	if rep != nil {
		b.kills = a.again(rep)
	}
	for _, s := range a.seats {
		if s.Look && s.look != nil && !s.look.told {
			b.notes = append(b.notes, s.look)
		}
	}
	b.notes = append(b.notes, a.notes...)
	if b.report == nil && len(b.notes) == 0 {
		return
	}
	a.sending = true
	go func(patience time.Duration) { a.sent <- deliver(ctx, a.o.Link, a.o.Clock, patience, b) }(a.patience)
}

// deliver sends a batch, one line after the other. It stops when the connection is gone.
func deliver(ctx context.Context, l link.Link, clock func() time.Duration, patience time.Duration, b batch) batch {
	ask := func(kind string, body any) (wire.Answer, error) {
		ctx, cancel := context.WithTimeout(ctx, patience)
		defer cancel()
		return l.Ask(ctx, kind, body)
	}
	if b.report != nil {
		began := clock()
		ans, err := ask(wire.KindReport, b.report)
		if took := time.Duration(ans.Took) * time.Microsecond; took > 0 { // else there was no answer, or an old controller does not say it
			b.ping = max(clock()-began-took, time.Microsecond)
		}
		b.here, b.offer = ans.Here, ans.Offer
		switch {
		case errors.Is(err, link.ErrLong):
			b.refused = err.Error()
		case err != nil:
			b.err = err
			return b
		case ans.Code != 0:
			b.refused = ans.Reason
			if b.refused == "" {
				b.refused = fmt.Sprintf("code %d", ans.Code)
			}
		default:
			b.used = true
		}
	}
	for _, n := range b.notes {
		ans, err := ask(n.kind, n.body)
		switch {
		case err != nil && !errors.Is(err, link.ErrLong):
			b.err = err
			return b
		case err == nil && ans.Code == notStored:
		default: // also code 4, the job has ended, and a line that is too long and never arrives
			b.told = append(b.told, n)
		}
	}
	return b
}

// answered takes a batch back.
func (a *agent) answered(b batch) {
	a.sending = false
	if b.report != nil {
		a.ping = b.ping
	}
	for _, n := range b.told {
		n.told = true
	}
	a.notes = slices.DeleteFunc(a.notes, func(n *note) bool { return n.told })
	if b.used {
		a.kills = slices.DeleteFunc(a.kills, func(k *kill) bool { return slices.Contains(b.kills, k) })
	}
	if errors.Is(b.err, link.ErrBye) {
		a.end = b.err
	}
	if b.refused != a.refused && b.refused != "" {
		a.log("the controller did not use the report: " + b.refused)
	}
	if b.err == nil && b.report != nil {
		a.refused = b.refused
		if a.shown.Refused = b.refused; b.used {
			if a.gauges.next.IsZero() {
				a.gauges.next = time.Now().Add(gaugeSoon)
			}
			a.shown.Report, a.shown.Used, a.shown.Ping = b.report, time.Now(), b.ping
		}
		// The first answer of a connection has it. Without it what an earlier controller has said does not count any more.
		if b.here != nil || a.fresh {
			a.shown.Here, a.fresh = b.here, false
		}
		a.shown.Offer = b.offer // each answer says it anew
		a.show()
	}
}

func (a *agent) show() {
	if a.o.Show != nil {
		a.o.Show(a.shown)
	}
}

func (a *agent) machine(name string) *machine {
	for _, m := range a.machines {
		if m.Name == name {
			return m
		}
	}
	return nil
}

func (a *agent) log(text string) {
	if a.o.Log != nil {
		a.o.Log(text)
	}
}

// closed says why the link has ended by itself.
func closed(l link.Link) error {
	if err := l.State().Err; err != nil {
		return err
	}
	return errors.New("the connection to the controller was closed for good")
}

// millis makes a time from what the controller says, unless that makes no sense.
func millis(ms int64, otherwise time.Duration) time.Duration {
	if ms < 100 || ms > time.Hour.Milliseconds() {
		return otherwise
	}
	return time.Duration(ms) * time.Millisecond
}
