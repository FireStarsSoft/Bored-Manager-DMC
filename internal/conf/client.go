package conf

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

// LoadClient reads the file that $DMC_CONFIG names, or dmc/client.toml in the folder for configuration of this user.
func LoadClient() (*Client, error) {
	path := os.Getenv("DMC_CONFIG")
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("no folder to look for dmc/client.toml: %w; DMC_CONFIG can name the file", err)
		}
		path = filepath.Join(dir, "dmc", "client.toml")
	}
	t, err := open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf(`%w
Write into that file how this computer reaches the controller, for example:
machine    = "win-1"
controller = "lab-1"
program    = "~/.local/bin/dmc"`, err)
	}
	if err != nil {
		return nil, err
	}

	t.only("machine", "controller", "program", "connect", "agent", "ssh_for_jobs")
	c := &Client{Machine: t.text("machine"), JobSSH: t.text("ssh_for_jobs")}
	if c.Machine == "" {
		t.fail("machine", "missing: the name of this computer in the configuration of the controller")
	}
	// Where it is not there, the usual ssh takes its place, see package cli. A name without a path would be looked for in the folder where
	// somebody types dmc, and what lies there would get his keys to use.
	if t.has("ssh_for_jobs") && (!filepath.IsAbs(c.JobSSH) || strings.ContainsFunc(c.JobSSH, unicode.IsControl)) {
		t.fail("ssh_for_jobs", "%q is not the whole path of a program. "+singleQuotes, c.JobSSH)
	}
	c.Command = link(t, "")

	a := t.table("agent")
	a.only("controller", "program", "connect", "disk", "distro")
	c.Agent = Agent{Link: Link{Program: c.Command.Program}, Disk: a.text("disk"), Distro: a.text("distro")}
	if t.has("agent") { // without it only commands run here
		c.Agent.Link = link(a, c.Command.Program)
	}
	if c.Agent.Disk == "" {
		c.Agent.Disk = "/"
		if runtime.GOOS == "windows" {
			c.Agent.Disk = `C:\`
		}
	}
	if c.Agent.Distro == "" {
		c.Agent.Distro = usualDistro
	}
	if *t.file.err != nil {
		return nil, *t.file.err
	}
	return c, nil
}

// link reads a way to the controller; program is used when the table names none.
func link(t table, program string) Link {
	l := Link{Controller: t.text("controller"), Program: t.text("program"), Connect: t.texts("connect")}
	if l.Program == "" {
		l.Program = program
	}
	switch {
	case len(l.Connect) > 0:
		if l.Connect[0] == "" {
			t.fail("connect", "the first text must be a program")
		}
	case l.Controller == "":
		t.fail("controller", `missing: the SSH alias of the controller, or "local" on the same machine`)
	case l.Program == "" && l.Controller != "local":
		t.fail("program", "missing: the full path of dmc on the controller")
	}
	return l
}
