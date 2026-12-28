package host

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/far"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// Step is one thing that was looked at. Text is fit for a terminal.
type Step struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Text  string `json:"text"`
}

// What the commands say, and the page that connects a computer does not: it has less room.
const (
	notUsedUp = "; checking does not use it up"
	diskFree  = " GiB of disk free "
)

// Short is the text for that page.
func (s Step) Short() string {
	return strings.Replace(strings.TrimSuffix(s.Text, notUsedUp), diskFree, " GiB free ", 1)
}

// The states of a step.
const (
	StepOK   = "ok"
	StepFail = "fail" // the computer cannot join like this
	StepNone = "none" // not looked at, or not there and not needed
)

const notChecked = "not checked"

// portMost is how long a port may take to answer.
const portMost = 5 * time.Second

// mostSkew is how far the clocks may be apart without a word.
const mostSkew = time.Minute

// Joining is what a computer needs to join.
type Joining struct {
	Files Files
	Home  string
	Place func() (free func(), err error) // see [Place]
	Times Times
	Code  pin.Join
	Key   pin.Key // of this computer
	Conf  *conf.OwnAgent
	Typed string // what somebody types here for dmc-agent; empty: its name
}

func (j Joining) way() far.Way {
	return far.Way{Machine: j.Conf.Machine, Address: j.Code.Address, Doors: []pin.Fingerprint{j.Code.Door}, Key: j.Key, Times: j.Times.Door}
}

// Port looks at the address of a door and at its port. open says whether anything answers there.
func Port(ctx context.Context, address string) (steps []Step, open bool) {
	name, port, err := net.SplitHostPort(address)
	if err != nil {
		return []Step{{"Address", StepFail, err.Error()}}, false
	}
	found := name
	if net.ParseIP(name) == nil {
		soon, stop := context.WithTimeout(ctx, portMost)
		all, err := net.DefaultResolver.LookupHost(soon, name)
		stop()
		if err != nil {
			return []Step{{"Address", StepFail, view.Clean(fmt.Sprintf("no computer was found with the name %s", name), mostText)}, {"Port", StepNone, notChecked}}, false
		}
		found = fmt.Sprintf("%s is %s", name, strings.Join(all, ", "))
	}
	steps = append(steps, Step{"Address", StepOK, view.Clean(found, mostText)})
	took, err := far.Reach(ctx, address, portMost)
	if err != nil {
		text := strings.TrimPrefix(strings.TrimPrefix(err.Error(), "cannot connect to "), address)
		return append(steps, Step{"Port", StepFail, view.Clean(port+text, mostText)}), false
	}
	return append(steps, Step{"Port", StepOK, fmt.Sprintf("%s answers in %s", port, millis(took))}), true
}

// millis writes a time between two computers.
func millis(d time.Duration) string {
	if d < time.Millisecond {
		return "less than 1 ms"
	}
	return fmt.Sprintf("%d ms", d.Milliseconds())
}

// Check looks whether this computer could join with the code, and changes nothing. machine is the name that it would have; it is empty
// when something is wrong. The computer itself is looked at whatever the network says.
func (j Joining) Check(ctx context.Context) (steps []Step, machine string) {
	here := make(chan []Step, 1)
	go func() { here <- j.computer(ctx) }()

	steps, open := Port(ctx, j.Code.Address)
	who, runs, code := Step{"Identity", StepNone, notChecked}, Step{"Controller", StepNone, notChecked}, Step{"Invite code", StepNone, notChecked}
	if open {
		a, err := j.way().Check(ctx, j.Code.Secret)
		var t *far.Trouble
		switch {
		case err == nil:
			machine = a.Machine
			who = Step{"Identity", StepOK, "the controller of this code, door " + a.Version}
			runs = controller(a, time.Now())
			code = Step{"Invite code", StepOK, fmt.Sprintf("for %s, %s left"+notUsedUp, a.Machine, view.Ago(time.Duration(a.LeftS)*time.Second))}
		case errors.As(err, &t) && t.Stage == far.AtAnswer: // the door has proven who it is, and says no
			who = Step{"Identity", StepOK, "the controller of this code"}
			code = Step{"Invite code", StepFail, err.Error()}
		default:
			who = Step{"Identity", StepFail, err.Error()}
		}
	}
	steps = append(append(steps, who, runs, code), <-here...)
	for i := range steps {
		steps[i].Text = view.Clean(steps[i].Text, mostText)
		if steps[i].State == StepFail {
			machine = ""
		}
	}
	return steps, machine
}

