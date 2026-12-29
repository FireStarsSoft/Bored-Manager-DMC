package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/signal"
	"syscall"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/site"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// siteWords start the other half of dmc agent add on the machine of the controller. They never change with what somebody types.
var siteWords = []string{"agent", "there"}

// siteMain is dmc agent there. The one who starts it is dmc itself, over ssh.
func siteMain(c command, args []string, s streams) int {
	if _, code, ok := c.parse(newFlags(c.name), args, s); !ok {
		return code
	}
	here, err := site.Here(host.Version)
	if err != nil {
		return s.fail(err)
	}
	// What is begun is brought to its end: a file has to fit the controller that runs.
	signal.Ignore(syscall.SIGTERM, syscall.SIGHUP)
	if err := here.Serve(context.Background(), s.in, s.out); err != nil {
		return s.fail(err)
	}
	return codeOK
}

// openSite connects with it. Tests put another one in its place.
var openSite = func(ctx context.Context, l conf.Link) (io.ReadWriteCloser, error) {
	if l.Controller != "local" {
		return link.Command(ctx, l, siteWords...)
	}
	here, err := site.Here(host.Version)
	if err != nil {
		return nil, err
	}
	ours, theirs := net.Pipe()
	go func() {
		defer theirs.Close()
		here.Serve(context.WithoutCancel(ctx), theirs, theirs)
	}()
	return ours, nil
}

// distant is the connection with it. The next question makes a new one when the one before was cut.
type distant struct {
	to   conf.Link
	conn io.ReadWriteCloser
	r    *bufio.Reader
	met  bool // it has answered before
}

const (
	siteWithin = time.Minute
	// A change can restart the controller twice, and each time wait for it. Nobody ends that in the middle, also not with Ctrl+C.
	changeWithin = 5 * time.Minute
	mostSiteLine = 256 << 10
)

// said is a refusal, nearly always of the other half, in contrast to no answer at all.
type said struct {
	text string
	back bool // the files are those from before
}

func (e *said) Error() string { return e.text }

// lost is a change without an answer. The other half brings it to its end all the same, so here nobody knows how that was.
type lost struct{ err error }

func (e *lost) Error() string {
	return fmt.Sprintf("it is not known whether the change was made, because its answer did not come: %v. Type the same command again: it finds out, and goes on from there", e.err)
}

func (e *lost) Unwrap() error { return e.err }

// undone tells whether a change that failed has left everything as it was. Nobody may conclude that from an answer that did not come.
func undone(err error) bool {
	var no *said
	return errors.As(err, &no) && no.back
}

// news tells whether an error says how a change has ended. That has to be read, also by somebody who has pressed Ctrl+C meanwhile.
func news(err error) bool {
	var no *said
	var l *lost
	return errors.As(err, &no) || errors.As(err, &l)
}

// restarts are the wants after which the controller starts anew.
func restarts(want string) bool {
	return want == site.Put || want == site.Docker || want == site.Remove
}

// changes are those that change something at all.
func changes(want string) bool {
	return restarts(want) || want == site.Agree || want == site.Invite || want == site.Open || want == site.Unpin
}

// ask puts one question.
func (d *distant) ask(ctx context.Context, q site.Ask) (site.Answer, error) {
	if !changes(q.Want) {
		return d.send(ctx, siteWithin, q)
	}
	within := siteWithin
	if restarts(q.Want) {
		within = changeWithin
	}
	a, err := d.send(context.WithoutCancel(ctx), within, q)
	if err != nil && !news(err) {
		var f *failure
		if !errors.As(err, &f) {
			f = &failure{code: codeAway}
		}
		err = &failure{f.code, &lost{err}}
	}
	return a, err
}

// send does it, over the connection that is there or a new one.
func (d *distant) send(ctx context.Context, within time.Duration, q site.Ask) (site.Answer, error) {
	ctx, stop := context.WithTimeout(ctx, within)
	defer stop()
	var a site.Answer
	if d.conn == nil {
		conn, err := openSite(ctx, d.to)
		if err != nil {
			return a, &failure{codeAway, err}
		}
		d.conn, d.r = conn, bufio.NewReader(io.LimitReader(conn, 64<<20))
	}
	type line struct {
		text []byte
		err  error
	}
	got := make(chan line, 1)
	conn, r := d.conn, d.r
	go func() {
		b, err := json.Marshal(q)
		if err == nil {
			_, err = conn.Write(append(b, '\n'))
		}
		if err != nil {
			got <- line{nil, err}
			return
		}
		b, err = r.ReadBytes('\n')
		got <- line{b, err}
	}()
	select {
	case <-ctx.Done():
		d.close()
		if ctx.Err() == context.DeadlineExceeded {
			return a, &failure{codeAway, errors.New("the machine of the controller does not answer")}
		}
		return a, ctx.Err()
	case l := <-got:
		if len(l.text) > mostSiteLine || json.Unmarshal(l.text, &a) != nil || a.There == 0 {
			return a, d.stranger()
		}
		d.met = true
		if a.There > site.Format {
			return a, &failure{codeAway, errors.New("the dmc on the controller is newer than this one. Update dmc here")}
		}
	}
	if !a.OK {
		return a, &failure{codeAway, &said{a.Why, a.Back}}
	}
	return a, nil
}

// stranger says who has answered in place of dmc agent there.
func (d *distant) stranger() error {
	conn := d.conn
	d.conn = nil
	code, text := link.Exit(conn.Close())
	switch {
	case code == 255:
		return &failure{255, fmt.Errorf("ssh does not get to the controller: %s", text)}
	case code == 127:
		return &failure{127, fmt.Errorf("there is no dmc on the controller where client.toml says (%s): %s", d.to.Program, text)}
	case d.met:
		why := "the connection to the controller was cut"
		if text != "" {
			why += ": " + text
		}
		return &failure{codeAway, errors.New(why)}
	}
	why := "the controller did not start the part of dmc that adds machines. Either the dmc over there is older than this one, or the key of this computer is one for CI or for an agent, which may not do this"
	if text != "" {
		why += ". It said: " + text
	}
	return &failure{codeAway, errors.New(why)}
}

func (d *distant) close() {
	if d.conn != nil {
		d.conn.Close()
		d.conn = nil
	}
}

// machineOf finds a machine in an answer of the controller.
func machineOf(a *view.Answer, name string) *view.Machine {
	for i := range a.Machines {
		if a.Machines[i].Name == name {
			return &a.Machines[i]
		}
	}
	return nil
}
