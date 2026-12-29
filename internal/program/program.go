// Package program finds the program of a command and writes its command line, so that every argument arrives as it was given. No shell
// stands between. dmc run does it for a command here, and the holder on another machine for one that was sent there.
//
// It also takes from the environment what must not reach a program that is started, see [Disinherit].
package program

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

// Unable says why a command cannot be started.
type Unable struct {
	Code int // 126: it is there but cannot run; 127: it is not there
	Err  error
}

func (u *Unable) Error() string { return u.Err.Error() }

func (u *Unable) Unwrap() error { return u.Err }

// Failed makes an *Unable of what the start of a command has said.
func Failed(c *exec.Cmd, err error) error {
	if _, gone := os.Stat(c.Path); errors.Is(gone, os.ErrNotExist) {
		return &Unable{127, fmt.Errorf("%s is no longer there", c.Path)}
	}
	return &Unable{126, fmt.Errorf("cannot start %s: %w%s", c.Path, err, hint(err))}
}

// Shared lets env through between Windows and WSL, which takes only what WSLENV names: a dmc run on the other side has to see that it
// is inside a seat.
func Shared(env []string) []string {
	if runtime.GOOS != "windows" && os.Getenv("WSL_DISTRO_NAME") == "" {
		return env
	}
	var names []string
	if old := os.Getenv("WSLENV"); old != "" {
		names = strings.Split(old, ":")
	}
	for _, e := range env {
		name, _, _ := strings.Cut(e, "=")
		if name == "DMC_DIR" { // a path has another name on the other side
			name += "/p"
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return append(slices.Clone(env), "WSLENV="+strings.Join(names, ":"))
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