func controller(a wire.DoorCheck, now time.Time) Step {
	if !a.Controller {
		return Step{"Controller", StepFail, "it does not run, only its door does. Start it, and check again"}
	}
	text := "runs"
	if skew := now.Sub(a.Now); skew > mostSkew {
		text += fmt.Sprintf(". The clock of this computer is %s ahead of the one there", view.Ago(skew))
	} else if -skew > mostSkew {
		text += fmt.Sprintf(". The clock of this computer is %s behind the one there", view.Ago(-skew))
	}
	return Step{"Controller", StepOK, text}
}

// place looks whether an agent has a place here, or our own one has it already. Windows may not show the status at the moment in which it
// is written, so another agent is there only when that is so more than once.
func (j Joining) place() (err error) {
	for n := range placeLooks {
		if n > 0 {
			time.Sleep(placePause)
		}
		if s, _, err := ReadStatus(j.Files.Status); err == nil && s.State != New {
			return nil
		}
		var free func()
		if free, err = j.Place(); err == nil {
			free()
			return nil
		}
	}
	return err
}

const (
	placeLooks = 3
	placePause = 50 * time.Millisecond
)

// lookPause is between the two rounds that a reader needs.
const lookPause = 4 * time.Second

// computer looks whether an agent can work here, and measures.
func (j Joining) computer(ctx context.Context) []Step {
	jobs := make(chan Step, 1)
	go func() { jobs <- j.jobs(ctx) }()
	fail := func(err error) []Step { return []Step{{"This computer", StepFail, err.Error()}, <-jobs} }
	if err := j.place(); err != nil {
		return fail(err)
	}
	var seen []read.Seen
	r, err := read.Here(options(func() conf.Agent { return j.Conf.Reads(j.Home) }, func(list []read.Seen) { seen = list }, nil))
	if err != nil {
		return fail(err)
	}
	defer r.Close()
	round, err := r.Read(ctx, false)
	if errors.Is(err, read.ErrFirst) {
		select {
		case <-time.After(lookPause):
		case <-ctx.Done():
		}
		round, err = r.Read(ctx, false)
	}
	space, gone := room(seen, j.Home, j.Conf.Drives != nil)
	if err != nil {
		return fail(fmt.Errorf("it cannot be measured: %w%s", err, gone))
	}
	text := fmt.Sprintf("%d threads, %.0f GiB of RAM, %s%s", round.Total.CPU/1000, gib(round.Total.Mem), space, gone)
	if runtime.GOOS == "linux" {
		if round.NoDocker != nil {
			text += ". Docker does not answer"
		} else {
			text += ". Docker answers"
		}
	}
	return []Step{{"This computer", StepOK, text}, <-jobs}
}

// jobs looks at the ssh server for jobs. One that is silent keeps no computer from joining: it is measured all the same.
func (j Joining) jobs(ctx context.Context) Step {
	port := sshPort(j.Conf)
	if port == 0 {
		return Step{"Jobs", StepNone, "none, only measured"}
	}
	at := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if err := greets(ctx, port); err != nil {
		return Step{"Jobs", StepNone, "none now: the SSH server on " + at + " does not answer: " + err.Error()}
	}
	return Step{"Jobs", StepOK, "SSH server answers on " + at}
}

// room says how much is free on each drive for jobs, and which of them are not there. listed: agent.toml names them.
func room(seen []read.Seen, home string, listed bool) (free, gone string) {
	var parts []string
	for _, d := range seen {
		where := "on " + d.Name
		if drive := filepath.VolumeName(home); !listed && drive != "" {
			where = "on " + drive
		} else if !listed {
			where = "in " + home
		}
		if d.Gone != "" {
			gone += fmt.Sprintf(". The drive %s is not there: %s", d.Name, strings.TrimSuffix(d.Gone, "."))
		} else if len(parts) == 0 {
			parts = append(parts, fmt.Sprintf("%.0f"+diskFree+"%s", gib(d.Free), where))
		} else {
			parts = append(parts, fmt.Sprintf("%.0f GiB %s", gib(d.Free), where))
		}
	}
	return strings.Join(parts, ", "), gone
}

