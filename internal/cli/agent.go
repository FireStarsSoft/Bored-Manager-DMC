package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/FireStarsSoft/DevMachinesController/internal/agent"
	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// agentMain is dmc agent. It runs until it is told to stop, or until the controller does not want it.
func agentMain(c command, args []string, s streams) int {
	if _, code, ok := c.parse(newFlags(c.name), args, s); !ok {
		return code
	}
	free, err := agentPlace()
	if err != nil {
		return s.fail(err)
	}
	defer free()
	client, err := conf.LoadClient()
	if err != nil {
		return s.fail(err)
	}
	if to := client.Agent.Link; to.Controller == "" && len(to.Connect) == 0 {
		s.say("client.toml has no part [agent]: write there with controller = \"...\" how the agent reaches the controller, with a key of its own")
		return codeWrong
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	say := logger(s.errs)
	say(fmt.Sprintf("agent %s for %s", version, client.Machine))
	if err := runAgent(ctx, client.Machine, client.Agent, link.ToAgent(client.Agent.Link, client.Machine), say); err != nil {
		return s.fail(&failure{codeAway, err})
	}
	return codeOK
}

// agentPlace refuses where an agent must not run, before it connects: a second one, or one in the wrong place, would make the
// controller believe that the machine has restarted, and end its jobs. free ends the claim to be the only one.
func agentPlace() (free func(), err error) {
	if read.InWSL() {
		return nil, errors.New("no agent runs inside WSL: the one on Windows measures it too. Start dmc agent there. For a job in WSL there is dmc run --runner here")
	}
	return onlyAgent(agentName)
}

// agentName is the same for every user of the computer.
const agentName = `Global\dmc-agent`

func runAgent(ctx context.Context, machine string, c conf.Agent, d link.Dialer, say func(string)) error {
	// The link outlives ctx, so that the agent ends first and nothing speaks into a closed connection.
	l := link.Start(context.Background(), d, wire.Hello{Proto: wire.Proto, Version: version, Machine: machine})
	defer l.Close()
	return agent.Run(ctx, agent.Options{Link: l, Open: opener(c), Log: say})
}

// opener starts the reader of a machine. Which distribution and which disk stands in the configuration of this computer.
func opener(c conf.Agent) func(wire.Watched) (read.Reader, error) {
	return func(w wire.Watched) (read.Reader, error) {
		switch {
		case w.Kind == view.KindWSL && runtime.GOOS == "windows":
			// The disk of the configuration is a path of Windows. Without one the reader looks where Docker keeps its data.
			return read.WSL(read.Options{Distro: c.Distro})
		case w.Kind == runtime.GOOS: // the words are those of Go
			return read.Here(read.Options{Disk: c.Disk, Temp: w.Temp})
		}
		return nil, fmt.Errorf("%s is configured as %s, but its agent runs on %s", w.Name, w.Kind, runtime.GOOS)
	}
}

// logger gives a function that several goroutines can use. The text can come from another computer.
func logger(w io.Writer) func(string) {
	out := log.New(w, "", 0)
	return func(text string) { out.Print("dmc: " + view.Clean(text, 1000)) }
}

// inside is a way to a controller in this program: attach gets the other end. It is closed when ends is over, because a controller
// that stops takes nobody any more.
func inside(ends context.Context, attach func(io.ReadWriteCloser)) link.Dialer {
	return func(context.Context) (io.ReadWriteCloser, error) {
		if err := ends.Err(); err != nil {
			return nil, err
		}
		ours, theirs := net.Pipe()
		attach(theirs)
		return ours, nil
	}
}
