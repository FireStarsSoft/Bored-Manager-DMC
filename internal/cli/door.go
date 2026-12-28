package cli

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/door"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
)

// doorMain is dmc door. It runs until it is told to stop.
func doorMain(cmd command, args []string, s streams) int {
	f := newFlags(cmd.name)
	config := f.String("config", "", "`file` with the address; ~/.config/dmc/door.toml when not given")
	dir := f.String("dir", "", "`folder` for the key of the door and those of the machines; ~/.local/share/dmc-door when not given")
	socket := f.String("socket", "", "`path` where the controller listens; in the folder of this session when not given. The door makes its own beside it")
	if _, code, ok := cmd.parse(f, args, s); !ok {
		return code
	}
	if err := places("door.toml", "dmc-door", config, dir, socket); err != nil {
		return s.fail(err)
	}
	c, err := conf.LoadDoor(*config)
	if err != nil {
		return s.fail(err)
	}
	say := logger(s.errs)
	owner, err := link.Listen(filepath.Join(filepath.Dir(*socket), door.SocketName))
	if err != nil {
		return s.fail(&failure{codeAway, err})
	}
	defer owner.Close()
	d, err := door.New(door.Options{
		Folder: *dir, Socket: *socket, Owner: owner, Address: c.Listen, Version: host.Version, Limits: door.DefaultLimits(), Log: say,
		Listen: func() (net.Listener, error) { return net.Listen("tcp", c.Listen) },
	})
	if err != nil {
		return s.fail(&failure{codeAway, err})
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	say(fmt.Sprintf("door %s with the key %s", host.Version, d.Fingerprint()))
	d.Serve(ctx)
	return codeOK
}
