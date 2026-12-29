package agentcli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/setup"
)

// run is dmc-agent run. On Windows it only guards the program that does the work.
func run(p *program, args []string) int {
	if _, ok := p.words(flag.NewFlagSet("run", flag.ContinueOnError), args, 0); !ok {
		return codeWrong
	}
	return guarded(p)
}

// serve is the agent, until it is told to stop.
func serve(p *program) int {
	files, home, err := places()
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	say := record(p.logger(), files)
	say(fmt.Sprintf("dmc-agent %s works as process %d", host.Version, os.Getpid()))
	o, err := holding(p)
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	go sweep(ctx, o)
	gone := p.beside(ctx, stop, files, say)
	var arrives *host.Arrives
	var renews host.Updater
	if o, err := p.setup(); err == nil {
		arrives, renews = setup.NewArrives(o), setup.NewUpdater(o)
	}
	err = host.Serve(ctx, host.Serving{Files: files, Home: home, Place: p.Place, Times: p.Times, Say: say, StartSSH: p.StartSSH, Awake: p.Awake, Held: held(o, say), Arrives: arrives, Update: renews})
	stop()
	gone()
	switch {
	case errors.Is(err, host.ErrPlace):
		say(err.Error())
		return codeOK // it would be no better the next time: the guard must not start it again
	case err != nil:
		return p.fail(codeAway, "%v", err)
	}
	return codeOK
}

func places() (files host.Files, home string, err error) {
	if files, err = host.UserFiles(); err == nil {
		home, err = os.UserHomeDir()
	}
	return setup.Files(files, home), home, err
}
