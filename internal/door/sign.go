package door

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

const (
	mostFirst   = 1 << 10     // bytes of the first line, with its end
	lastWords   = time.Second // for what the door has said to arrive
	mostUnread  = 1 << 20     // bytes that are thrown away meanwhile
	isHandshake = 0x16        // the first byte of TLS; no method of HTTP begins so
)

// serve is one connection, from its first byte on. The caller closes it.
func (d *Door) serve(ctx context.Context, g *guest) outcome {
	// The times count from the start, so it does not help to send a little now and then.
	g.conn.SetDeadline(g.came.Add(d.o.Limits.Handshake))
	var first [1]byte
	if _, err := io.ReadFull(g.conn, first[:]); err != nil {
		return stranger
	}
	conn := &begun{Conn: g.conn, first: first[:]}
	if first[0] != isHandshake {
		d.web(g, conn)
		return stranger
	}
	t, who, err := d.key.Accept(ctx, conn, d.pins.known(), d.invites())
	if err != nil {
		if !errors.Is(err, os.ErrDeadlineExceeded) && !errors.Is(err, pin.ErrLong) {
			g.farewell() // TLS has told the other side why
		}
		return stranger
	}
	g.conn.SetDeadline(g.came.Add(d.o.Limits.First))
	line, rest, err := firstLine(t)
	switch {
	case errors.Is(err, errLong):
		return g.refuse(t, fmt.Sprintf("the first line is longer than %d bytes", mostFirst))
	case err != nil:
		return stranger
	}
	var ask wire.DoorAsk
	if json.Unmarshal(line, &ask) != nil {
		return g.refuse(t, "the first line is not what the door expects")
	}
	switch {
	case ask.Want == wire.WantCheck:
		return d.check(ctx, g, t, who, ask)
	case ask.Want == wire.WantJoin:
		return d.join(g, t, who, ask)
	case d.pins.machine(who) == "": // it has come this far only in the time of a code
		return g.refuse(t, unknownKey)
	}
	switch ask.Want {
	case wire.WantReport:
		return d.report(ctx, g, t, who, ask, rest)
	case wire.WantStand:
		return d.stand(g, t, who, ask, rest)
	case wire.WantCarry, wire.WantSpeed:
		return d.carry(g, t, who, ask, rest)
	case wire.WantGauge:
		return d.gauge(ctx, g, t, who, ask, rest)
	}
	return g.refuse(t, fmt.Sprintf("this door does not know what %.20q is. It knows %q, %q, %q, %q, %q, %q and %q",
		ask.Want, wire.WantReport, wire.WantStand, wire.WantCarry, wire.WantSpeed, wire.WantGauge, wire.WantCheck, wire.WantJoin))
}

const unknownKey = "the door does not know this key. A new agent, and one whose key was taken away, needs a join code"

// admit lets the agent with this key report or stand, or says why not. Whose key it is was looked up before the handshake, so it is looked
// up again: it may have been taken away since. From here on the connection is in the list of its machine.
func (d *Door) admit(g *guest, who pin.Fingerprint, ask wire.DoorAsk) (machine, why string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	machine = d.pins.machine(who)
	if machine == "" {
		return "", unknownKey
	}
	stands := ask.Want == wire.WantStand
	w := &d.traffic(machine).reports
	if stands {
		w = &d.traffic(machine).stands
	}
	now := time.Now()
	for len(w.signIns) > 0 && now.Sub(w.signIns[0]) >= time.Minute {
		w.signIns = w.signIns[1:]
	}
	switch most := d.o.Limits; {
	case ask.Yield && len(w.in) > 0:
		return "", fmt.Sprintf("another agent of %s is here", machine)
	case !stands && len(w.in) >= most.Reports:
		return "", fmt.Sprintf("%s has %d connections here already. Try again when one of them has ended", machine, len(w.in))
	case len(w.signIns) >= most.SignIns:
		return "", fmt.Sprintf("%s has signed in %d times within a minute. Try again in a minute", machine, len(w.signIns))
	}
	if stands { // there is one, and the newest is the one that lives
		for _, o := range w.in {
			select {
			case o.calls <- wire.DoorLine{No: fmt.Sprintf("another agent of %s has taken this place", machine)}:
			default: // it does not even take its calls
			}
			time.AfterFunc(lastWords, func() { o.conn.Close() })
		}
		w.in = nil
	}
	w.signIns = append(w.signIns, now)
	w.in = append(w.in, g)
	g.who = who
	d.stopWaiting(g)
	return machine, ""
}

// begun is a connection whose first byte was read already.
type begun struct {
	net.Conn
	first []byte
}

func (b *begun) Read(p []byte) (int, error) {
	if len(b.first) > 0 && len(p) > 0 {
		n := copy(p, b.first)
		b.first = b.first[n:]
		return n, nil
	}
	return b.Conn.Read(p)
}

var errLong = errors.New("the first line is too long")

// firstLine reads the first line, without its end, and what came behind it in the same piece. It never has more than mostFirst in memory.
func firstLine(r io.Reader) (line, rest []byte, err error) {
	b := make([]byte, mostFirst)
	for n := 0; n < len(b); {
		more, err := r.Read(b[n:])
		if i := bytes.IndexByte(b[n:n+more], '\n'); i >= 0 {
			return b[:n+i], b[n+i+1 : n+more], nil
		}
		if n += more; err != nil {
			return nil, nil, err
		}
	}
	return nil, nil, errLong
}

// answer sends a line of the door.
func answer(w io.Writer, a any) error {
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// refuse says why somebody is not let in. To an agent the words are those of the door, never those of the system: they leave this computer.
func (g *guest) refuse(w io.Writer, why string) outcome {
	g.finish(w, wire.DoorAnswer{Why: why}) // an Answer looks the same
	return refused
}

// finish sends the last line of the door. w is the connection of g, or the TLS in it.
func (g *guest) finish(w io.Writer, a any) {
	g.conn.SetDeadline(time.Now().Add(lastWords))
	if answer(w, a) == nil {
		if t, ok := w.(*tls.Conn); ok {
			t.CloseWrite()
		}
		g.farewell()
	}
}

// farewell waits until the other side has closed, but not for long. When a connection is closed while something that came is still unread,
// the system takes back what was sent last, and with it the reason.
func (g *guest) farewell() {
	g.conn.SetDeadline(time.Now().Add(lastWords))
	g.closeWrite()
	io.Copy(io.Discard, io.LimitReader(g.conn, mostUnread))
}

func (g *guest) closeWrite() error {
	if half, ok := g.conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return nil // a pipe in a test
}
