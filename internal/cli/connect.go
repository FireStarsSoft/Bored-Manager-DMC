package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// doorWithin is how long it may take until the door has answered: ssh gives up after 10 seconds without a network, and the door after
// another 10 without the agent. Tests shorten it.
var doorWithin = 30 * time.Second

// passWithin is doorWithin for the side that --pass starts. It is over first, so that what that side has seen still arrives.
func passWithin() time.Duration { return doorWithin * 2 / 3 }

// beside is replaced by tests.
var beside = link.Beside

// connect is dmc connect. ssh starts it and speaks through it with the ssh server of a machine whose agent waits at the door.
func connect(cmd command, args []string, s streams) int {
	f := newFlags(cmd.name)
	socket := f.String("socket", "", "`path` where the controller listens on this machine; the door is beside it. client.toml is not read then")
	pass := f.Bool("pass", false, "for a dmc connect on another machine, which starts this one over ssh: ask the door on this machine, and pass its answer on")
	direct := f.String("direct", "", "with --pass: ask the agent of the machine to let these `addresses` in without the door for a moment, and where, instead of connecting")
	machine, code, ok := cmd.parse(f, args, s)
	if !ok {
		return code
	}
	ask := door.Ask{Want: door.AskCarry, Machine: machine}
	if *direct != "" {
		if ask.Want, ask.From = door.AskDirect, strings.Split(*direct, ","); !*pass {
			return s.fail(errors.New("--direct is only for a dmc that starts this one with --pass"))
		}
	}
	within := doorWithin
	if *pass {
		within = passWithin()
	}
	ctx, stop := context.WithTimeout(context.Background(), within)
	defer stop()
	if *pass {
		return passOn(ctx, ask, *socket, s)
	}
	conn, err := toDoor(ctx, cmd.name, ask, *socket)
	if err != nil {
		return s.fail(err)
	}
	r, err := throughDoor(ctx, conn)
	if err != nil {
		return s.fail(err)
	}
	return s.couple(conn, r)
}

// toDoor connects with the door, which is asked already. name is the command that asks: with --pass it is the other side of itself, and
// flags are what else it needs there.
func toDoor(ctx context.Context, name string, ask door.Ask, socket string, flags ...string) (link.Half, error) {
	if socket == "" {
		c, err := conf.LoadClient()
		switch {
		case err != nil:
			return nil, err
		case len(c.Command.Connect) > 0:
			return nil, errors.New("client.toml reaches the controller with a program of its own (connect), and that way does not lead to the door. Name the controller there with controller and program; or, on its own machine, use dmc " + name + " --socket")
		case c.Command.Controller != "local":
			conn, err := beside(c.Command, ask.Machine, append([]string{name, "--pass"}, flags...)...)
			if err != nil {
				err = &failure{codeAway, err}
			}
			return conn, err
		}
	}
	return askDoor(ctx, ask, socket)
}

// askDoor asks the door on this machine.
func askDoor(ctx context.Context, ask door.Ask, socket string) (link.Half, error) {
	path, err := socketPath(socket)
	if err != nil {
		return nil, err
	}
	conn, err := link.DialDoor(ctx, filepath.Join(filepath.Dir(path), door.SocketName))
	if err != nil {
		return nil, &failure{codeAway, err}
	}
	b, err := json.Marshal(ask)
	if err == nil {
		_, err = conn.Write(append(b, '\n'))
	}
	if err != nil {
		conn.Close()
		return nil, &failure{codeAway, fmt.Errorf("the door does not take the question: %w", err)}
	}
	return conn, nil
}

// passOn is the part on the machine of the controller. The answer of the door goes to the other dmc, and so does the lack of a door.
func passOn(ctx context.Context, ask door.Ask, socket string, s streams) int {
	conn, err := askDoor(ctx, ask, socket)
	var r *bufio.Reader
	var line []byte
	if err == nil {
		r = bufio.NewReader(conn)
		line, err = answerOf(ctx, conn, r)
	}
	if err != nil {
		if b, wrong := json.Marshal(door.Answer{Why: "on the machine of the controller: " + err.Error(), Lacks: door.LacksDoor}); wrong == nil {
			s.out.Write(append(b, '\n'))
		}
		return s.fail(err)
	}
	return s.couple(conn, io.MultiReader(bytes.NewReader(line), r))
}

