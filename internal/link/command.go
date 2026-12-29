package link

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// SSH returns the path of the ssh that every connection here uses.
func SSH() (string, error) { return sshPath() }

// Command starts dmc on the machine of the controller with these words, over the ssh of the commands. They are fixed words of this program:
// a shell reads them over there. Everything else goes over the connection. Close waits for the end, and says how it was, see [Exit].
//
// A key with a forced command does not start it: that one comes to the gateway, whatever is asked for.
func Command(ctx context.Context, l conf.Link, words ...string) (io.ReadWriteCloser, error) {
	if len(l.Connect) > 0 {
		return nil, errors.New("client.toml has connect, a command of its own for the way to the controller. This needs controller and program in its place, because dmc also has to work over there")
	}
	args, err := commandArgs(l, words)
	if err != nil {
		return nil, err
	}
	ssh, err := sshPath()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return start(ssh, args)
}

// commandArgs has these words in the place of gateway. That is the last word of the owner, whose key needs no more.
func commandArgs(l conf.Link, words []string) ([]string, error) {
	args, err := sshArgs(l, wire.Gate{Role: wire.Owner})
	if err != nil {
		return nil, err
	}
	return append(args[:len(args)-1], words...), nil
}

// Exit returns the exit code and the last words of a program that has ended with an error: what Close has said of it.
func Exit(closed error) (code int, said string) {
	var e *exited
	if errors.As(closed, &e) {
		return e.code, e.said
	}
	return 0, ""
}

// Local asks the controller on this machine one question, as its owner, over a connection of its own.
func Local(ctx context.Context, hello wire.Hello, kind string, body any) (wire.Answer, error) {
	c := Start(ctx, To(conf.Link{Controller: "local"}), hello)
	defer c.Close()
	a, err := c.Ask(ctx, kind, body)
	if s := c.State(); err != nil && s.Err != nil {
		err = fmt.Errorf("%w: %w", err, s.Err)
	}
	return a, err
}
