package tray

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// noDesktop is how long an icon waits for a desktop that shows it.
const noDesktop = time.Minute

// busTime is how long a bus may take to say who this program is on it.
const busTime = 10 * time.Second

// Typed tells whether somebody has typed the command that has this output.
func Typed(out any) bool {
	f, ok := out.(*os.File)
	if !ok {
		return false
	}
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}

// Show has the icon of this user until ctx ends, the user hides it or the session is over. The agent is a service of its own and does not
// know of it. tried is the version for which this program has started itself again. tell speaks to the person who has typed the command.
func Show(ctx context.Context, o Options, tried string, tell func(string)) error {
	return show(ctx, o, realHands(o), tried, tell, dbus.SessionBusPrivateNoAutoStartup, noDesktop, again)
}

const noIcons = "This desktop shows no such icons. Use: dmc-agent status"

func show(ctx context.Context, o Options, h hands, tried string, tell func(string), dial func(...dbus.ConnOption) (*dbus.Conn, error), wait time.Duration, again func(Options, string) error) error {
	conn, err := connect(dial)
	if err != nil { // there is no session of a desktop
		tell(noIcons)
		return nil
	}
	defer conn.Close()
	m := newModel(o, h)
	m.look()
	m.ask(0)
	t, err := newItem(conn, m)
	switch {
	case errors.Is(err, errOther):
		tell("The icon is there already.")
		return nil
	case err != nil:
		return err
	}
	began, there, owner := time.Now(), false, ""
	tick := time.NewTicker(looks)
	defer tick.Stop()
	for {
		if v := other(m, tried); v != "" {
			conn.Close() // it takes the icon away
			if err := again(o, v); err != nil {
				return err
			}
			return nil
		}
		var shown bool
		if owner, shown = t.register(ctx, owner); shown && !there {
			there = true
			tell("The icon is in the notification area. It stays until this command ends or you hide it.")
		}
		if !there && time.Since(began) >= wait {
			tell(noIcons)
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.quit:
			return nil
		case <-conn.Context().Done(): // the session is over
			return nil
		case <-tick.C:
		}
		m.look()
		m.ask(0) // it is only a file here
		t.refresh()
	}
}

func connect(dial func(...dbus.ConnOption) (*dbus.Conn, error)) (*dbus.Conn, error) {
	conn, err := dial()
	if err != nil {
		return nil, err
	}
	defer time.AfterFunc(busTime, func() { conn.Close() }).Stop() // which ends the wait
	if err = conn.Auth(nil); err == nil {
		err = conn.Hello()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// other is the version of the agent when it is not that of this program, and nothing was tried for it. The file of this program is then
// most likely a new one, which only a new process can run.
func other(m *model, tried string) string {
	v := ""
	switch s := m.now(); {
	case s.Status != nil:
		v = s.Status.Version
	case s.Newer:
		var is struct{ Version string }
		if b, err := os.ReadFile(m.o.Files.Status); err == nil && json.Unmarshal(b, &is) == nil {
			v = is.Version
		}
	}
	if v == host.Version || v == tried {
		return ""
	}
	return v
}

// again starts this program from its file in place of this process.
func again(o Options, version string) error {
	if len(o.Self) == 0 {
		return errors.New("cannot tell where this program is")
	}
	return syscall.Exec(o.Self[0], append(o.Self[:len(o.Self):len(o.Self)], "tray", "--tried", version), os.Environ())
}

func realHands(o Options) hands {
	path := autostartFile()
	return hands{
		agent:     agent(o.Self),
		signIn:    func() *bool { on := autostarts(path); return &on },
		setSignIn: func(on bool) error { return setAutostart(path, o.Self, on) },
		offers:    func(*Seen) {}, // the log is in the journal, and there is no common way to open a terminal
		open:      func(Action) error { return errors.New("there is nothing to open here") },
	}
}

// apart gives a command a session of its own: it goes on when the one of the icon ends.
func apart(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func shown(string) string { return "dmc-agent" }
