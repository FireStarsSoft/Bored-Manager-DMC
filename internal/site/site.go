// Package site is the part of dmc agent add that works on the machine of the controller: it writes the file of a machine, restarts the
// controller, puts everything back when that does not work, and speaks with the door.
//
// dmc on the PC of the owner starts it there over ssh, with fixed words. What a person has typed comes over stdin, as an [Ask] on a line
// of its own; each gets one line back, an [Answer]. A key with a forced command never gets here, only to the gateway.
package site

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// Format is the number of this language. A new field, or something more to want, does not change it.
const Format = 1

// Ask is one line of the PC.
type Ask struct {
	Want    string     `json:"want"`
	Machine string     `json:"machine,omitempty"` // its name, or for look also its ID
	Kind    string     `json:"kind,omitempty"`    // file, invite: linux or windows
	Plan    *conf.Plan `json:"plan,omitempty"`    // put
	New     bool       `json:"new,omitempty"`     // put, unpin: the machine must not be configured yet; put without it: it must be
	Tested  bool       `json:"tested,omitempty"`  // open: a job has reached the machine. Without it only one opens that was well before its line
	Typed   bool       `json:"typed,omitempty"`   // open: jobs run there only when they are typed there, so nothing can be tested. It counts when no runner has an ssh
	Told    bool       `json:"told,omitempty"`    // open, where nothing is tested: a person has been told of the computer that has joined then, see Known.Joined, and takes it for the machine
	Since   time.Time  `json:"since,omitzero"`    // open: when the computer had joined that was tested, or without a test the one that has connected; zero: it comes over ssh
	Ways    []string   `json:"ways,omitempty"`    // open: those of Known that were tested
}

// What the PC may want.
const (
	Look   = "look"   // what the files say of a machine. Changes nothing
	Agree  = "agree"  // the same when the running controller has it as the files do, with Ways and Well. Otherwise the machine is closed, and Why says how they differ
	File   = "file"   // which program the door gives to a new machine of this kind, and where. Changes nothing
	Who    = "who"    // what a machine does at the door
	SSHD   = "sshd"   // whether the ssh server for jobs answers there, behind the agent
	Put    = "put"    // write the file of a machine, or give one that is only measured its runners; the controller restarts. With a runner the machine is untested, and closed
	Docker = "docker" // give the runner of a machine the label docker; the controller restarts
	Remove = "remove" // take the file away; the controller restarts
	Invite = "invite" // close the machine for jobs, and then make a join code for it
	Open   = "open"   // make the join code of the machine useless, and open it when it is still the one that was tested, or gets its jobs only typed there and is still the one that has connected. One that takes no jobs keeps its mark when somebody has joined, and nobody was told
	Unpin  = "unpin"  // close the machine, forget its key, and cut all its connections
)

// Answer is one line back.
type Answer struct {
	There   int           `json:"there"` // Format. It tells this line from what a gateway or a login script says
	OK      bool          `json:"ok"`
	Why     string        `json:"why,omitempty"`  // without OK, a sentence for people. Not fit for a terminal, see view.Clean
	Back    bool          `json:"back,omitempty"` // without OK: it is as before the question, the files and the controller
	Look    *Known        `json:"look,omitempty"`
	Door    *door.Machine `json:"door,omitempty"`    // who, invite, open: absent when it has not joined
	Address string        `json:"address,omitempty"` // file, invite: of the door
	Hash    string        `json:"hash,omitempty"`    // file, invite: the SHA-256 of the program, 64 digits
	Code    string        `json:"code,omitempty"`    // secret
	LeftS   int64         `json:"left_s,omitempty"`
	Line    time.Time     `json:"line,omitzero"` // invite: names this code; who: names the newest one, which a computer that has just joined has used. An older half says neither
}

// Known is what the files and the door of the controller say of a machine. The running controller can have it in another way, see Agree.
type Known struct {
	Machine string        `json:"machine"` // its name
	There   bool          `json:"there"`   // it is configured
	Kind    string        `json:"kind,omitempty"`
	ID      string        `json:"id,omitempty"`
	File    string        `json:"file,omitempty"`   // machines.toml, or one such as machines.d/win-2.toml
	Inside  string        `json:"inside,omitempty"` // the machine around it
	Here    bool          `json:"here,omitempty"`   // the controller runs on it and reads it
	Tree    []string      `json:"tree,omitempty"`   // it, and those inside it
	Runners []Runner      `json:"runners,omitempty"`
	Next    [2]string     `json:"next"` // IDs that are free
	Door    *door.Machine `json:"door,omitempty"`
	Marked  bool          `json:"marked,omitempty"`  // dmc agent add has not come to its end, and the machine takes no job until then. Also without There
	Opened  bool          `json:"opened,omitempty"`  // but it had a runner before that, so there can be jobs on it
	Well    bool          `json:"well,omitempty"`    // agree: it was open before that, and nobody has joined or changed its runners since: open works without a test
	Joined  bool          `json:"joined,omitempty"`  // agree: the computer in Door is not accepted yet: it has joined since the machine got its mark, or nobody knows that it has not
	Typed   bool          `json:"typed,omitempty"`   // agree: it has runners, and none with an ssh. Open works with Typed then; an older half does not say it, and would never open the machine again
	Ways    []string      `json:"ways,omitempty"`    // agree: its runners, and where their ssh leads. Only to compare, see the function of this name
	ByHand  string        `json:"by_hand,omitempty"` // why dmc agent remove cannot take it out, and how somebody does it; empty: it can
}

