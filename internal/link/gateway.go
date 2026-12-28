package link

import (
	"context"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// lastWords is how long what the controller has said may still take on its way out, after ssh or the controller has gone. A test
// shortens it.
var lastWords = 10 * time.Second

// Gateway connects a program behind ssh with the socket at path. It writes the Gate before it reads a byte of in, and then only
// copies: whatever the program sends comes after it, and the controller takes a Gate only as the first line.
//
// It ends with ctx, when the controller has closed and all that it said is out, and [lastWords] after in has ended or the controller
// did not take something. A Read of in or a Write to out can then still wait, so the program has to end too.
func Gateway(ctx context.Context, path string, g wire.Gate, in io.Reader, out io.Writer) error {
	conn, err := Enter(ctx, path, g)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	over := make(chan struct{}, 2)
	go func() {
		io.Copy(out, conn) // an error only says which side has gone, and that is how it always ends
		over <- struct{}{}
	}()
	go func() {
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
