package agentcli

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/page"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// pageFlag stands behind connect when the page has started it. Nobody types it. The steps then come as a line of JSON, and no question is
// written; the answer is waited for all the same.
const pageFlag = "page"

// looked is that line.
type looked struct {
	Steps   []host.Step `json:"steps"`
	Machine string      `json:"machine"` // the name that it would have; empty: it cannot join
}

const joinedAlready = "This computer has joined with this code already, as %s. See %s status."

// Page gives the page that the menu of the icon opens to a program that has no icon. close ends it.
func Page(s Setup, stderr io.Writer) (show func() error, close func(), err error) {
	p := &program{Setup: s, out: io.Discard, errs: stderr}
	files, home, err := places()
	if err != nil {
		return nil, nil, err
	}
	w := p.page(files, home)
	return w.Show, w.Close, nil
}

func (p *program) page(files host.Files, home string) *page.Page {
	c := &connector{p, files, home}
	return page.New(page.Options{Open: p.Browser, Now: c.now, Look: c.look, Check: c.check, Connect: c.connect})
}

// connector does for the page what the commands check and connect do.
type connector struct {
	*program
	files host.Files
	home  string
}

func (c *connector) now() page.Now {
	n := page.Now{Command: c.typed(c.home) + " connect"}
	if own, err := conf.WatchOwnAgent(c.files.Config); err == nil && own.HasJoined() {
		n.Machine, n.Address = own.Machine, own.Address
	}
	return n
}

// typed is what somebody has to type here for dmc-agent: its whole path, where the name alone does not find it.
func (p *program) typed(home string) string {
	self := ""
	if len(p.Self) > 0 {
		self = p.Self[0]
	}
	return strings.TrimSuffix(thisSystem(home, self).command(""), " drive")
}

// look goes as far as the port: whose door it is, only a code can tell.
func (c *connector) look(ctx context.Context, address string) page.Answer {
	steps, _ := host.Port(ctx, address)
	a := page.Answer{Steps: steps}
	if text := advice(steps, address); text != "" {
		a.Notes = append(a.Notes, page.Note{Kind: page.Advice, Text: text})
	}
	return a
}

// check looks with a key that is only in memory: a computer that does not join afterwards has got nothing.
func (c *connector) check(ctx context.Context, code pin.Join) page.Answer {
	own, err := conf.LoadOwnAgent(c.files.Config)
	if err != nil {
		return failed("%v. Nothing was changed", err)
	}
	if own.HasJoined() && own.Joined == code.Secret.Hash() {
		return failed(joinedAlready, own.Machine, c.typed(c.home))
	}
	key, err := pin.NewKey()
	if err != nil {
		return failed("%v", err)
	}
	steps, machine := host.Joining{Files: c.files, Home: c.home, Place: c.Place, Times: c.Times, Code: code, Key: key, Conf: own}.Check(ctx)
	return page.Answer{Steps: steps, Machine: machine, Notes: c.notes(own, steps, machine, code.Address)}
}

func failed(format string, args ...any) page.Answer {
	return page.Answer{Error: view.Clean(fmt.Sprintf(format, args...), 1000)}
}

// notes are what the page says below the steps.
func (c *connector) notes(own *conf.OwnAgent, steps []host.Step, machine, address string) (list []page.Note) {
	if machine != "" && own.SSHPort == nil {
		list = append(list, page.Note{Text: "This computer will be measured. For jobs, type ", Code: "dmc agent add " + view.Clean(machine, 200), After: " on your PC and paste its line into a terminal here."})
	}
	if own.SSHPort != nil || len(own.Drives) > 0 {
		list = append(list,
			page.Note{Kind: page.Set, Text: "Drives for jobs: " + c.driveNames(own)},
			page.Note{Text: "To change them, type in a terminal here: ", Code: thisSystem(c.home, c.Self[0]).command("")})
	}
	if text := advice(steps, address); text != "" {
		list = append(list, page.Note{Kind: page.Advice, Text: text})
	}
	return list
}