// Runner is the one through which the machine gets jobs and is tested: one to which an ssh leads comes first, and then its own before one of a machine
// inside it. nil: it is only measured. Both halves have to see that alike, or one closes a machine that the other one never tests.
func (k *Known) Runner() (first *Runner) {
	rank := func(r *Runner) (n int) {
		if Goes(r.SSH) {
			n = 2
		}
		if r.Machine == k.Machine {
			n++
		}
		return n
	}
	for i := range k.Runners {
		if r := &k.Runners[i]; first == nil || rank(r) > rank(first) {
			first = r
		}
	}
	return first
}

// Afar is the function of this name, for the files.
func (k *Known) Afar() bool {
	return slices.ContainsFunc(k.Runners, func(r Runner) bool { return Goes(r.SSH) })
}

// Runner is one on the machine or on those inside it.
type Runner struct {
	Name    string   `json:"name"`
	Machine string   `json:"machine"`
	Labels  []string `json:"labels"`
	SSH     string   `json:"ssh,omitempty"`
	File    string   `json:"file"`
}

// Site is where everything is. A test has a folder of its own, and a service that is none.
type Site struct {
	Config  string        // machines.toml
	Door    string        // door.toml
	Agents  string        // the folder with the programs that the door gives away
	Socket  string        // the one of the door for its owner
	Service Service       // of the controller
	Back    time.Duration // the controller has to answer again within this time after a restart
}

// Service is that of the controller.
type Service interface {
	// Runs says nothing when Restart would restart the controller that works now.
	Runs(ctx context.Context) error
	Restart(ctx context.Context) error
	// Look asks the controller for its machines, and for the jobs with a seat. It gives up soon.
	Look(ctx context.Context) (*view.Answer, error)
	// Pause pauses a machine for this time, or without an end when it is zero. It is only for a pause of the owner that a restart has lost.
	Pause(ctx context.Context, machine string, left time.Duration) error
}

// Here returns the usual places of this user.
func Here(version string) (*Site, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	socket, err := link.SocketPath()
	if err != nil {
		return nil, err
	}
	return &Site{
		Config: filepath.Join(config, "dmc", "machines.toml"), Door: filepath.Join(config, "dmc", "door.toml"),
		Agents: filepath.Join(home, ".local", "share", "dmc-door", door.AgentsFolder), Socket: filepath.Join(filepath.Dir(socket), door.SocketName),
		Service: unit{version}, Back: 20 * time.Second,
	}, nil
}

// mostLine is far above what an Ask needs.
const mostLine = 64 << 10

// Serve answers one line after the other, until there is none. What was begun is always brought to its end: when ssh is cut in the middle,
// the files and the controller still fit together.
func (s *Site) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	r := bufio.NewReaderSize(in, mostLine)
	w := json.NewEncoder(out)
	for {
		line, err := r.ReadSlice('\n')
		if errors.Is(err, io.EOF) && len(line) == 0 {
			return nil
		}
		if err != nil {
			return fmt.Errorf("a line that cannot be read: %w", err)
		}
		var ask Ask
		if json.Unmarshal(line, &ask) != nil {
			return errors.New("this is only for dmc agent add on another computer, which starts it over ssh")
		}
		if err := w.Encode(s.Answer(ctx, ask)); err != nil {
			return err
		}
	}
}

// Answer does what is wanted.
func (s *Site) Answer(ctx context.Context, ask Ask) Answer {
	a := Answer{There: Format}
	if err := s.do(ctx, ask, &a); err != nil {
		var u *unsure
		return Answer{There: Format, Why: err.Error(), Back: !errors.As(err, &u)}
	}
	a.OK = true
	return a
}

func (s *Site) do(ctx context.Context, ask Ask, a *Answer) (err error) {
	if ask.Machine == "" && ask.Want != File {
		return errors.New("the name of the machine is missing")
	}
	switch ask.Want {
	case Look:
		a.Look, err = s.look(ctx, ask.Machine, nil)
	case Agree:
		err = s.alone(func() error {
			_, v, err := s.agree(ctx, ask.Machine)
			if err == nil {
				a.Look, err = s.look(ctx, ask.Machine, v)
			}
			return err
		})
	case File:
		a.Address, a.Hash, err = s.file(ask.Kind)
	case Who:
		a.Door, err = s.who(ctx, ask.Machine)
		if n := s.marked(ask.Machine); n != nil { // after the door: the mark has the code before somebody can use it
			a.Line = n.Line
		}
	case SSHD:
		err = s.sshd(ctx, ask.Machine)
	case Put:
		err = s.alone(func() error { return s.put(ctx, ask.Machine, ask.Plan, ask.New) })
	case Docker:
		err = s.alone(func() error { return s.docker(ctx, ask.Machine) })
	case Remove:
		err = s.alone(func() error { return s.remove(ctx, ask.Machine) })
	case Invite:
		err = s.alone(func() error { return s.invite(ctx, ask.Machine, ask.Kind, a) })
	case Open:
		err = s.alone(func() error { return s.open(ctx, ask.Machine, ask.Since, ask.Tested, ask.Typed, ask.Told, ask.Ways, a) })
	case Unpin:
		err = s.alone(func() error { return s.unpin(ctx, ask.Machine, ask.New) })
	default:
		err = fmt.Errorf("the dmc on the controller does not know what %.20q is. Update it there", ask.Want)
	}
	return err
}
