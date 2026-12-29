package door

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"encoding/json"
	"io"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// stand keeps the way on which the door can call an agent. rest came with its first line.
func (d *Door) stand(g *guest, t *tls.Conn, who pin.Fingerprint, ask wire.DoorAsk, rest []byte) outcome {
	machine, why := d.admit(g, who, ask)
	if why != "" {
		return g.refuse(t, why)
	}
	d.letIn()
	g.conn.SetDeadline(time.Now().Add(d.o.Limits.Stuck))
	if answer(t, wire.DoorAnswer{OK: true, Machine: machine}) != nil {
		return entered
	}
	g.conn.SetDeadline(time.Time{})

	gone, silent := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(silent)
		d.speak(g, t, gone)
	}()
	d.listenTo(t, who, machine, rest)
	close(gone)
	g.conn.Close() // it may wait in a Write
	<-silent
	return entered
}

// speak sends the calls, and a ping now and then, until another agent has taken the place of this one.
func (d *Door) speak(g *guest, t *tls.Conn, gone <-chan struct{}) {
	tick := time.NewTicker(d.o.Limits.Ping)
	defer tick.Stop()
	for {
		line := wire.DoorLine{Ping: 1}
		select {
		case <-gone:
			return
		case line = <-g.calls:
		case <-tick.C:
		}
		t.SetWriteDeadline(time.Now().Add(d.o.Limits.Stuck))
		if answer(t, line) != nil {
			g.conn.Close()
			return
		}
		if line.No != "" { // admit closes the connection when the other side does not
			t.CloseWrite()
			g.closeWrite()
			return
		}
		t.SetWriteDeadline(time.Time{}) // TLS also writes on its own, when it reads
	}
}

// listenTo reads what the agent says, no faster than one that reports, until nothing has come for too long.
func (d *Door) listenTo(t *tls.Conn, who pin.Fingerprint, machine string, rest []byte) {
	r := bufio.NewReaderSize(io.MultiReader(bytes.NewReader(rest), t), mostFirst)
	p := d.pace()
	for {
		if t.SetReadDeadline(time.Now().Add(d.o.Limits.Silent)) != nil {
			return // it was cut, and what it has said before does not count any more
		}
		text, err := r.ReadSlice('\n')
		if err != nil {
			return // also when the line is too long
		}
		var line wire.DoorLine
		known := json.Unmarshal(text, &line) == nil
		if known && line.No == "" && line.At != "" {
			d.listens(who, line.Token, line.At)
		}
		if known && line.No != "" {
			no := arrival{why: machine + " says: " + line.No}
			switch line.No {
			case wire.NoSSH:
				no.lacks = LacksSSH
			case wire.NoPlace:
				no.lacks = LacksPlace
			case wire.NoSpeed:
				no.lacks = LacksSpeed
			case wire.NoMore:
				no.lacks = LacksTime
			}
			if strings.HasPrefix(line.No, wire.NoIdea) {
				no = arrival{why: "the agent there is too old. " + no.why, lacks: LacksAgent}
			}
			d.decline(who, line.Token, no)
		}
		time.Sleep(p.wait(text, time.Now()))
	}
}
