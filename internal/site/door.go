package site

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/sched"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// programs are the names of the files that the door gives to new machines.
var programs = map[string]string{view.KindLinux: door.AgentLinux, view.KindWindows: door.AgentWindows}

// file returns the address of the door and the SHA-256 of the program for this kind of machine, as it is now.
func (s *Site) file(kind string) (address, hash string, err error) {
	name := programs[kind]
	if name == "" {
		return "", "", fmt.Errorf("%q is not a kind of machine: linux or windows", kind)
	}
	c, err := conf.LoadDoor(s.Door)
	if err != nil {
		return "", "", err
	}
	path := filepath.Join(s.Agents, name)
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", fmt.Errorf("the door has no agent for %s to give away. Put it there on the controller: %s", kind, path)
	}
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", "", err
	}
	if n == 0 {
		return "", "", fmt.Errorf("the file %s is empty", path)
	}
	return c.Listen, hex.EncodeToString(h.Sum(nil)), nil
}

// doorTime is how long the door may take. For a carry it waits itself, for the agent.
const doorTime = 20 * time.Second

// ask sends one line to the door. After a carry the connection goes on.
func (s *Site) ask(ctx context.Context, q door.Ask) (net.Conn, *bufio.Reader, door.Answer, error) {
	var a door.Answer
	ctx, stop := context.WithTimeout(ctx, doorTime)
	defer stop()
	conn, err := new(net.Dialer).DialContext(ctx, "unix", s.Socket)
	if err != nil {
		return nil, nil, a, fmt.Errorf("the door does not run on the controller. Start it there: systemctl --user start dmc-door (%w)", err)
	}
	conn.SetDeadline(time.Now().Add(doorTime))
	b, err := json.Marshal(q)
	if err == nil {
		_, err = conn.Write(append(b, '\n'))
	}
	r := bufio.NewReader(conn)
	if err == nil {
		b, err = r.ReadBytes('\n')
	}
	if err == nil {
		err = json.Unmarshal(b, &a)
	}
	if err != nil {
		err = fmt.Errorf("the door does not answer: %w", err)
	} else if !a.OK {
		err = errors.New("the door says: " + a.Why)
	}
	if err != nil {
		conn.Close()
		return nil, nil, a, err
	}
	return conn, r, a, nil
}

func (s *Site) door(ctx context.Context, q door.Ask) (door.Answer, error) {
	conn, _, a, err := s.ask(ctx, q)
	if err == nil {
		conn.Close()
	}
	return a, err
}

// who is nil for a machine that has not joined.
func (s *Site) who(ctx context.Context, machine string) (*door.Machine, error) {
	a, err := s.door(ctx, door.Ask{Want: door.AskWho})
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(a.Machines, func(m door.Machine) bool { return m.Machine == machine }); i >= 0 {
		return &a.Machines[i], nil
	}
	return nil, nil
}

func (s *Site) code(ctx context.Context, machine string) (string, int64, error) {
	a, err := s.door(ctx, door.Ask{Want: door.AskCode, Machine: machine})
	return a.Code, a.LeftS, err
}

// unpin forgets the key of a machine. fresh: it is one from before, and not that of a machine which somebody has added meanwhile. One that is
// configured is closed before that, so that no new job comes while it is taken out; so is one whose file is gone while the controller still has it. Not
// one that dmc cannot take out: it stays, and may go on over ssh. When neither the files nor the controller have it, a mark that was left goes too. So
// does that of one without an agent of its own, once the controller has it like that too: dmc agent add would never come to its end there.
func (s *Site) unpin(ctx context.Context, machine string, fresh bool) error {
	m, err := conf.LoadMachines(s.Config)
	gone := false
	if err == nil && !fresh && agentless(m, machine) {
		if _, err = s.door(ctx, door.Ask{Want: door.AskRemove, Machine: machine}); err != nil {
			return err
		}
		// Before its restart the controller can still have it as one with an agent of its own, which nobody has tested.
		if a, silent := s.lookAgain(ctx); silent != nil || !agentlessNow(a, machine) {
			return nil
		}
		return s.unmark(machine)
	}
	switch {
	case err != nil && fresh:
		return err
	case err != nil: // whatever is wrong with the files, that computer has no way in any more
	case fresh && m.Tree(machine) != nil:
		return meanwhile(machine + " is there already")
	default:
		files := m.Tree(machine) != nil
		if _, err := s.own(m, machine); files && err != nil {
			break
		}
		a, silent := s.lookAgain(ctx)
		if gone = !files && silent == nil && Tree(a, machine) == nil; gone || !files && silent != nil {
			break
		}
		if _, err := s.close(ctx, m, a, machine); err != nil {
			return err
		}
	}
	if _, err = s.door(ctx, door.Ask{Want: door.AskRemove, Machine: machine}); err == nil && gone {
		err = s.unmark(machine)
	}
	return err
}

// agentless tells whether a machine has no agent of its own: it is inside another one, or the controller runs on it.
func agentless(m *conf.Machines, name string) bool {
	return m.Here == name || slices.ContainsFunc(m.Sched.Machines, func(c sched.MachineConfig) bool { return c.Name == name && c.Parent != "" })
}

// agentlessNow tells the same of the running controller.
func agentlessNow(a *view.Answer, name string) bool {
	m := machine(a, name)
	return m != nil && (m.Parent != "" || name == a.Controller.Machine)
}

// sshd looks whether an ssh server answers behind the agent. It says its version first, so nobody has to sign in. A server may count that
// against the address, which is 127.0.0.1 for all who come this way: a second each time. So nobody should ask much more often than that.
func (s *Site) sshd(ctx context.Context, machine string) error {
	conn, r, _, err := s.ask(ctx, door.Ask{Want: door.AskCarry, Machine: machine})
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(doorTime / 2))
	r = bufio.NewReader(io.LimitReader(r, 8<<10))
	for {
		line, err := r.ReadString('\n')
		if strings.HasPrefix(line, "SSH-2.0-") {
			return nil
		}
		if err != nil {
			return fmt.Errorf("no ssh server answers on %s", machine)
		}
	}
}
