package agentcli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// lookMost is how long a door may take to say who it is.
const lookMost = 5 * time.Second

// check is dmc-agent check: is there a door at this address, and which one.
func check(p *program, args []string) int {
	words, ok := p.words(flag.NewFlagSet("check", flag.ContinueOnError), args, 1)
	if !ok {
		return codeWrong
	}
	address := words[0]
	if !pin.ValidAddress(address) {
		if strings.Contains(address, "dmc-join-") { // it is not repeated: it is a secret
			return p.fail(codeWrong, "check takes an address, such as 192.0.2.10:7443. For a code there is dmc-agent connect")
		}
		return p.fail(codeWrong, "%q is not the address of a door. Write it as 192.0.2.10:7443, [2001:db8::10]:7443 or name:7443", address)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	p.say("Without an invite code: is the port open, and does a dmc door answer there?")
	steps, open := host.Port(ctx, address)
	door := host.Step{Name: "Door", State: host.StepNone, Text: "not checked"}
	if open {
		if f, err := far.Look(ctx, address, lookMost); err != nil {
			door.State, door.Text = host.StepFail, err.Error()
		} else {
			door.State, door.Text = host.StepOK, "a dmc door, with the key "+f.String()
		}
	}
	p.steps(append(steps, door))
	if door.State == host.StepOK {
		return codeOK
	}
	p.hint(steps, address)
	return codeAway
}

// steps prints what was looked at.
func (p *program) steps(steps []host.Step) {
	for _, s := range steps {
		state := s.State
		if state == host.StepNone {
			state = "--"
		}
		p.say("  %-5s %-14s %s", state, s.Name, s.Text)
	}
}

// hint says what to look at when nothing answers at a port.
func (p *program) hint(steps []host.Step, address string) {
	if text := advice(steps, address); text != "" {
		p.say("%s", text)
	}
}

func advice(steps []host.Step, address string) string {
	for _, s := range steps {
		if s.Name == "Port" && s.State == host.StepFail {
			return fmt.Sprintf("Does dmc-door run on the controller, and does the firewall there let this network in on port %s?", address[strings.LastIndex(address, ":")+1:])
		}
	}
	return ""
}

// status is dmc-agent status. It reads what the agent at work has written, and asks nobody.
func status(p *program, args []string) int {
	f := flag.NewFlagSet("status", flag.ContinueOnError)
	raw := f.Bool("json", false, "")
	if _, ok := p.words(f, args, 0); !ok {
		return codeWrong
	}
	files, _, err := places()
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	s, b, err := host.ReadStatus(files.Status)
	switch {
	case errors.Is(err, host.ErrNotRunning):
		c, wrong := conf.WatchOwnAgent(files.Config)
		pause := waits(files, time.Now())
		switch {
		case wrong != nil:
			return p.fail(codeAway, "the agent does not run, and its file is wrong: %v%s", wrong, pause)
		case !c.HasJoined():
			return p.fail(codeAway, "this computer is not connected to a controller, and the agent does not run%s", pause)
		}
		return p.fail(codeAway, "the agent does not run. This computer is %s, and is not measured now%s", c.Machine, pause)
	case err != nil:
		return p.fail(codeAway, "%v", err)
	case *raw:
		fmt.Fprintf(p.out, "%s\n", view.Escape([]byte(strings.TrimSpace(string(b)))))
		return codeOK
	}
	now := time.Now()
	switch {
	case s.State == host.New && s.Wrong != "":
		p.say("This computer cannot connect, because its file is wrong. Correct it: %s", s.Wrong)
	case s.State == host.New:
		p.say("This computer is not connected to a controller, and sends nothing. To connect it: dmc-agent connect")
	case s.State == host.Up:
		text := fmt.Sprintf("%s is connected to %s%s. %s.", s.Machine, s.Address, ping(s.Ping), jobs(s.Jobs))
		if c, err := conf.WatchOwnAgent(files.Config); err == nil && c.SSHPort == nil {
			text += " It is only measured."
		}
		p.say("%s", text)
		if s.Why != "" {
			p.say("The controller did not use the last report: %s", s.Why)
		}
	default:
		text := fmt.Sprintf("%s is not connected to %s, for %s now", s.Machine, s.Address, view.Ago(now.Sub(s.Since)))
		if s.Why != "" {
			text += ": " + strings.TrimSuffix(s.Why, ".")
		}
		text += ". The agent goes on trying."
		if len(s.Jobs) > 0 { // these go on, and end by themselves, without the controller too
			text += " " + jobs(s.Jobs) + "."
		}
		p.say("%s", text)
	}
	p.speed(s.Speed, now)
	p.paused(s, now)
	p.untested(s)
	p.offered(s, now)
	p.renewing(s, now)
	if s.Carried > 0 {
		p.say("SSH connections through this agent: %d. They end when it does.", s.Carried)
	}
	p.drives(s.Drives)
	if len(s.Skipped) > 0 {
		p.say("Not used in %s: %s", files.Config, strings.Join(s.Skipped, "; "))
	}
	if s.Wrong != "" && s.State != host.New {
		p.say("The file is wrong, and the one before counts: %s", s.Wrong)
	}
	return codeOK
}

// speed says how fast bytes get to the controller and back.
func (p *program) speed(last *view.Speed, now time.Time) {
	if last == nil {
		return
	}
	s := last.Aged(now)
	why := strings.TrimSuffix(view.Clean(s.Why, 200), ".")
	switch {
	case !s.Known() && why == "":
		p.say("The speed to the controller is not known.")
	case !s.Known():
		p.say("The speed to the controller is not known: %s.", why)
	default:
		s.Why = "" // here is room for all of it
		text := fmt.Sprintf("To the controller %s, measured %s.", s.Rate(), s.Measured(now))
		if why != "" {
			text += " The last try failed: " + why + "."
		}
		p.say("%s", text)
	}
}

// untested says that the controller sends no job yet, and what ends that. What it said before the connection was lost may be old.
func (p *program) untested(s *host.Status) {
	if s.State == host.Up && slices.ContainsFunc(s.Here, func(h wire.Here) bool { return h.Machine == s.Machine && h.Closed == "untested" }) {
		p.say("No new job comes yet: %s is not tested. On the computer from which you manage your machines this tests it and opens it: dmc agent add %s", s.Machine, s.Machine)
	}
}

// drives prints those for jobs.
func (p *program) drives(list []host.Drive) {
	for i, d := range list {
		text := "not there: " + cmp.Or(d.Why, d.Folder)
		if !d.Gone && d.Free != nil {
			text = fmt.Sprintf("%d of %d GiB free", *d.Free>>30, d.Size>>30)
		}
		if i == 0 {
			p.say("Drives for jobs, the preferred ones first:")
		}
		p.say("  %-16s %-16s %s", d.Name, view.DriveKind(d.Kind), text)
	}
}

func ping(us int64) string {
	switch {
	case us == 0:
		return ""
	case us < 1000:
		return ", less than 1 ms"
	}
	return fmt.Sprintf(", %d ms", us/1000)
}

func jobs(list []host.Job) string {
	if len(list) == 0 {
		return "No job runs here"
	}
	var names []string
	for _, j := range list {
		names = append(names, named(j.ID, j.Project, view.Job{Cut: j.Cut, Suspends: j.Suspends, Suspended: j.Suspended, Ends: j.Ends}))
	}
	return "Jobs here: " + strings.Join(names, ", ")
}

// named is a job with how it stands, when nobody is connected to it.
func named(id, project string, stands view.Job) string {
	name := id + " of " + project
	if apart := stands.Apart(time.Now(), time.Local); apart != "" {
		name += " (" + apart + ")"
	}
	return name
}
