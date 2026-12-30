package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/hold"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// How long another way than the usual one may keep a command from its machine.
const (
	knownWithin = 10 * time.Second // ssh -G
	askWithin   = 10 * time.Second // the door and the agent, about a direct connection
	knockWithin = 500 * time.Millisecond
	turnWithin  = 100 * time.Millisecond // from there on until an agent that does not let this computer in has closed. In one network that is soon
	greetWithin = 20 * time.Second       // from the start of ssh to the first word of dmc-agent
)

// onto leads to dmc-agent on the computer of an alias, as link.There does. m is that computer, as the controller has said it.
type onto func(alias string, m *view.Machine) link.Dialer

// onward is the way of the data of a job. With direct it first tries to do without the door, when the machine is behind that and says that
// direct connections are on there: the question is one more ssh to the controller. Then comes the ssh that client.toml names for jobs, and then
// thereBy. Without either it is only that. How this computer gets to the controller has to be known.
func (d *desk) onward(s streams, direct bool) onto { return d.outward(s, direct).to }

// outward are the ways of onward to every computer that a command comes to. What was found out about one of them is kept.
type outward struct {
	*desk
	streams
	direct bool
	mu     sync.Mutex
	all    map[string]*ways
}

func (d *desk) outward(s streams, direct bool) *outward {
	return &outward{desk: d, streams: s, direct: direct, all: map[string]*ways{}}
}

func (o *outward) to(alias string, m *view.Machine) link.Dialer {
	c, windows := o.conf.Command, m.Kind == view.KindWindows
	if len(c.Connect) > 0 || c.Controller == "" || c.Controller == "local" {
		return thereBy(alias, windows)
	}
	return o.ways(alias, windows, o.direct && m.Direct).dial
}

func (o *outward) ways(alias string, windows, direct bool) *ways {
	o.mu.Lock()
	defer o.mu.Unlock()
	key := fmt.Sprint(windows, " ", alias)
	if o.all[key] == nil {
		self, _ := os.Executable() // it is only a second name of dmc
		o.all[key] = &ways{alias: alias, conf: o.conf, self: self, usual: thereBy(alias, windows), direct: direct, fast: o.conf.JobSSH != "",
			say:   func(text string) { o.say("%s", text) },
			known: func(ctx context.Context, with link.With) (string, error) { return with.Known(ctx, alias) },
			open: func(ctx context.Context, with link.With) (io.ReadWriteCloser, error) {
				return link.ThereWith(ctx, alias, windows, with)
			},
			ask: askDirect, look: lookAt}
	}
	return o.all[key]
}

// ways are those to one computer, for one command. It connects as often as its line breaks, and a way that has failed once is not tried again:
// each time would cost the command some seconds. Whatever fails, it fails before the command is sent, so that this runs once.
type ways struct {
	alias string
	conf  *conf.Client
	self  string
	usual link.Dialer
	say   func(string)

	known func(context.Context, link.With) (string, error)
	open  func(context.Context, link.With) (io.ReadWriteCloser, error)
	ask   func(ctx context.Context, machine string) (door.Answer, error)
	look  func(ctx context.Context, at netip.AddrPort) error

	gauges *gauger // these ways are only for a measurement; nil: they are for a job

	mu           sync.Mutex // guards all below: dmc stop connects with several commands at once
	direct, fast bool       // these ways are still tried
	cut          bool       // the direct one was there, and was cut
}

func (w *ways) dial(ctx context.Context) (io.ReadWriteCloser, error) {
	conn, err := w.other(ctx)
	if conn != nil || err != nil {
		return conn, err
	}
	return w.usual(ctx)
}

