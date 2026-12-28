package link

import (
	"context"
	"io"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
)

// Half is a connection on which this side can end what it says and still hear the other.
type Half interface {
	io.ReadWriteCloser
	CloseWrite() error
}

// Beside starts a dmc on the machine of the controller, over the ssh and with the key that a command has for its way there, and connects
// with its stdin and stdout. A shell reads the words, but name, which comes last, stays as it is. A key with a forced command starts what
// that says, whatever the words are. The error of Close has an ExitCode when the program has ended with one.
func Beside(l conf.Link, name string, words ...string) (Half, error) {
	args, err := sshFor(l, append(words, quoted(name))...)
	if err != nil {
		return nil, err
	}
	ssh, err := sshPath()
	if err != nil {
		return nil, err
	}
	p, err := start(ssh, args)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// DialDoor connects with the socket of a door on this machine.
func DialDoor(ctx context.Context, path string) (Half, error) {
	conn, err := dialOr(ctx, path, "no door runs here, start dmc door")
	if err != nil {
		return nil, err
	}
	return conn.(Half), nil // every connection of a socket is one
}
