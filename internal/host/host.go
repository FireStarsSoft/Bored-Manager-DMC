// Package host runs one agent: it makes sure that it is the only one on this computer and in a place where one may run, links it to
// the controller, and gives it the readers of its machines. A program that is only an agent needs this and nothing of the controller.
package host

import (
	"context"
	"errors"
	"fmt"
	"runtime"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/agent"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Version is that of the program. It is set when a release is built:
// -ldflags "-X github.com/FireStarsSoft/Bored-Manager-DMC/internal/host.Version=0.1.0".
// Build it with -trimpath: else the paths of the computer that built it stand in the program.
var Version = "dev"

// Place refuses where an agent must not run, before it connects: a second one, or one in the wrong place, would make the
// controller believe that the machine has restarted, and end its jobs. free ends the claim to be the only one.
func Place() (free func(), err error) {
	if read.InWSL() {
		return nil, errors.New("no agent runs inside WSL: the one on Windows measures it too. Start it there. For a job in WSL there is dmc run --runner here")
	}
	return onlyAgent(agentName)
}

// agentName is the same for every user of the computer. A test builds its programs with another one, because this one may be taken.
var agentName = usualName

const usualName = `Global\dmc-agent`

// Usual tells whether this is the agent of a computer. One of a test has another name, and shows nothing on the screen.
func Usual() bool { return agentName == usualName }

// Run is the agent of this computer: it measures machine for the controller that d reaches, until ctx ends or it is not wanted. d is the way
// that c.Link names; an agent in the program of the controller has none there.
func Run(ctx context.Context, machine string, c conf.Agent, d link.Dialer, say func(string)) error {
	// The link outlives ctx, so that the agent ends first and nothing speaks into a closed connection.
	l := link.Start(context.Background(), d, wire.Hello{Proto: wire.Proto, Version: Version, Machine: machine})
	defer l.Close()
	return agent.Run(ctx, agent.Options{Link: l, Open: opener(func() conf.Agent { return c }, nil, nil, nil), Gauge: gaugeOver(c.Link, d), Log: say})
}

// opener starts the reader of a machine. Which distribution and which disk stands in the configuration of this computer. now gives that; the
// distribution and the drives may change while a reader works. saw hears what is found of the drives,
// and mounts outlives the reader. held may be nil, see [Serving].
func opener(now func() conf.Agent, saw func([]read.Seen), mounts *read.Mounts, held func() []Held) func(wire.Watched) (read.Reader, error) {
	return func(w wire.Watched) (read.Reader, error) {
		switch {
		case w.Kind == view.KindWSL && runtime.GOOS == "windows":
			// The disk of the configuration is a path of Windows. Without one the reader looks where Docker keeps its data.
			return follow(func() string { return now().Distro }, func(distro string) (read.Reader, error) {
				return read.WSL(read.Options{Distro: distro})
			})
		case w.Kind == runtime.GOOS: // the words are those of Go
			o := options(now, saw, mounts)
			o.Temp, o.Jobs = w.Temp, objects(w.Name, held)
			return read.Here(o)
		}
		return nil, fmt.Errorf("%s is configured as %s, but its agent runs on %s", w.Name, w.Kind, runtime.GOOS)
	}
}

// options say what is read of this computer itself: its drives when the configuration has them, else its one disk.
func options(now func() conf.Agent, saw func([]read.Seen), mounts *read.Mounts) read.Options {
	c := now()
	if c.Drives == nil { // an empty list is one of which nothing can be used
		return read.Options{Disk: c.Disk}
	}
	return read.Options{Saw: saw, Mounts: mounts, Drives: func() (list []read.Drive) {
		for _, d := range now().Drives {
			list = append(list, read.Drive(d))
		}
		return list
	}}
}

// follower is a reader of the distribution that now names, also when that becomes another one.
type follower struct {
	read.Reader
	distro string
	now    func() string
	open   func(distro string) (read.Reader, error)
}

func follow(now func() string, open func(distro string) (read.Reader, error)) (read.Reader, error) {
	f := &follower{distro: now(), now: now, open: open}
	var err error
	if f.Reader, err = open(f.distro); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *follower) Read(ctx context.Context, fresh bool) (read.Round, error) {
	if distro := f.now(); distro != f.distro {
		r, err := f.open(distro)
		if err != nil {
			f.Reader.Close()         // nobody reads it now, and what it has started must not keep that distribution awake
			return read.Round{}, err // the next round tries again
		}
		f.Reader.Close()
		f.Reader, f.distro = r, distro
	}
	return f.Reader.Read(ctx, fresh)
}
