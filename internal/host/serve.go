package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/agent"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Serving is what [Serve] works with.
type Serving struct {
	Files Files
	Home  string                          // its drive is measured when agent.toml names none
	Place func() (free func(), err error) // see [Place]
	Times Times
	Say   func(text string)
	// StartSSH starts the ssh server for jobs again, see [StartSSH], and Awake keeps the computer from going to sleep by itself, see
	// [KeepAwake]. nil: this system does not need that.
	StartSSH func(context.Context) error
	Awake    func() (free func(), err error)
	// Held gives the commands of dmc run --there on this computer. It is called often and from several goroutines. nil: there can be none.
	Held func() []Held
	// Arrives is where a newer program from the door goes. nil: none is loaded.
	Arrives *Arrives
	// Update lets a new version take the place of this program. nil: nobody has installed it, and it stays.
	Update Updater
}

// Times are how often and how long an agent of its own does what.
type Times struct {
	Look  time.Duration // between two looks at agent.toml
	Write time.Duration // of status.json, when nothing changes
	// Rest is how long it does not report after the controller has said that it does not want this agent. It never gives up: without it
	// nobody would reach this computer.
	Rest time.Duration
	SSH  time.Duration // between two looks whether the ssh server for jobs is there
	// Alone is how long the last seats still keep the computer awake while nobody hears from the controller: their work goes on, but when it
	// ends, nobody says so.
	Alone time.Duration
	Door  far.Times
}

// DefaultTimes are the usual ones.
func DefaultTimes() Times {
	return Times{Look: 2 * time.Second, Write: 10 * time.Second, Rest: 10 * time.Minute, SSH: time.Minute, Alone: 30 * time.Minute, Door: far.DefaultTimes()}
}

// ErrPlace is in the error of [Serve] when this is not the place for an agent.
var ErrPlace = errors.New("no agent can work here")

// Serve is dmc-agent run: the agent of this computer for the door that agent.toml names, until ctx ends. It sees by itself when that file
// is written or changed. Before a computer has joined, it sends nothing, and claims no place: that would keep the agent of another user out.
//
// This goroutine owns all of server. The connections of a way have goroutines of their own, which only write into their line.
func Serve(ctx context.Context, o Serving) error {
	s := &server{o: o, conf: &conf.OwnAgent{}, state: New, since: time.Now(), poke: make(chan struct{}, 1)}
	defer s.end()
	s.renewal = renewal{Updater: o.Update, path: o.Files.Update, say: o.Say, most: beginMost, poke: s.new}
	if o.Update != nil {
		look, stop := context.WithCancel(ctx)
		var all sync.WaitGroup
		all.Go(func() { s.renewal.watch(look) })
		defer all.Wait()
		defer stop()
	}
	tick := time.NewTicker(o.Times.Look)
	defer tick.Stop()
	for ctx.Err() == nil {
		if err := s.look(); err != nil {
			return err
		}
		s.tell(ctx)
		select {
		case <-s.poke:
		case <-tick.C:
		case <-ctx.Done():
		}
	}
	return nil
}

type server struct {
	o       Serving
	conf    *conf.OwnAgent
	wrong   string // what is wrong with the file; then conf is the one before
	gone    int    // so many looks have found no file where there was one
	free    func() // gives the place back; nil: it is not claimed
	line    *line  // nil: no connection is wanted, or key says why there can be none
	key     string
	poke    chan struct{} // something is new
	reader  read.Reader   // of this computer, for the time without a controller that says what to read
	drives  []read.Seen   // by that reader
	mounts  read.Mounts   // of the drives, for that reader and those of every line
	pauses  pauses        // for the status and for every line
	fetch   fetch         // of a newer program
	renewal renewal       // for the status and for every line

	state string
	since time.Time
	conn  time.Time // when the connection with the state Up was made
	why   string    // as it was logged last
	last  Status
	gones map[string]string // why a drive is not there, by its name, as it was logged last
	wrote time.Time
	fails int // so often in a row the status could not be written

	sleep   func() // lets the computer sleep again; nil: it may
	noAwake string // why it could not be kept awake, as it was logged last
}