func gib(bytes int64) float64 { return float64(bytes) / (1 << 30) }

// ErrNotYet is in the error of [Joining.Connect] when the computer has joined, and its agent does not report yet.
var ErrNotYet = errors.New("this computer has joined")

// connectMost is how long the agent may take to connect, and connectLook how often somebody looks at what it says.
const (
	connectMost = time.Minute
	connectLook = 200 * time.Millisecond
)

// Connect uses the code up, writes agent.toml, and waits until the agent at work on this computer has seen that and the controller has
// used its first report. It returns when that was.
func (j Joining) Connect(ctx context.Context) (machine string, since time.Time, err error) {
	account, err := account()
	if err != nil {
		return "", since, err
	}
	machine, began, same, err := j.join(ctx, account)
	if err != nil {
		return machine, since, err
	}
	why := ""
	for time.Since(began) < connectMost && ctx.Err() == nil {
		s, _, err := ReadStatus(j.Files.Status)
		switch {
		case errors.Is(err, ErrNotRunning):
			if why == "" { // it did not run before either
				return machine, since, fmt.Errorf("%w as %s, but its agent does not run. Start it: %s run", ErrNotYet, machine, cmp.Or(j.Typed, "dmc-agent"))
			}
		case err != nil: // Windows: it is written just now
		case s.State == Up && s.Machine == machine && (!s.Since.Before(began) || same && s.At.After(began)):
			return machine, s.Since, nil
		case s.State == Lost && s.Machine == machine && s.Why != "":
			why = s.Why
		case why == "":
			why = "the agent has not seen the new agent.toml yet"
		}
		select {
		case <-time.After(connectLook):
		case <-ctx.Done():
		}
	}
	return machine, since, fmt.Errorf("%w as %s, but is not connected yet: %s. The agent goes on trying: see %s status", ErrNotYet, machine, why, cmp.Or(j.Typed, "dmc-agent"))
}

// join uses the code up and writes agent.toml. The lock and the file come first: a code that is used up has to be written down. Conf is from
// before the questions to the person, so the file is read again, and what another command has put there meanwhile stays. began is when the
// code was used up. same: the file has said the same way already.
func (j Joining) join(ctx context.Context, account string) (machine string, began time.Time, same bool, err error) {
	unlock, err := conf.LockOwnAgent(ctx, j.Files.Config)
	if err != nil {
		return "", began, false, fmt.Errorf("%w. Nothing was changed, and the code is still good", err)
	}
	defer unlock()
	c, err := conf.LoadOwnAgent(j.Files.Config)
	if err != nil {
		return "", began, false, fmt.Errorf("%w. Nothing was changed, and the code is still good", err)
	}
	machine, err = j.way().Join(ctx, j.Code.Secret, account)
	if err != nil {
		return "", began, false, err
	}
	began = time.Now()
	// The agent keeps a connection over a file that says the same way: then it may be up since before.
	same = c.Machine == machine && c.Address == j.Code.Address && len(c.Door) == 1 && c.Door[0] == j.Code.Door
	c.Machine, c.Address, c.Door, c.Joined = machine, j.Code.Address, []pin.Fingerprint{j.Code.Door}, j.Code.Secret.Hash()
	if err := c.Save(j.Files.Config); err != nil {
		return machine, began, false, fmt.Errorf("this computer has joined as %s and the code is used up, but that cannot be written down: %w. Put that right, and ask for a new code", machine, err)
	}
	return machine, began, same, nil
}

// account is the one that jobs will log in to: that of this user. Windows says it with the computer before it, which ssh there does not need.
func account() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", fmt.Errorf("cannot tell the name of this account: %w", err)
	}
	if host, name, ok := strings.Cut(u.Username, `\`); ok && !inDomain(host) {
		return name, nil
	}
	return u.Username, nil
}