// driveNames are the drives for jobs in their order. The kind that nobody has written down is known when the agent at work has found it out.
func (c *connector) driveNames(own *conf.OwnAgent) string {
	kinds := map[string]string{}
	if s, _, err := host.ReadStatus(c.files.Status); err == nil {
		for _, d := range s.Drives {
			kinds[d.Name] = d.Kind
		}
	}
	var names []string
	for _, d := range own.Reads(c.home).Drives {
		name := d.Name
		if onWindows && len(name) == 1 {
			name = strings.ToUpper(name) // the letter of a drive
		}
		if kind := cmp.Or(d.Kind, kinds[d.Name]); kind != "" {
			name += " (" + view.DriveKind(kind) + ")"
		}
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}

// joinMost is more than connect ever needs, from the lock to the minute in which the agent has to report. Only a test changes it.
var joinMost = 150 * time.Second

const stillGood = "Nothing was changed, and the code is still good."

// connect runs dmc-agent connect as a program of its own: it goes on when the icon ends, and there is no second way to join. The code goes
// over its stdin. It checks anew and then waits for a yes, which begin gives.
func (c *connector) connect(ctx context.Context, code pin.Join, machine string, begin func() bool) page.Answer {
	x := exec.Command(c.Self[0], append(c.Self[1:len(c.Self):len(c.Self)], "connect", "--"+pageFlag)...)
	apart(x)
	var errs bytes.Buffer
	x.Stderr = &errs
	in, err := x.StdinPipe()
	if err != nil {
		return failed("%v", err)
	}
	defer in.Close() // without a yes before, it changes nothing
	out, err := x.StdoutPipe()
	if err != nil {
		return failed("%v", err)
	}
	if err := x.Start(); err != nil {
		return failed("cannot start dmc-agent connect: %v", err)
	}
	sees, ended := make(chan looked, 1), make(chan error, 1)
	last := "" // of what it says; for others only after its end
	go func() {
		seen := false
		for r := bufio.NewReader(out); ; {
			line, err := r.ReadString('\n')
			var l looked
			if !seen && strings.HasPrefix(line, "{") && json.Unmarshal([]byte(line), &l) == nil {
				seen = true
				sees <- l
			} else if text := strings.TrimSpace(line); text != "" {
				last = text
			}
			if err != nil {
				break
			}
		}
		close(sees)
		ended <- x.Wait()
	}()
	io.WriteString(in, code.Code()+"\n")

	late := time.NewTimer(joinMost)
	defer late.Stop()
	select {
	case l, ok := <-sees:
		switch {
		case !ok: // it had nothing to look at
			return c.came(<-ended, last, errs.String(), code)
		case l.Machine == "":
			a := page.Answer{Error: "This computer cannot connect like this any more. Nothing was changed.", Steps: l.Steps}
			if text := advice(l.Steps, code.Address); text != "" {
				a.Notes = append(a.Notes, page.Note{Kind: page.Advice, Text: text})
			}
			return a
		case l.Machine != machine:
			return failed("the code is for %s now, and not for %s any more. %s", l.Machine, machine, stillGood)
		case !begin():
			return failed(stillGood)
		}
		io.WriteString(in, "y\n")
	case <-ctx.Done():
		return failed(stillGood)
	case <-late.C:
		return failed("dmc-agent connect does not come to an end. %s", stillGood)
	}
	select {
	case err := <-ended:
		return c.came(err, last, errs.String(), code)
	case <-late.C:
		return failed("This takes longer than it should. The command goes on: see %s status", c.typed(c.home))
	}
}

// came is what has become of it. A computer that has joined is done with this page, also when its agent does not report yet: the code is
// used up.
func (c *connector) came(err error, last, errs string, code pin.Join) page.Answer {
	if err == nil {
		return page.Answer{Done: view.Clean(last, 1000)}
	}
	text := strings.TrimPrefix(strings.TrimSpace(errs), "dmc-agent: ")
	if x := (*exec.ExitError)(nil); text == "" || !errors.As(err, &x) {
		text = "dmc-agent connect has ended: " + err.Error()
	}
	a := failed("%s", text)
	if own, err := conf.WatchOwnAgent(c.files.Config); err == nil && own.Joined == code.Secret.Hash() {
		a.Done, a.Error = a.Error, ""
	}
	return a
}