// look reads agent.toml, and does what follows from it. An error is that this is no place for an agent.
func (s *server) look() error {
	c, err := conf.WatchOwnAgent(s.o.Files.Config)
	wrong := ""
	switch {
	case err != nil: // somebody may be writing it just now, and the connection that is there is worth more than an answer to a slip
		c, wrong = s.conf, view.Clean(err.Error(), mostText)
	case !c.HasJoined() && s.conf.HasJoined():
		if s.gone++; s.gone < 2 { // while a file takes the place of another one, Windows may show none
			c = s.conf
		}
	default:
		s.gone = 0
	}
	if wrong != s.wrong && wrong != "" {
		then := "goes on as before"
		if !c.HasJoined() {
			then = "cannot connect"
		}
		s.o.Say(wrong + ". Until that is right, the agent " + then)
	}
	s.wrong = wrong

	before := s.conf
	s.conf = c
	same := c.Machine == before.Machine && c.Address == before.Address && slices.Equal(c.Door, before.Door)
	if same && c.Joined != before.Joined && s.line != nil && !s.line.stays(s.o.Files.Key) {
		same = false
	}
	if !same {
		s.hangUp()
	}
	if !c.HasJoined() {
		s.leave()
		return nil
	}
	if s.line != nil {
		s.line.setConf(c.Reads(s.o.Home), sshPort(c))
		s.line.perDay.Store(speedPerDay(c))
		s.line.direct.Store(directPort(c))
		return nil
	}
	if s.free == nil {
		free, err := s.o.Place()
		if err != nil {
			return fmt.Errorf("%w: %w", ErrPlace, err)
		}
		s.free = free
	}
	k, err := pin.OpenKey(s.o.Files.Key)
	if err != nil {
		s.key = err.Error() // it tries again with each look
		return nil
	}
	s.key = ""
	s.o.Say(fmt.Sprintf("this is %s, and the door is at %s", c.Machine, c.Address))
	s.line = s.begin(far.Way{Machine: c.Machine, Address: c.Address, Doors: c.Door, Key: k, Times: s.o.Times.Door}, c.Reads(s.o.Home), sshPort(c))
	return nil
}

// sshPort is that of the ssh server for jobs; 0: this computer is only measured.
func sshPort(c *conf.OwnAgent) int {
	if c.SSHPort == nil {
		return 0
	}
	return int(*c.SSHPort)
}

// directPort is the port at which the owner may come to that server without the door; 0: he may not.
func directPort(c *conf.OwnAgent) int64 {
	if c.Direct == nil {
		return 0
	}
	return *c.Direct
}

// isDirect tells whether direct connections are on, as the file says it now. It is what the agent reports; who comes is decided in package far.
func (l *line) isDirect() bool { return l.direct.Load() != 0 }

// hangUp ends all connections.
func (s *server) hangUp() {
	if s.line != nil {
		s.line.stop()
		s.line.all.Wait()
		s.line = nil
	}
}

func (s *server) leave() {
	if s.free != nil {
		s.free()
		s.free = nil
	}
}

func (s *server) end() {
	s.hangUp()
	s.fetch.End()
	s.leave()
	s.awake(false)
	if s.reader != nil {
		s.reader.Close()
	}
	if !s.wrote.IsZero() { // else it may be that of another agent
		os.Remove(s.o.Files.Status)
	}
}

// line is what goes on for one way to the door.
type line struct {
	stop context.CancelFunc
	all  sync.WaitGroup
	poke chan struct{}
	key  pin.Fingerprint // that it shows
	held func() []Held   // that of Serving

	mounts  *read.Mounts  // that of the server
	pauses  *pauses       // that of the server
	renewal *renewal      // that of the server
	carrier *far.Carrier  // of connections to the ssh server for jobs
	ask     chan struct{} // for it at once
	perDay  atomic.Int64  // bytes that may be measured
	direct  atomic.Int64  // see directPort
	gauge   *agent.Gauge  // outlives every agent of this line

	mu    sync.Mutex   // guards all below
	conf  conf.Agent   // what is read here
	link  *link.Client // nil: it rests
	rests string       // why it does, or did before this link
	shown agent.Shown
	seen  []read.Seen // the drives, in the last round
	holds bool        // the seats in shown keep the computer awake
	near  time.Time   // when the controller was there last
	// ssh is the port of the ssh server for jobs; 0: there is none. silent is the one that has not answered when it was asked last.
	ssh, silent int
}

