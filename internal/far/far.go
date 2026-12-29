// Package far is the side of the agent at the door of the controller: it connects, shows its key, and then reports, or stands and waits
// until the door calls it. It opens every connection itself, so nothing on this computer has to listen, unless somebody here has turned on
// direct connections: see [gate].
//
// The door proves first who it is, and only then this side says anything. What the door says is read as that of somebody who may have been
// captured: one short line, and a call has nothing in it that says where to go. It leads to the ssh server of this computer, to a measurement
// of the way to the same door, or nowhere.
package far

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Way is what an agent knows of the door, and what the door knows of it.
type Way struct {
	Machine string // as the controller calls the one with this key
	Address string // of the door: host:port
	Doors   []pin.Fingerprint
	Key     pin.Key
	Times   Times

	dial func(ctx context.Context, network, address string) (net.Conn, error) // nil: over the network. For tests
}

// Times are how long this side waits.
type Times struct {
	Dial   time.Duration // from the start of a connection to the answer of the door
	Ping   time.Duration // between two signs of life while it stands
	Silent time.Duration // after which the door counts as gone, when nothing has come from it
	Stuck  time.Duration // so long the door may take nothing
	End    time.Duration // so long the last of what an ssh server has said may be on its way, after all of it was sent from here
}

// DefaultTimes are the usual ones. The door has the same for Ping and Silent.
func DefaultTimes() Times {
	return Times{Dial: 10 * time.Second, Ping: 30 * time.Second, Silent: 90 * time.Second, Stuck: 20 * time.Second, End: 10 * time.Minute}
}

// Stage is how far a connection has come when it failed.
type Stage int

const (
	AtPort   Stage = iota // nothing answers, or the name leads nowhere
	AtDoor                // something answers, and it is not the door
	AtAnswer              // it is the door, and it does not let this agent in
)

// Trouble is why a connection failed, in words for people. What came from the door or from the system is not fit for a terminal: see
// view.Clean.
type Trouble struct {
	Stage Stage
	text  string
	err   error
}

func (t *Trouble) Error() string { return t.text }

func (t *Trouble) Unwrap() error { return t.err }

// ErrRefused is in the error when the door does not take this computer for the machine that agent.toml names, and will not without a new code.
// It is not when the connection was only cut: that proves nothing.
var ErrRefused = errors.New("the door refuses this computer")

// conn is a connection to the door after its answer.
type conn struct {
	*tls.Conn
	r   *bufio.Reader // has what came with the answer
	raw net.Conn      // below TLS, as the system has it
}

func (c *conn) Read(b []byte) (int, error) { return c.r.Read(b) }

// NetConn is in place of that of TLS, which gives what package pin has put around it: that has no settings of TCP.
func (c *conn) NetConn() net.Conn { return c.raw }

// mostLine is how long a line of the door may be before the language of the controller begins.
const mostLine = 4 << 10

// ask opens a connection, sends the first line and reads the answer. An error is a *Trouble, and then nothing is open.
func (w Way) ask(ctx context.Context, a wire.DoorAsk) (_ *conn, line []byte, err error) {
	ctx, stop := context.WithTimeout(ctx, w.Times.Dial)
	defer stop()
	dial := w.dial
	if dial == nil {
		dial = new(net.Dialer).DialContext
	}
	raw, err := dial(ctx, "tcp", w.Address)
	if err != nil {
		return nil, nil, w.atPort(ctx, err)
	}
	defer func() {
		if err != nil {
			raw.Close()
		}
	}()
	t, err := w.Key.Connect(ctx, raw, w.Doors)
	if err != nil {
		return nil, nil, w.atDoor(ctx, err)
	}
	keep := context.AfterFunc(ctx, func() { raw.Close() })
	b, err := json.Marshal(a)
	if err != nil {
		return nil, nil, err
	}
	// The door may have refused the key already. Then the reason is what a read finds, whatever became of the write.
	t.Write(append(b, '\n'))
	c := &conn{t, bufio.NewReaderSize(t, mostLine), raw}
	line, err = c.r.ReadSlice('\n')
	if err == nil && !keep() {
		err = ctx.Err() // too late: it is closed
	}
	if err != nil {
		return nil, nil, w.atAnswer(ctx, a, err)
	}
	return c, append([]byte(nil), line...), nil
}