// other is nil when only the usual way is left. It has an error only when nobody waits any more.
func (w *ways) other(ctx context.Context) (io.ReadWriteCloser, error) {
	w.mu.Lock()
	direct, fast := w.direct, w.fast
	if w.cut {
		w.cut = false
		w.say("the direct connection to " + w.alias + " was cut. From here on the data goes through the controller")
	}
	w.mu.Unlock()
	if !direct && !fast {
		return nil, nil
	}
	var with link.With
	var r route
	var err error
	if fast {
		with.SSH = w.conf.JobSSH
		if r, err = w.route(ctx, with); err != nil {
			with, fast = link.With{}, false
			w.withoutFast(ctx, err)
		}
	}
	if !fast && direct {
		if r, err = w.route(ctx, with); err != nil {
			direct = false
			w.withoutDirect(ctx, err)
		}
	}
	if direct && r.machine != "" {
		conn, err := w.straight(ctx, with, r)
		if err == nil {
			return conn, nil
		}
		w.withoutDirect(ctx, err)
	}
	if fast && !r.elsewhere {
		if r.machine != "" {
			var passing string
			if passing, err = link.Passing(with.SSH, w.conf.Command, r.machine); err == nil {
				with.Options = []string{"-o", passing}
			}
		}
		if err == nil {
			var conn io.ReadWriteCloser
			if conn, err = w.greeted(ctx, with); err == nil {
				return conn, nil
			}
		}
		w.withoutFast(ctx, err)
	}
	return nil, ctx.Err()
}

func (w *ways) withoutFast(ctx context.Context, err error) {
	w.without(ctx, &w.fast, fmt.Sprintf("the ssh for jobs in client.toml does not get to %s, and the usual one takes its place: %v", w.alias, err))
}

func (w *ways) withoutDirect(ctx context.Context, err error) {
	w.without(ctx, &w.direct, fmt.Sprintf("no direct connection to %s, so the data goes through the controller: %v", w.alias, err))
}

// without gives up one of the ways and says that once. A command that was stopped meanwhile says nothing about them.
func (w *ways) without(ctx context.Context, one *bool, text string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if *one && ctx.Err() == nil {
		*one = false
		w.say(text)
	}
}

// route is where the configuration of an ssh leads.
type route struct {
	machine   string // behind the door, through dmc connect; empty: it is not
	elsewhere bool   // through another program or computer, of which nothing is known here
	named     bool   // the key of its server is known under a name of its own, and not under an address
}

func (w *ways) route(ctx context.Context, with link.With) (r route, err error) {
	ctx, stop := context.WithTimeout(ctx, knownWithin)
	defer stop()
	says, err := w.known(ctx, with)
	if err != nil {
		return r, fmt.Errorf("%s -G %s: %w", with.Name(), w.alias, err)
	}
	r.machine = ledTo(w.alias, w.self, says)
	for line := range strings.Lines(says) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch key {
		case "proxycommand", "proxyjump":
			r.elsewhere = r.elsewhere || r.machine == "" && value != "none"
		case "hostkeyalias":
			r.named = value != "" && value != "none"
		}
	}
	return r, nil
}

// straight connects without the door. What the door says is only where: the key of the server decides whether it is that computer.
func (w *ways) straight(ctx context.Context, with link.With, r route) (io.ReadWriteCloser, error) {
	if !r.named {
		return nil, errors.New("the configuration of ssh has no HostKeyAlias for it, and without that ssh could not tell whether it gets to the right computer")
	}
	soon, stop := context.WithTimeout(ctx, askWithin)
	defer stop()
	a, err := w.ask(soon, r.machine)
	if err != nil {
		return nil, err
	}
	at, err := wire.Place(a.At)
	if err != nil {
		return nil, err
	}
	switch err := w.look(ctx, at); {
	case err == errTurnedAway:
		return nil, fmt.Errorf("%s has cut this computer off at once. It may see another address than the ones that this computer has, as behind a router or in WSL, or it has too many connections already", at)
	case err != nil:
		return nil, fmt.Errorf("%s does not let this computer in. A firewall may be in the way: dmc-agent direct status over there says more", at)
	}
	with.Options = link.Straight(at)
	conn, err := w.greeted(ctx, with)
	if err == nil {
		return conn, nil
	}
	if with.SSH != "" {
		if conn := w.straightAsUsual(ctx, r, at); conn != nil {
			w.withoutFast(ctx, err)
			return conn, nil
		}
	}
	return nil, err
}

// straightAsUsual is straight with the usual ssh, after the one for jobs did not get in: only the usual one may have the key, such as one in the
// ssh-agent of Windows. nil: it does not get in either. Its configuration has to lead to the same machine, with a name for the key of its
// server; and that port has to be open still.
func (w *ways) straightAsUsual(ctx context.Context, r route, at netip.AddrPort) io.ReadWriteCloser {
	if usual, err := w.route(ctx, link.With{}); err != nil || usual != r || w.look(ctx, at) != nil {
		return nil
	}
	conn, err := w.greeted(ctx, link.With{Options: link.Straight(at)})
	if err != nil {
		return nil
	}
	return conn
}