func (s *server) begin(w far.Way, c conf.Agent, ssh int) *line {
	ctx, stop := context.WithCancel(context.Background())
	l := &line{stop: stop, poke: s.poke, key: w.Key.Fingerprint(), held: s.o.Held, mounts: &s.mounts, pauses: &s.pauses, renewal: &s.renewal, ask: make(chan struct{}, 1), conf: c, ssh: ssh}
	l.carrier = far.NewCarrier(l.port, l.new)
	l.perDay.Store(speedPerDay(s.conf))
	l.carrier.Meter = newMeter(s.o.Files, l.perDay.Load)
	l.direct.Store(directPort(s.conf))
	l.carrier.Direct = func() int { return int(l.direct.Load()) }
	l.gauge = gaugeBy(l.carrier.Meter, w)
	o := s.o
	l.all.Go(func() { l.report(ctx, w, o) })
	l.all.Go(func() { w.Stand(ctx, l.carrier, o.Say) })
	l.all.Go(func() { l.watch(ctx, o.Times.SSH, o.StartSSH, o.Say) })
	return l
}

// report runs an agent, and another one after a rest when the controller did not want it. That one yields: when the reason was another
// agent with the same key, that one stays for as long as it lives.
func (l *line) report(ctx context.Context, w far.Way, o Serving) {
	why := ""
	trouble := func() []string {
		return []string{l.pauses.trouble(o.Files.Pause, o.Say), l.renewal.trouble(), l.trouble()}
	}
	for yield := false; ctx.Err() == nil; yield = true {
		// As in Run, the link outlives the agent.
		k := link.Start(context.Background(), w.Report(yield), wire.Hello{Proto: wire.Proto, Version: Version, Machine: w.Machine})
		l.set(k, why)
		err := agent.Run(ctx, agent.Options{Link: k, Open: l.opener(), Log: o.Say, Show: l.show, Trouble: trouble, Held: o.Held, Direct: l.isDirect, Gauge: l.gauge})
		k.Close()
		if ctx.Err() != nil || err == nil {
			return
		}
		why = err.Error()
		l.forget() // the controller says no: it will not tell when a seat ends
		l.set(nil, why)
		o.Say(fmt.Sprintf("%v. The agent tries again in %s", err, view.Lasts(o.Times.Rest)))
		select {
		case <-time.After(o.Times.Rest):
		case <-ctx.Done():
		}
	}
}

// stays tells whether the line is still right after a new code was used: it is up, and with the key that is in the file. A new key may have
// come with the code; and the door knows the old one again, when the line rests or waits because it did not.
func (l *line) stays(path string) bool {
	k, err := pin.OpenKey(path)
	if err != nil || k.Fingerprint() != l.key {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.link != nil && l.link.State().Up
}

func (l *line) opener() func(wire.Watched) (read.Reader, error) {
	return opener(l.reads, l.saw, l.mounts, l.held)
}

func (l *line) reads() conf.Agent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.conf
}

func (l *line) setConf(c conf.Agent, ssh int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conf = c; ssh != l.ssh {
		l.ssh = ssh
		select {
		case l.ask <- struct{}{}:
		default:
		}
	}
}

func (l *line) set(k *link.Client, rests string) {
	l.mu.Lock()
	l.link, l.rests = k, rests
	l.mu.Unlock()
	l.new()
}

func (l *line) show(a agent.Shown) {
	l.mu.Lock()
	l.shown, l.holds, l.near = a, len(a.Seats) > 0, time.Now()
	l.mu.Unlock()
	l.new()
}

func (l *line) forget() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.holds = false
}

// busy tells whether a seat here keeps the computer awake. Without the controller the last ones do so for a while; when the door does not
// want this computer any more, they do not.
func (l *line) busy(alone time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.link != nil {
		switch st := l.link.State(); {
		case st.Up:
			l.near = time.Now()
		case errors.Is(st.Err, far.ErrRefused):
			l.holds = false
		}
	}
	if time.Since(l.near) > alone {
		l.holds = false
	}
	return l.holds
}

