package link

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// lastWords is how long what the controller has said may still take on its way out, after ssh or the controller has gone. A test
// shortens it.
var lastWords = 10 * time.Second

// Gateway connects a program behind ssh with the socket at path. It writes the Gate before it reads a byte of in, and then only
// copies: whatever the program sends comes after it, and the controller takes a Gate only as the first line.
//
// It ends with ctx, when the controller has closed and all that it said is out, and [lastWords] after in has ended or the controller
// did not take something. A Read of in or a Write to out can then still wait, so the program has to end too.
//
// There is one line that it reads itself: an agent that begins with [wire.KindGauge] wants to know how fast its line is. Then the gateway
// measures with it, see [Gauged], and nothing else goes over this connection.
func Gateway(ctx context.Context, path string, g wire.Gate, in io.Reader, out io.Writer) error {
	conn, err := Enter(ctx, path, g)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	over, copied := make(chan struct{}, 2), make(chan struct{})
	var gauges atomic.Bool
	go func() {
		defer close(copied)
		io.Copy(out, conn) // an error only says which side has gone, and that is how it always ends
		if !gauges.Load() {
			over <- struct{}{}
		}
	}()
	go func() {
		if g.Role == wire.Agent {
			key, all := begins(in)
			if in = all; key != nil {
				// The controller has said nothing yet, so the other goroutine has read nothing when it is woken.
				gauges.Store(true)
				conn.SetReadDeadline(time.Now())
				<-copied
				ready := func(a wire.Answer) error { return wire.Write(out, wire.KindAnswer, 0, a) }
				Gauged(ctx, conn, key.Key, inOut{in, out}, ready, func() {}) // out ends with this program
				over <- struct{}{}
				return
			}
		}
		feed(conn, in)
		time.Sleep(lastWords)
		over <- struct{}{}
	}()
	select {
	case <-over:
	case <-ctx.Done():
	}
	return ctx.Err()
}

type inOut struct {
	io.Reader
	io.Writer
}

// mostFirst is far above what a Hello has.
const mostFirst = 4 << 10

// begins reads the first line. all is what has to be read from now on: without a key it begins with that line.
func begins(in io.Reader) (key *wire.Gauge, all io.Reader) {
	r := bufio.NewReaderSize(in, mostFirst)
	first, err := r.ReadSlice('\n')
	var l wire.Line
	if err == nil && json.Unmarshal(first, &l) == nil && l.Kind == wire.KindGauge {
		key = new(wire.Gauge)
		json.Unmarshal(l.Body, key) // one without a key gets its no from the controller
		return key, r
	}
	return nil, io.MultiReader(bytes.NewReader(bytes.Clone(first)), r)
}

// Enter connects with the socket at path and writes the Gate. All that is written after it counts as said by the one whom the Gate names.
func Enter(ctx context.Context, path string, g wire.Gate) (net.Conn, error) {
	if err := usable(g); err != nil {
		return nil, err
	}
	conn, err := dialSocket(ctx, path)
	if err != nil {
		return nil, err
	}
	if err := wire.Write(conn, wire.KindGate, 0, g); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// feed copies in to the controller and closes the connection at its end: ssh has gone, and nobody reads an answer any more. When the
// controller has closed, it leaves the connection alone: the last words, such as a Bye, may still be on their way out.
func feed(conn net.Conn, in io.Reader) {
	b := make([]byte, 32<<10)
	for {
		n, err := in.Read(b)
		if n > 0 {
			if _, err := conn.Write(b[:n]); err != nil {
				return
			}
		}
		if err != nil {
			conn.Close()
			return
		}
	}
}

// usable refuses what could only be a slip in the line of the key. Without a machine, such a key would speak for all of them.
func usable(g wire.Gate) error {
	switch g.Role {
	case wire.Owner, wire.View:
		return nil
	case wire.CI, wire.Agent:
		if g.Machine == "" {
			return fmt.Errorf("the role %s needs --machine", g.Role)
		}
		return nil
	}
	return fmt.Errorf("there is no role %q. Use %s, %s, %s or %s", g.Role, wire.Owner, wire.CI, wire.View, wire.Agent)
}
