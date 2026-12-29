package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/controller"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/site"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/store"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// controllerMain is dmc controller. It runs until it is told to stop.
func controllerMain(cmd command, args []string, s streams) int {
	f := newFlags(cmd.name)
	config := f.String("config", "", "`file` with the machines; ~/.config/dmc/machines.toml when not given")
	dir := f.String("dir", "", "`folder` for the state and the history; ~/.local/share/dmc when not given")
	socket := f.String("socket", "", "`path` where commands and agents connect; in the folder of this session when not given")
	agents := f.String("agents", "", "`folder` with the programs that the door gives away: older agents hear of a newer one there; ~/.local/share/dmc-door/agents when not given")
	fresh := f.Bool("new-state", false, "start with an empty queue when the stored state is damaged; one that is whole is used all the same")
	if _, code, ok := cmd.parse(f, args, s); !ok {
		return code
	}
	if err := places("machines.toml", "dmc", config, dir, socket); err != nil {
		s.say("%v", err)
		return codeWrong
	}

	// The lock comes first: with it, no other controller works in this folder or takes the socket away.
	files, err := store.Open(*dir)
	if err != nil {
		s.say("%v", err)
		return codeAway
	}
	defer files.Close()
	machines, err := conf.LoadMachines(*config)
	if err != nil {
		s.say("%v", err)
		return codeWrong
	}
	own, free := conf.Agent{}, func() {}
	if machines.Here != "" {
		if own, free, err = ownAgent(); err != nil {
			return s.fail(fmt.Errorf("here = %q makes this program measure this computer too: %w", machines.Here, err))
		}
	}
	defer free()
	say := logger(s.errs)
	c, err := controller.New(controller.Options{Conf: machines, Store: files, Version: host.Version, Now: time.Now, Log: say, NewState: *fresh,
		Untested: func() ([]string, error) { return conf.Untested(*config) }, Program: shelf(*agents)})
	if err != nil {
		s.say("%v", err)
		return codeAway
	}
	l, err := link.Listen(*socket)
	if err != nil {
		s.say("%v", err)
		return codeAway
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	say(fmt.Sprintf("controller %s listens on %s", host.Version, *socket))
	var agent sync.WaitGroup
	if machines.Here != "" {
		own.Link = conf.Link{} // it does not go the way of client.toml
		agent.Go(func() {
			if err := host.Run(ctx, machines.Here, own, inside(ctx, c.Attach), say); err != nil {
				say("the agent of the controller has ended: " + err.Error())
			}
		})
	}
	err = c.Serve(ctx, l)
	agent.Wait()
	if err != nil {
		s.say("the last state could not be stored: %v", err)
		return codeAway
	}
	return codeOK
}

// shelf says which programs the door gives away. Without a place for them it is nil: that is no reason not to work.
func shelf(folder string) func(kind string) (size int64, sum string) {
	if folder == "" {
		s, err := site.Here(host.Version)
		if err != nil {
			return nil
		}
		folder = s.Agents
	}
	return site.NewShelf(folder).Program
}

// ownAgent is for a controller that measures its own machine.
func ownAgent() (c conf.Agent, free func(), err error) {
	if free, err = host.Place(); err != nil {
		return c, nil, err
	}
	if _, c, err = ownConf(); err != nil {
		free()
		return c, nil, err
	}
	return c, free, nil
}

// ownConf is what client.toml says about measuring this computer. Without that file it is what is usual, and there is no name.
func ownConf() (machine string, c conf.Agent, err error) {
	client, err := conf.LoadClient()
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", conf.Agent{Distro: "docker-desktop"}, nil
	case err != nil:
		return "", c, err
	}
	return client.Machine, client.Agent, nil
}

// places fills in the paths that were not given: of the file with the configuration, of the folder for what is kept, and of the socket.
func places(file, folder string, config, dir, socket *string) error {
	if *config == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		*config = filepath.Join(base, "dmc", file)
	}
	if *dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		*dir = filepath.Join(home, ".local", "share", folder)
	}
	path, err := socketPath(*socket)
	*socket = path
	return err
}

func socketPath(given string) (string, error) {
	if given != "" {
		return given, nil
	}
	return link.SocketPath()
}

// gateway is dmc gateway. ssh runs it, and a key with a forced command fixes its flags: they decide what the other side may do. What
// that side wanted to run (SSH_ORIGINAL_COMMAND) is not looked at.
func gateway(c command, args []string, s streams) int {
	f := newFlags(c.name)
	role := f.String("role", string(wire.Owner), "what the other side may do: owner, ci, view or agent, as a `role`")
	machine := f.String("machine", "", "the only `name` that the other side may give: needed for ci and agent")
	socket := f.String("socket", "", "`path` where the controller listens; in the folder of this session when not given")
	if _, code, ok := c.parse(f, args, s); !ok {
		return code
	}
	if given(f, "machine") != "" && given(f, "role") == "" { // a slip in the line of a key, which would make it the owner's
		s.say("gateway: --machine needs --role too, such as --role ci")
		return codeWrong
	}
	path, err := socketPath(*socket)
	if err == nil {
		err = link.Gateway(context.Background(), path, wire.Gate{Role: wire.Role(*role), Machine: *machine}, s.in, s.out)
	}
	if err != nil {
		s.say("%v", err)
		return codeAway
	}
	return codeOK
}