// saw takes what a round has found of the drives.
func (l *line) saw(list []read.Seen) {
	l.mu.Lock()
	news := !reflect.DeepEqual(plain(stored(list)), plain(stored(l.seen)))
	l.seen = list
	l.mu.Unlock()
	if news {
		l.new()
	}
}

func (l *line) new() { wake(l.poke) }

func (s *server) new() { wake(s.poke) }

func wake(poke chan struct{}) {
	select {
	case poke <- struct{}{}:
	default:
	}
}

// tellFails is how many failures in a row are worth a word. One is not: somebody was reading the file.
const tellFails = 5

// mostText is how long a text in the status may be.
const mostText = 500

// mostVersion is the same for a version.
const mostVersion = 100

// tell writes the status when something in it is new or the time has come.
func (s *server) tell(ctx context.Context) {
	now := time.Now()
	n := Status{Format: StatusFormat, Version: Version, PID: os.Getpid(), Machine: s.conf.Machine, Address: s.conf.Address, State: New, Jobs: []Job{}, Skipped: s.conf.Skipped, Wrong: s.wrong}
	var rep *wire.Report
	conn, used := time.Time{}, time.Time{}
	if s.conf.HasJoined() {
		n.State, n.Why = Lost, s.key
	}
	if is := s.pauses.look(s.o.Files.Pause, s.o.Say); is.on {
		if n.Paused, n.WrongPause = true, is.wrong; !is.until.IsZero() {
			n.PausedUntil = &is.until
		}
	}
	busy := false
	if s.line != nil {
		rep, conn, used = s.line.into(&n)
		n.Speed = speedOf(s.line.gauge, s.conf.Machine)
		n.Carried = s.line.carrier.Count()
		busy = s.line.busy(s.o.Times.Alone)
	}
	s.awake(busy || n.Carried > 0)
	seen := s.drives
	if rep != nil {
		seen = s.line.drives()
	}
	n.Drives = stored(seen)
	n.Why = view.Clean(n.Why, mostText)
	s.load(ctx, &n)
	is := present{status: &n, report: rep, conn: conn, used: used}
	if s.o.Held != nil && s.o.Update != nil {
		is.held = s.o.Held()
	}
	s.renewal.look(ctx, is)

	if n.State != s.state || conn != s.conn {
		s.since = now
		if n.State == Up {
			s.since = used
			s.o.Say("connected: the controller uses the reports of this agent")
		}
		s.state, s.conn, s.why = n.State, conn, ""
	}
	if n.Why != s.why && n.Why != "" && n.Why != First {
		s.o.Say(map[bool]string{true: "the controller did not use the last report: ", false: "not connected: "}[n.State == Up] + n.Why)
	}
	s.why, n.Since = n.Why, s.since

	due := now.Sub(s.wrote) >= s.o.Times.Write
	if !due && sameNews(n, s.last) {
		return
	}
	if rep != nil {
		s.level(&n, rep)
	} else {
		s.measure(ctx, &n)
		seen = s.drives
		n.Drives = stored(seen)
	}
	s.miss(seen)
	n.At = time.Now()
	if err := n.write(s.o.Files.Status); err == nil {
		s.last, s.wrote, s.fails = n, now, 0
	} else if s.fails++; s.fails == tellFails {
		s.o.Say("cannot write the status: " + err.Error())
	}
}

// awake keeps the computer awake, or lets it sleep when its settings say so.
func (s *server) awake(yes bool) {
	switch {
	case s.o.Awake == nil || yes == (s.sleep != nil):
	case yes:
		free, err := s.o.Awake()
		if err != nil { // it is tried again with each look
			if err.Error() != s.noAwake {
				s.noAwake = err.Error()
				s.o.Say("this computer may go to sleep while a job runs here: " + s.noAwake)
			}
			return
		}
		s.sleep, s.noAwake = free, ""
	default:
		s.sleep()
		s.sleep = nil
	}
}