// answerOf waits for the first line of a door on this machine. One that hangs must not keep this program: nobody sees here that the ssh
// before it has gone. After an error conn is closed.
func answerOf(ctx context.Context, conn link.Half, r *bufio.Reader) ([]byte, error) {
	keep := context.AfterFunc(ctx, func() { conn.Close() })
	line, err := r.ReadBytes('\n')
	switch {
	case !keep():
		err = fmt.Errorf("the door has not answered in %s", view.Lasts(passWithin()))
	case err != nil:
		err = fmt.Errorf("the door has ended the connection before it has answered: %w", err)
	default:
		return line, nil
	}
	conn.Close()
	return nil, &failure{codeAway, err}
}

// throughDoor waits until the door has said yes. Until then nothing of ssh may go out: a key that leads to the controller would give it
// that to read. r has what came behind the answer. After an error conn is closed.
func throughDoor(ctx context.Context, conn link.Half) (r *bufio.Reader, err error) {
	r, _, err = heard(ctx, conn)
	return r, err
}

// heard is throughDoor with all that the door has said.
func heard(ctx context.Context, conn link.Half) (r *bufio.Reader, a door.Answer, err error) {
	var late atomic.Bool
	defer context.AfterFunc(ctx, func() { late.Store(true); conn.Close() })()
	r = bufio.NewReader(conn)
	a, err = hearDoor(r)
	switch {
	case err == nil && a.OK:
		return r, a, nil
	case err == nil:
		conn.Close()
		return nil, a, &failure{lacks(a.Lacks), errors.New(a.Why)}
	}
	ended := conn.Close()
	var left interface{ ExitCode() int }
	switch {
	case errors.Is(err, errNotOwner):
		return nil, a, err
	case late.Load():
		return nil, a, &failure{codeAway, fmt.Errorf("the door has not answered in %s. When ssh comes to the controller with a key for CI or for an agent, it never does: this needs your own key", view.Lasts(doorWithin))}
	case errors.As(ended, &left):
		code := codeAway
		if n := left.ExitCode(); n == 127 || n == 255 { // of ssh: no dmc over there, or no way to it
			code = n
		}
		return nil, a, &failure{code, fmt.Errorf("no answer from the machine of the controller: %w", ended)}
	}
	return nil, a, &failure{codeAway, fmt.Errorf("the connection was cut before the door has answered: %w", err)}
}

// lacks is the exit code for what is missing.
func lacks(part string) int {
	switch part {
	case door.LacksMachine, door.LacksSSH, door.LacksSpeed:
		return codeNever
	case door.LacksPlace, door.LacksTime:
		return codeFull
	}
	return codeAway
}

var errNotOwner = errors.New("the controller answers in place of its door: ssh comes there with a key for CI, for an agent or for looking, and this needs your own")

// mostOther is how many lines may come before the answer of the door, such as what a login script prints.
const mostOther = 200

func hearDoor(r *bufio.Reader) (a door.Answer, err error) {
	for range mostOther {
		line, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return a, err
		}
		var one struct {
			OK   *bool  `json:"ok"`
			Kind string `json:"t"` // of a line of the controller
		}
		switch {
		case json.Unmarshal(line, &one) != nil:
		case one.OK != nil:
			return a, json.Unmarshal(line, &a)
		case one.Kind == wire.KindAnswer || one.Kind == wire.KindBye || one.Kind == wire.KindWelcome:
			return a, errNotOwner
		}
	}
	return a, errors.New("what comes from the machine of the controller is no answer of a door")
}

// couple copies until the side of the door has ended and all that it has said is out. The end of ssh is passed on, and is not the end
// here: what is on its way may still count. r reads from conn.
func (s streams) couple(conn link.Half, r io.Reader) int {
	var gone atomic.Bool // ssh is, or does not listen any more: then nobody wants to read what became of the rest
	go func() {
		io.Copy(conn, s.in) // an error is an end too: of ssh, or of the door, which the other direction sees
		gone.Store(true)
		conn.CloseWrite()
	}()
	_, err := io.Copy(watched{s.out, &gone}, r)
	conn.Close() // how a way that has worked comes to its end is for ssh to say
	if err != nil && !gone.Load() {
		s.say("the connection was cut: %v", err)
		return codeAway
	}
	return codeOK
}

// watched notes that nobody takes what is written.
type watched struct {
	io.Writer
	gone *atomic.Bool
}

func (w watched) Write(b []byte) (int, error) {
	n, err := w.Writer.Write(b)
	if err != nil {
		w.gone.Store(true)
	}
	return n, err
}