func (w Way) atPort(ctx context.Context, err error) error {
	text := fmt.Sprintf("cannot connect to %s: %v", w.Address, bare(err))
	var name *net.DNSError
	switch {
	case errors.As(err, &name) && name.IsNotFound:
		text = fmt.Sprintf("there is no computer with the name in %s", w.Address)
	case errors.As(err, &name):
		text = fmt.Sprintf("the name in %s cannot be looked up: %s", w.Address, name.Err)
	case late(ctx, err):
		text = fmt.Sprintf("%s gave no answer in %s", w.Address, view.Lasts(w.Times.Dial))
	}
	return &Trouble{AtPort, text, err}
}

func (w Way) atDoor(ctx context.Context, err error) error {
	text := fmt.Sprintf("what answers at %s is no dmc door: %v", w.Address, err)
	switch {
	case errors.Is(err, pin.ErrOtherDoor):
		text = fmt.Sprintf("the door at %s has another key than the one that this computer knows. If the controller was set up anew, join again with a new code; else somebody else answers there", w.Address)
	case strings.Contains(err.Error(), "no application protocol"):
		text = fmt.Sprintf("the door at %s speaks another version of the language: dmc on the controller or dmc-agent here is too old", w.Address)
	case late(ctx, err):
		text = fmt.Sprintf("%s takes connections, and then says nothing. That is no dmc door, or it hangs", w.Address)
	case cut(err):
		text = fmt.Sprintf("%s has closed the connection at once. That is no dmc door, or it is busy or stops just now", w.Address)
	}
	return &Trouble{AtDoor, text, err}
}

// atAnswer is for a door that has proven who it is. It looks at the key of the agent only after that, so its no arrives here: as an alert
// of TLS, or, when the system was faster to end the connection, as nothing but the end.
func (w Way) atAnswer(ctx context.Context, a wire.DoorAsk, err error) error {
	unknown := "the door does not know the key of this computer. Its machine was removed there, or another computer has joined in its place. Ask the owner of the controller for a new code, and type dmc-agent connect"
	if a.Secret != "" {
		unknown = "this code is not valid any more. Its time is over, or the door has started again since it was made. Ask the owner of the controller for a new one"
	}
	text := "the answer of the door cannot be read: " + bare(err).Error()
	var op *net.OpError
	switch {
	case errors.As(err, &op) && op.Op == "remote error" && strings.Contains(op.Err.Error(), "bad certificate"):
		text = unknown
		err = fmt.Errorf("%w: %w", ErrRefused, err)
	case late(ctx, err):
		text = fmt.Sprintf("the door at %s did not answer in %s", w.Address, view.Lasts(w.Times.Dial))
	case cut(err):
		text = "the door has closed the connection without a word. When that happens again: " + unknown
	}
	return &Trouble{AtAnswer, text, err}
}

// late tells whether the time was over, or the caller has stopped.
func late(ctx context.Context, err error) bool {
	var timeout net.Error
	return ctx.Err() != nil || errors.As(err, &timeout) && timeout.Timeout()
}

// cut tells whether the other side has ended the connection.
func cut(err error) bool {
	var op *net.OpError
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.ErrClosedPipe) || errors.As(err, &op) && op.Op != "remote error"
}

// bare is an error of the network without the addresses before it.
func bare(err error) error {
	var op *net.OpError
	if errors.As(err, &op) {
		return op.Err
	}
	return err
}

// enter is ask for what lasts: report, stand and carry.
func (w Way) enter(ctx context.Context, ask wire.DoorAsk) (*conn, error) {
	c, line, err := w.ask(ctx, ask)
	if err != nil {
		return nil, err
	}
	var a wire.DoorAnswer
	if err := read(line, &a, &a); err != nil {
		c.Close()
		return nil, err
	}
	if a.Machine != w.Machine {
		c.Close()
		return nil, &Trouble{AtAnswer, fmt.Sprintf("the door knows this computer as %q, and agent.toml says %q. Join again with a new code", a.Machine, w.Machine), ErrRefused}
	}
	return c, nil
}