// sameNews tells whether nothing has changed but numbers.
func sameNews(a, b Status) bool {
	for _, s := range []*Status{&a, &b} {
		s.At, s.Ping, s.Total, s.Used, s.Disk, s.Docker = time.Time{}, 0, nil, nil, nil, nil
		s.Drives = plain(s.Drives)
	}
	return reflect.DeepEqual(a, b)
}

// stored is the form of the status.
func stored(seen []read.Seen) (list []Drive) {
	for _, d := range seen {
		list = append(list, Drive{Drive: agent.Said(d), Folder: d.Folder, Why: view.Clean(d.Gone, mostText)})
	}
	return list
}

// plain is a copy without the numbers.
func plain(list []Drive) []Drive {
	list = slices.Clone(list)
	for i := range list {
		list[i].Size, list[i].Free = 0, nil
	}
	return list
}

// miss says in the log of this computer why a drive is not there. The controller only hears that it is not.
func (s *server) miss(seen []read.Seen) {
	now := map[string]string{}
	for _, d := range seen {
		now[d.Name] = d.Gone
		switch before := s.gones[d.Name]; {
		case d.Gone != "" && d.Gone != before:
			s.o.Say(fmt.Sprintf("the drive %s is not there: %s", d.Name, d.Gone))
		case d.Gone == "" && before != "":
			s.o.Say(fmt.Sprintf("the drive %s is there again", d.Name))
		}
	}
	s.gones = now
}

// First is the Why of an agent whose connection is new. CPU needs two rounds, so its first report takes some seconds.
const First = "the connection is there, and the first report is on its way"

// into fills in what the connections say. When they are up, it returns the last report, when the connection was made and when the
// answer to that report came.
func (l *line) into(n *Status) (rep *wire.Report, conn, used time.Time) {
	l.mu.Lock()
	k, a := l.link, l.shown
	n.Why = l.rests
	l.mu.Unlock()
	for _, seat := range a.Seats {
		n.Jobs = append(n.Jobs, Job{ID: seat.ID, Project: seat.Project, Machine: seat.Machine, Name: seat.Name, Started: seat.Started})
	}
	n.stands(a.Seats, l.held)
	n.Here = a.Here
	if k == nil {
		return nil, conn, used
	}
	st := k.State()
	switch {
	case !st.Up:
		if st.Err != nil {
			n.Why = st.Err.Error()
		}
		return nil, conn, used
	case a.Report == nil || a.Used.Before(st.Since):
		if n.Why = a.Refused; n.Why == "" {
			n.Why = First
		}
		return nil, conn, used
	}
	n.State, n.Why, n.Ping = Up, a.Refused, a.Ping.Microseconds()
	if o := offered(a.Offer, Version, runtime.GOARCH); o != nil {
		n.Offer = &Offer{Offer: *o}
	}
	n.ControllerVersion, n.ControllerProto = view.Clean(st.Welcome.Version, mostVersion), st.Welcome.Proto
	return a.Report, st.Since, a.Used
}

func (l *line) drives() []read.Seen {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seen
}

// level takes the numbers of this computer itself from a report.
func (s *server) level(n *Status, rep *wire.Report) {
	for _, r := range rep.Readings {
		if r.Machine == s.conf.Machine {
			n.numbers(r.Total, r.Used, r.Disk, r.Docker != "")
		}
	}
}

func (n *Status) numbers(total, used view.Level, disk int64, docker bool) {
	n.Total, n.Used, n.Disk = &total, &used, &disk
	if runtime.GOOS == "linux" {
		n.Docker = &docker
	}
}

// measure takes them itself, while no agent reads this computer for a controller. The first time says nothing: CPU needs two rounds.
func (s *server) measure(ctx context.Context, n *Status) {
	if s.reader == nil {
		r, err := read.Here(options(func() conf.Agent { return s.conf.Reads(s.o.Home) }, func(list []read.Seen) { s.drives = list }, &s.mounts))
		if err != nil {
			return
		}
		s.reader = r
	}
	s.drives = nil
	ctx, stop := context.WithTimeout(ctx, readMost)
	defer stop()
	if r, err := s.reader.Read(ctx, false); err == nil {
		n.numbers(r.Total, r.Used, r.Disk, r.NoDocker == nil)
	}
}

// readMost is how long one round may take.
const readMost = 5 * time.Second
