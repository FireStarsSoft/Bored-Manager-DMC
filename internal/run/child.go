package run

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// child is a real command. It stays in the process group of dmc and has its terminal, as if there were no dmc.
type child struct {
	cmd *exec.Cmd
}

// NewChild looks the command up before anybody asks for a seat. An *Unable says that it is not there or cannot run; any other error
// that dmc run was used wrongly. Both go to [Refuse].
func NewChild(args []string) (Child, error) {
	if len(args) == 0 || args[0] == "" {
		return nil, errors.New("there is no command: put it behind --, as in dmc run --project shop ... -- make test")
	}
	cmd, err := command(args)
	if err != nil {
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return &child{cmd}, nil
}

func (c *child) Start(env []string) error {
	c.cmd.Env = append(os.Environ(), shared(env)...) // of two with one name the last one counts
	err := c.cmd.Start()
	if err == nil {
		return nil
	}
	if _, gone := os.Stat(c.cmd.Path); errors.Is(gone, os.ErrNotExist) {
		return &Unable{127, fmt.Errorf("%s is no longer there", c.cmd.Path)}
	}
	return &Unable{126, fmt.Errorf("cannot start %s: %w%s", c.cmd.Path, err, hint(err))}
}

// shared lets env through between Windows and WSL, which takes only what WSLENV names: a dmc run on the other side has to see that it
// is inside a seat.
func shared(env []string) []string {
	if runtime.GOOS != "windows" && os.Getenv("WSL_DISTRO_NAME") == "" {
		return env
	}
	var names []string
	if old := os.Getenv("WSLENV"); old != "" {
		names = strings.Split(old, ":")
	}
	for _, e := range env {
		if name, _, _ := strings.Cut(e, "="); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return append(slices.Clone(env), "WSLENV="+strings.Join(names, ":"))
}

func (c *child) Wait() int64 {
	c.cmd.Wait() // its error only repeats the exit code
	return exitCode(c.cmd.ProcessState)
}

func notThere(name string) error {
	return &Unable{127, fmt.Errorf("%s: there is no such command on this machine", name)}
}

func cannotRun(name, why string) error {
	return &Unable{126, fmt.Errorf("%s cannot be run: %s", name, why)}
}

// here says that a program was only found in the current folder, which is not searched.
func here(name string) error {
	return cannotRun(name, "it is in the current folder, not in PATH. Write ."+string(filepath.Separator)+name)
}