// read reads the answer of the door. An answer that is a no is an error. head is the part of into that says so.
func read(line []byte, into any, head *wire.DoorAnswer) error {
	if err := json.Unmarshal(line, into); err != nil {
		return &Trouble{AtAnswer, "the answer of the door cannot be read", err}
	}
	if !head.OK {
		return &Trouble{AtAnswer, "the door says: " + head.Why, nil}
	}
	return nil
}

// Report is what an agent has in place of ssh. With yield the door lets it in only while no other agent of its machine reports.
func (w Way) Report(yield bool) link.Dialer {
	return func(ctx context.Context) (io.ReadWriteCloser, error) {
		c, err := w.enter(ctx, wire.DoorAsk{Want: wire.WantReport, Yield: yield})
		if err != nil {
			return nil, err // and not c: that would be an interface that is not nil
		}
		return c, nil
	}
}

// Check asks what a join code is good for, and does not use it up. Doors and Address of the way are those of the code.
func (w Way) Check(ctx context.Context, s pin.Secret) (a wire.DoorCheck, err error) {
	c, line, err := w.ask(ctx, wire.DoorAsk{Want: wire.WantCheck, Secret: s.Text()})
	if err != nil {
		return a, err
	}
	c.Close()
	return a, read(line, &a, &a.DoorAnswer)
}

// Join makes the key of the way that of the machine for which the code is, and returns its name. The door uses the code up before it
// answers: when the answer is lost, only a try to sign in can tell what has become of it. Machine of the way is what the door called this
// computer until now, or empty.
func (w Way) Join(ctx context.Context, s pin.Secret, user string) (machine string, err error) {
	c, line, err := w.ask(ctx, wire.DoorAsk{Want: wire.WantJoin, Secret: s.Text(), User: user})
	if err == nil {
		c.Close()
		var a wire.DoorAnswer
		return a.Machine, read(line, &a, &a)
	}
	var t *Trouble
	if !errors.As(err, &t) || t.Stage != AtAnswer || ctx.Err() != nil {
		return "", err
	}
	again, line, lost := w.ask(ctx, wire.DoorAsk{Want: wire.WantStand, Yield: true})
	if lost != nil {
		return "", err
	}
	again.Close()
	var a wire.DoorAnswer
	if read(line, &a, &a) == nil {
		return a.Machine, nil
	}
	// A repair: the agent of this computer stands there with this key. The door says so only to a key that it knows.
	if w.Machine != "" && a.Why == fmt.Sprintf("another agent of %s is here", w.Machine) {
		return w.Machine, nil
	}
	return "", err
}

// Reach tells how long it takes until something answers at an address.
func Reach(ctx context.Context, address string, most time.Duration) (time.Duration, error) {
	w := Way{Address: address, Times: Times{Dial: most}}
	ctx, stop := context.WithTimeout(ctx, most)
	defer stop()
	began := time.Now()
	c, err := new(net.Dialer).DialContext(ctx, "tcp", address)
	if err != nil {
		return 0, w.atPort(ctx, err)
	}
	c.Close()
	return time.Since(began), nil
}

// Look tells the fingerprint of the door at an address, whichever it is.
func Look(ctx context.Context, address string, most time.Duration) (pin.Fingerprint, error) {
	w := Way{Address: address, Times: Times{Dial: most}}
	ctx, stop := context.WithTimeout(ctx, most)
	defer stop()
	c, err := new(net.Dialer).DialContext(ctx, "tcp", address)
	if err != nil {
		return pin.Fingerprint{}, w.atPort(ctx, err)
	}
	defer c.Close()
	f, err := pin.Look(ctx, c)
	if err != nil {
		return f, w.atDoor(ctx, err)
	}
	return f, nil
}
