package cli

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// speedWithin is how long a measurement may take from its begin on. The limits of the door are less than that. Tests shorten it.
var speedWithin = time.Minute

// speedtest is dmc speedtest, or its part on the machine of the controller.
func speedtest(cmd command, args []string, s streams) int {
	f := newFlags(cmd.name)
	force := f.Bool("force", false, "also while a job has a seat there")
	raw := f.Bool("json", false, "print the result for programs, one object on one line")
	socket := f.String("socket", "", "`path` where the controller listens on this machine; the door is beside it. client.toml is not read then")
	pass := f.Bool("pass", false, "for a dmc speedtest on another machine, which starts this one over ssh: ask the door on this machine, and pass its answers on")
	busy := f.Bool("busy", false, "with --pass: a job has a seat there")
	machine, code, ok := cmd.parse(f, args, s)
	if !ok {
		return code
	}
	if *pass {
		ask := door.Ask{Want: door.AskSpeed, Machine: machine, Busy: *busy}
		ctx, stop := context.WithTimeout(context.Background(), passWithin())
		defer stop()
		return passOn(ctx, ask, *socket, s)
	}

	return (&test{streams: s, machine: machine, force: *force, raw: *raw, socket: *socket}).run()
}

// test is one dmc speedtest. It has up to two parts: the door measures its line to the machine, and this computer its way to the same one. The
// second one is the line to the controller when the machine is the one where the command is typed.
type test struct {
	streams
	machine    string
	force, raw bool
	socket     string

	d     *desk
	a     *view.Answer // nil: not known
	at    string       // the computer that the machine is in, or itself: that one has the line. The door knows no others
	place wire.Answer  // from the controller, once this command has its place to measure
	has   bool         // it has that

	door    *speed.Result
	between *view.Speed // with Why when it was tried in vain
}

// errNoAgent: the controller has no agent of that computer, so it cannot say what is at the other end.
var errNoAgent = errors.New("nothing is measured")

// errSeat ends a measurement.
var errSeat = &failure{codeFull, errors.New("a job has got a seat on one of the two computers, so this has stopped. Try again when it is over, or measure all the same with --force")}

func (t *test) run() int {
	var err error
	if t.socket != "" {
		t.d = deskAt(t.socket)
	} else if t.d, err = newDesk(); err != nil {
		return t.fail(err)
	}
	t.d.who = rand.Text() // so that the controller knows it again after its line was cut
	defer t.d.close()

	var controller error // what is wrong with it. Then only the door measures
	if !t.force || t.socket == "" {
		if t.a, err = t.d.look(wire.Read{What: "queue"}); err != nil && !t.force {
			t.say("whether a job runs on %s is not known; --force measures all the same", t.machine)
			return t.fail(err)
		} else if err != nil {
			controller = err
		}
	}
	if t.at = t.machine; t.a != nil {
		t.at = t.a.Outermost(t.machine)
	}
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	own := t.socket == "" && t.a != nil && t.a.Outermost(t.d.conf.Machine) == t.at
	if !t.force && !own {
		if jobs := jobsOn(t.a, t.at); len(jobs) > 0 {
			return t.beside(ctx, stop, jobs)
		}
	}
	if t.a != nil && t.socket == "" {
		switch err := t.takes(ctx, stop); {
		case t.has:
		case exitCode(err) == codeAway && !errors.Is(err, errNoAgent):
			controller = err
		default:
			return t.fail(err)
		}
	}

	far, alias := t.has && !own, ""
	if far {
		alias = t.alias()
	}
	var troubles []error
	part := func(measure func() error) {
		seat := func() bool { return context.Cause(ctx) == errSeat }
		if seat() {
			if !slices.Contains(troubles, error(errSeat)) {
				troubles = append(troubles, errSeat)
			}
		} else if err := measure(); err != nil && seat() { // that is why
			troubles = append(troubles, errSeat)
		} else if err != nil {
			troubles = append(troubles, err)
		}
	}
	if !t.has || far && t.place.There != wire.ThereDmc {
		part(func() error { return t.atDoor(ctx, nil, alias != "") })
		far = far && alias != "" // a machine that is only measured, and takes no jobs
	}
	if t.has && (own || far) {
		part(func() error { return t.near(ctx, own, alias) })
	}
	some := t.door != nil || t.between != nil && t.between.Known()
	if t.has {
		if err := t.tells(); err != nil && (some || !slices.Contains(troubles, error(errSeat))) {
			t.say("the tables of dmc will not show this: %v", err)
		} else if err == nil && own && some && t.d.conf.Machine != t.at {
			t.say("this is the ssh of %s. The tables of dmc show what the agent of %s has measured, and not this", t.d.conf.Machine, t.at)
		}
	}
	if some {
		if err := printSpeed(t.out, report{t.at, t.door, t.between}, t.raw); err != nil {
			t.say("%v", err)
			return codeWrite
		}
	}
	if controller != nil {
		troubles = append(troubles, controller)
	}
	code := codeOK
	for _, err := range troubles {
		if c := t.fail(err); code == codeOK || c == codeNever { // that says more than that it does not work now
			code = c
		}
	}
	if some && code != codeOK {
		return codeAway // half of it is there
	}
	return code
}

