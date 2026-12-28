package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/door"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/speed"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// speedWithin is how long a measurement may take from its begin on. The limits of the door are less than that. Tests shorten it.
var speedWithin = time.Minute

// speedtest is dmc speedtest. The door measures; this asks it, and asks the controller whether a job would be disturbed.
func speedtest(cmd command, args []string, s streams) int {
	f := newFlags(cmd.name)
	force := f.Bool("force", false, "also while a job has a seat there")
	raw := f.Bool("json", false, "print the result for programs, one object on one line")
	socket := f.String("socket", "", "`path` where the controller listens on this machine; the door is beside it. client.toml is not read then")
	pass := f.Bool("pass", false, "for a dmc speedtest on another machine, which starts this one over ssh: ask the door on this machine, and pass its answers on")
	busy := f.Bool("busy", false, "with --pass: a job has a seat there")
	machine, code, ok := cmd.parse(f, args, s)
	if !ok {
		return code
	}
	ask := door.Ask{Want: door.AskSpeed, Machine: machine, Busy: *busy}
	if *pass {
		ctx, stop := context.WithTimeout(context.Background(), passWithin())
		defer stop()
		return passOn(ctx, ask, *socket, s)
	}

	var jobs []string
	if !*force {
		var err error
		if jobs, err = jobsOn(machine, *socket); err != nil {
			s.say("whether a job runs on %s is not known; --force measures all the same", machine)
			return s.fail(err)
		}
	}
	var flags []string
	if ask.Busy = len(jobs) > 0; ask.Busy {
		flags = append(flags, "--busy")
	}
	ctx, stop := context.WithTimeout(context.Background(), doorWithin)
	defer stop()
	conn, err := toDoor(ctx, cmd.name, ask, *socket, flags...)
	if err != nil {
		return s.fail(err)
	}
	r, err := throughDoor(ctx, conn)
	switch {
	case err != nil && ask.Busy && exitCode(err) == codeFull:
		err = &failure{codeFull, fmt.Errorf("%s has a seat for %s. Try again when no job is there, or measure all the same with --force", machine, strings.Join(jobs, ", "))}
	case err != nil && strings.HasPrefix(err.Error(), "this door does not know what "):
		err = &failure{codeAway, errors.New("the door is too old to measure the speed. Put the newer dmc on the machine of the controller, and start dmc door again")}
	}
	if err != nil {
		return s.fail(err)
	}
	if !*raw {
		s.say("measuring %s, some 20 seconds", machine)
	}
	result, err := measured(conn, r)
	if err != nil {
		return s.fail(err)
	}
	if err := printSpeed(s.out, result, *raw); err != nil {
		s.say("%v", err)
		return codeWrite
	}
	return codeOK
}

func exitCode(err error) int {
	var f *failure
	if errors.As(err, &f) {
		return f.code
	}
	return codeWrong
}

// jobsOn names the jobs that have a seat on a machine or on one inside it: they share its line.
func jobsOn(machine, socket string) (jobs []string, err error) {
	open := newDesk
	if socket != "" {
		open = func() (*desk, error) { return deskAt(socket), nil }
	}
	d, err := open()
	if err != nil {
		return nil, err
	}
	defer d.close()
	a, err := d.look(wire.Read{What: "queue"})
	if err != nil {
		return nil, err
	}
	in := map[string]string{}
	for _, m := range a.Machines {
		in[m.Name] = m.Parent
	}
	for _, j := range a.Running {
		at := j.Machine
		for range a.Machines { // a machine inside itself would have no end
			if at == machine || at == "" {
				break
			}
			at = in[at]
		}
		if at == machine {
			jobs = append(jobs, j.ID+" of "+j.Project)
		}
	}
	return jobs, nil
}

// deskAt asks the controller that listens at this path, as the owner.
func deskAt(path string) *desk {
	return &desk{conf: &conf.Client{}, within: connectWithin, connect: func(*desk) link.Link {
		return link.Start(context.Background(), func(ctx context.Context) (io.ReadWriteCloser, error) {
			c, err := link.Enter(ctx, path, wire.Gate{Role: wire.Owner})
			if err != nil {
				return nil, err // and not c: that would be an interface that is not nil
			}
			return c, nil
		}, wire.Hello{Proto: wire.Proto, Version: host.Version})
	}}
}

// measured waits for the last answer of the door, and closes conn. Until then its side has to stay open: when it ends, the door stops.
func measured(conn link.Half, r *bufio.Reader) (*speed.Result, error) {
	late := time.AfterFunc(speedWithin, func() { conn.Close() })
	a, err := hearDoor(r)
	intime := late.Stop()
	conn.Close()
	switch {
	case !intime:
		err = fmt.Errorf("the door has not said within %s what it has measured", speedWithin)
	case err != nil:
		err = fmt.Errorf("the connection was cut before the speed was measured: %w", err)
	case !a.OK:
		return nil, &failure{lacks(a.Lacks), errors.New(a.Why)}
	case a.Speed == nil:
		err = errors.New("the answer of the door says nothing about the speed")
	default:
		return a.Speed, nil
	}
	return nil, &failure{codeAway, err}
}

func printSpeed(w io.Writer, r *speed.Result, raw bool) error {
	if raw {
		b, err := json.Marshal(r)
		if err == nil {
			_, err = fmt.Fprintf(w, "%s\n", view.Escape(b))
		}
		return err
	}
	trip := "less than 1 ms"
	if r.RoundTrip >= 1000 {
		trip = fmt.Sprintf("%.0f ms", float64(r.RoundTrip)/1000)
	}
	_, err := fmt.Fprintf(w, "to the agent %.1f Mbit/s\nfrom the agent %.1f Mbit/s\nround trip %s\nThis is one encrypted TCP connection through the door.\n",
		float64(r.To.Bits)/1e6, float64(r.From.Bits)/1e6, trip)
	return err
}
