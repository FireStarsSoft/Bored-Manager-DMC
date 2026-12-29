package cli

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// agentMain is dmc agent. It runs until it is told to stop, or until the controller does not want it.
func agentMain(c command, args []string, s streams) int {
	if one, ok := agentWord(args); ok {
		return one.run(one, args[1:], s)
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		s.say("there is no dmc agent %s: dmc agent add, line and remove are for the owner, and dmc agent alone runs the one of this computer", args[0])
		return codeWrong
	}
	if _, code, ok := c.parse(newFlags(c.name), args, s); !ok {
		return code
	}
	free, err := host.Place()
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
	say(fmt.Sprintf("agent %s for %s", host.Version, client.Machine))
	if err := host.Run(ctx, client.Machine, client.Agent, link.ToAgent(client.Agent.Link, client.Machine), say); err != nil {
		return s.fail(&failure{codeAway, err})
	}
	return codeOK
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