// beside is for a machine with jobs. The door still says first what else is missing. When it knows no such machine, or there is no way to it, the
// controller is asked: an agent that comes over ssh has nothing to do with a door.
func (t *test) beside(ctx context.Context, stop context.CancelCauseFunc, jobs []string) int {
	err := t.atDoor(ctx, jobs, false)
	if code := exitCode(err); err != nil && (code == codeNever || code == codeWrong) && t.socket == "" {
		no := t.takes(ctx, stop)
		if t.has {
			t.tells()
		} else if exitCode(no) == codeFull || errors.Is(no, errNoAgent) {
			err = no
		}
	}
	if err == nil {
		err = &failure{codeAway, errors.New("the door has measured beside a job, and was not asked to")}
	}
	return t.fail(err)
}

// takes asks the controller for its only place to measure, and for the right to do it. stop is called when a job needs that computer.
func (t *test) takes(ctx context.Context, stop context.CancelCauseFunc) error {
	lines := t.d.link().Lines()
	go func() {
		for {
			select {
			case l := <-lines:
				if l.Kind == wire.KindGaugeStop {
					stop(errSeat)
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	a, err := t.d.ask(wire.KindGauge, wire.Gauge{To: t.machine, Force: t.force})
	switch {
	case err == nil:
		t.place, t.has = a, true
		return nil
	case a.Code == codeAway:
		return &failure{codeAway, fmt.Errorf("%w: %s", errNoAgent, a.Reason)}
	case exitCode(err) == codeWrong && strings.HasPrefix(err.Error(), "the role ") && !strings.HasPrefix(err.Error(), "the role "+string(wire.Owner)+" "):
		return err // the key is that of CI or of somebody who only looks
	case exitCode(err) == codeWrong:
		return &failure{codeAway, errors.New("the controller is too old to let a line between two computers be measured. Put the newer dmc on its machine")}
	case exitCode(err) == codeFull && !t.force && strings.Contains(err.Error(), " has a seat "):
		return &failure{codeFull, fmt.Errorf("%w. Try again when no job is there, or measure all the same with --force", err)}
	}
	return err
}

// alias is that of a runner on the computer that is measured. Empty: there is no way to it from here.
func (t *test) alias() string {
	if t.d.conf.Command.Controller == "local" { // that computer has no key for another one
		return ""
	}
	for _, r := range t.a.Runners {
		if r.SSH != "" && r.SSH != "local" && t.a.Outermost(r.Machine) == t.at {
			return r.SSH
		}
	}
	return ""
}

// atDoor lets the door measure. both: something else follows.
func (t *test) atDoor(ctx context.Context, jobs []string, both bool) error {
	ask := door.Ask{Want: door.AskSpeed, Machine: t.at, Busy: len(jobs) > 0}
	var flags []string
	if ask.Busy {
		flags = append(flags, "--busy")
	}
	soon, stop := context.WithTimeout(ctx, doorWithin)
	defer stop()
	conn, err := toDoor(soon, "speedtest", ask, t.socket, flags...)
	if err != nil {
		return err
	}
	r, err := throughDoor(soon, conn)
	switch {
	case err != nil && ask.Busy && exitCode(err) == codeFull:
		err = &failure{codeFull, fmt.Errorf("%s has a seat for %s. Try again when no job is there, or measure all the same with --force", t.at, strings.Join(jobs, ", "))}
	case err != nil && strings.HasPrefix(err.Error(), "this door does not know what "):
		err = &failure{codeAway, errors.New("the door is too old to measure the speed. Put the newer dmc on the machine of the controller, and start dmc door again")}
	}
	if err != nil {
		return err
	}
	seconds := 20
	if both {
		seconds += 5
	}
	t.measuring(seconds)
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	t.door, err = measured(conn, r)
	return err
}

func (t *test) measuring(seconds int) {
	if !t.raw {
		t.say("measuring %s, some %d seconds", t.machine, seconds)
	}
}

// nearWithin is for the way from here: several kinds of ssh may try to get there. What is measured takes no more than speed.GaugeTime.
const nearWithin = 20 * time.Second

// What near does for another computer, and for the line to the controller. Tests put others in their place.
var (
	measureNear = (*outward).gauge
	measureOwn  = (*test).toController
)

// near measures from here: to the computer of an alias, on the way of a job that is sent there, or to the controller.
func (t *test) near(ctx context.Context, own bool, alias string) error {
	if t.door == nil {
		t.measuring(5)
	}
	ctx, stop := context.WithTimeout(ctx, nearWithin)
	defer stop()
	b, err := speed.Both{}, error(nil)
	at := time.Now().UTC().Truncate(time.Second)
	s := &view.Speed{From: t.d.conf.Machine, To: t.place.To}
	name := s.To
	if own {
		name = "the controller"
	}
	no := func(code int, err error) error {
		return &failure{code, fmt.Errorf("the way from %s to %s is not measured: %w", s.From, name, err)}
	}
	switch local := t.d.conf.Command.Controller == "local"; {
	case local && own: // nothing is tried from there, so nothing is said about the line
		return no(codeNever, errors.New("this is its computer"))
	case local:
		return no(codeNever, errors.New("this is the computer of the controller, which has no key for another one"))
	case !own && alias == "":
		s.Why, t.between = errNoSSH.Error(), s // as before a job
		return no(codeNever, errors.New("no runner on it has ssh in the configuration of the controller"))
	case !own:
		direct := slices.ContainsFunc(t.a.Machines, func(m view.Machine) bool { return m.Name == t.at && m.Direct })
		b, err = measureNear(t.d.outward(t.streams, direct), ctx, alias, t.place.There)
	default:
		b, err = measureOwn(t, ctx)
	}
	t.between = s
	if err == nil {
		s.Bits, s.Back, s.At = b.To.Rate().Bits, b.Back.Rate().Bits, at
		return nil
	}
	s.Why = err.Error()
	code := codeAway
	switch {
	case errors.As(err, new(*failure)):
		code, s.Why = exitCode(err), link.ErrNoWay.Error()
	case s.Why == far.ErrNoGauge.Error():
		code = codeNever
	case s.Why == far.ErrNoMore.Error():
		code = codeFull
	}
	return no(code, err)
}

func (t *test) toController(ctx context.Context) (b speed.Both, err error) {
	conn, err := link.Command(ctx, t.d.conf.Command, gauge)
	if err != nil {
		return b, &failure{codeWrong, err}
	}
	if err := link.Ready(ctx, conn); err != nil {
		return b, err
	}
	return link.GaugeOver(ctx, conn)
}

// tells gives the place back, with what was measured.
func (t *test) tells() error {
	g := wire.Gauged{To: t.place.To}
	if d := t.door; d != nil && d.To.Bits > 0 && d.From.Bits > 0 {
		g.Door = &wire.Both{Bits: d.From.Bits, Back: d.To.Bits}
	}
	if s := t.between; s != nil {
		g.Bits, g.Back, g.Why = s.Bits, s.Back, s.Why
	}
	_, err := t.d.ask(wire.KindGauged, g)
	return err
}

func exitCode(err error) int {
	var f *failure
	if errors.As(err, &f) {
		return f.code
	}
	return codeWrong
}

// jobsOn names the jobs that have a seat on a machine or on one inside it: they share its line.
func jobsOn(a *view.Answer, machine string) (jobs []string) {
	in := map[string]string{}
	for _, m := range a.Machines {
		in[m.Name] = m.Parent
	}
	for _, j := range a.Running {
		at := j.Machine
		for range a.Machines { // a machine inside itself would have no end
			if at == machine || at == "" {
				break
			}
			at = in[at]
		}
		if at == machine {
			jobs = append(jobs, j.ID+" of "+j.Project)
		}
	}
	return jobs
}

// deskAt asks the controller that listens at this path, as the owner.
func deskAt(path string) *desk {
	return &desk{conf: &conf.Client{}, within: connectWithin, connect: func(*desk) link.Link {
		return link.Start(context.Background(), func(ctx context.Context) (io.ReadWriteCloser, error) {
			c, err := link.Enter(ctx, path, wire.Gate{Role: wire.Owner})
			if err != nil {
				return nil, err // and not c: that would be an interface that is not nil
			}
			return c, nil
		}, wire.Hello{Proto: wire.Proto, Version: host.Version})
	}}
}

// measured waits for the last answer of the door, and closes conn. Until then its side has to stay open: when it ends, the door stops.
func measured(conn link.Half, r *bufio.Reader) (*speed.Result, error) {
	late := time.AfterFunc(speedWithin, func() { conn.Close() })
	a, err := hearDoor(r)
	intime := late.Stop()
	conn.Close()
	switch {
	case !intime:
		err = fmt.Errorf("the door has not said within %s what it has measured", view.Lasts(speedWithin))
	case err != nil:
		err = fmt.Errorf("the connection was cut before the speed was measured: %w", err)
	case !a.OK:
		return nil, &failure{lacks(a.Lacks), errors.New(a.Why)}
	case a.Speed == nil:
		err = errors.New("the answer of the door says nothing about the speed")
	default:
		return a.Speed, nil
	}
	return nil, &failure{codeAway, err}
}

// report is what dmc speedtest prints. One of the two can be missing.
type report struct {
	machine string
	door    *speed.Result
	between *view.Speed
}

// MarshalJSON is a speed.Result with one field more. What the door has not measured is not there.
func (r report) MarshalJSON() ([]byte, error) {
	if r.door != nil {
		return json.Marshal(struct {
			*speed.Result
			Between *view.Speed `json:"between,omitempty"`
		}{r.door, r.between})
	}
	return json.Marshal(struct {
		Format  int         `json:"format"`
		Machine string      `json:"machine"`
		At      time.Time   `json:"at"`
		Between *view.Speed `json:"between"`
	}{speed.Format, r.machine, r.between.At, r.between})
}

func printSpeed(w io.Writer, r report, raw bool) error {
	if raw {
		b, err := json.Marshal(r)
		if err == nil {
			_, err = fmt.Fprintf(w, "%s\n", view.Escape(b))
		}
		return err
	}
	var text strings.Builder
	if d := r.door; d != nil {
		trip := "less than 1 ms"
		if d.RoundTrip >= 1000 {
			trip = fmt.Sprintf("%.0f ms", float64(d.RoundTrip)/1000)
		}
		fmt.Fprintf(&text, "to the agent %.1f Mbit/s\nfrom the agent %.1f Mbit/s\nround trip %s\nThis is one encrypted TCP connection through the door.\n",
			float64(d.To.Bits)/1e6, float64(d.From.Bits)/1e6, trip)
	}
	if s := r.between; s.Known() {
		to := cmp.Or(view.Clean(s.To, 100), "the controller")
		fmt.Fprintf(&text, "%s to %s %s Mbit/s\n%s to %s %s Mbit/s\nThis is what dmc gets through its ssh. The line itself is at least as fast as the faster way.\n",
			s.From, to, view.Mbits(s.Bits), to, s.From, view.Mbits(s.Back))
	}
	_, err := io.WriteString(w, text.String())
	return err
}