// greeted connects, and waits until dmc-agent has said its first word.
func (w *ways) greeted(ctx context.Context, with link.With) (io.ReadWriteCloser, error) {
	if w.gauges != nil {
		return w.gauges.ready(ctx, with)
	}
	conn, err := w.open(ctx, with)
	if err != nil {
		return nil, err
	}
	got, err := hold.Greeted(ctx, conn, greetWithin)
	if err == nil {
		return &watchedWay{ReadWriteCloser: got, ended: func() { w.ended(conn, with) }}, nil
	}
	said := link.Said(conn.Close())
	switch gone := errors.Is(err, io.EOF); {
	case gone && said != "":
		return nil, errors.New(said)
	case gone:
		return nil, errors.New("the connection was cut")
	case said != "":
		return nil, fmt.Errorf("%w: %s", err, said)
	}
	return nil, err
}

// ended looks how a connection was that has worked. The line of a direct one can break where that through the controller does not: when a laptop
// goes to another network.
func (w *ways) ended(conn io.Closer, with link.With) {
	if link.Cut(conn) && len(with.Options) > 0 && with.Options[1] == "ProxyCommand=none" {
		w.mu.Lock()
		w.direct, w.cut = false, w.direct
		w.mu.Unlock()
	}
}

// watchedWay tells when it was closed.
type watchedWay struct {
	io.ReadWriteCloser
	ended func()
}

func (w *watchedWay) Close() error {
	err := w.ReadWriteCloser.Close()
	w.ended()
	return err
}

// askDirect asks the door, over the way to the controller that every command has: so only with the key of the owner. The agent lets only the
// addresses in that are named here.
func askDirect(ctx context.Context, machine string) (a door.Answer, err error) {
	from := ownAddresses()
	if len(from) == 0 {
		return a, errors.New("this computer has no IPv4 address in a network")
	}
	conn, err := toDoor(ctx, "connect", door.Ask{Want: door.AskDirect, Machine: machine, From: from}, "", "--direct", strings.Join(from, ","))
	if err != nil {
		return a, err
	}
	_, a, err = heard(ctx, conn)
	if code, _ := link.Exit(err); code == codeWrong {
		return a, errors.New("the dmc on the machine of the controller does not know them, and has to be a newer one")
	}
	if ctx.Err() == context.DeadlineExceeded && err != nil {
		return a, fmt.Errorf("the door has not answered in %s", view.Lasts(askWithin))
	}
	conn.Close()
	return a, err
}

// ownAddress is another address of this computer for the tests: they build a dmc with it, because all is on one computer there.
var ownAddress string

// ownAddresses are those with which this computer can come to another one in its networks.
func ownAddresses() (list []string) {
	if ownAddress != "" {
		return []string{ownAddress}
	}
	all, _ := net.InterfaceAddrs()
	for _, one := range all {
		n, ok := one.(*net.IPNet)
		if !ok {
			continue
		}
		a, _ := netip.AddrFromSlice(n.IP)
		if a = a.Unmap(); wire.OfOne(a) && !a.IsLoopback() && !a.IsLinkLocalUnicast() && len(list) < wire.MostFrom {
			list = append(list, a.String())
		}
	}
	return list
}

// errTurnedAway: somebody listens there, and does not want this computer.
var errTurnedAway = errors.New("it has closed the connection at once")

// wasReset tells whether the other side has broken the connection off. On Windows that has a number of its own, 10054, which package syscall does
// not name on every system.
func wasReset(err error) bool {
	no := syscall.Errno(0)
	return errors.As(err, &no) && (no == syscall.ECONNRESET || runtime.GOOS == "windows" && no == 10054)
}

// lookAt tells whether somebody lets this computer in there. It says nothing, so an ssh server there never hears of it. An agent takes each
// connection before it sees from where that is, and closes it then; one that may stay hears nothing for a moment.
func lookAt(ctx context.Context, at netip.AddrPort) error {
	ctx, stop := context.WithTimeout(ctx, knockWithin)
	defer stop()
	conn, err := new(net.Dialer).DialContext(ctx, "tcp4", at.String())
	if err != nil {
		if wasReset(err) { // it can be so quick that the end is there before the connection counts as made
			return errTurnedAway
		}
		return err
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(turnWithin))
	if _, err := conn.Read(make([]byte, 1)); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
		return errTurnedAway
	}
	return nil
}
