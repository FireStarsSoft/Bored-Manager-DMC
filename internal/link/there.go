package link

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Agent is where dmc-agent is on a computer whose jobs come from elsewhere. The shell over there reads the ~, and cmd.exe the name in %.
func Agent(windows bool) string {
	if windows {
		return `"%LocalAppData%\dmc-agent\dmc-agent.exe"`
	}
	return "~/.local/bin/dmc-agent"
}

// There is the way to the program that holds jobs on another computer. alias is that of its runner.
func There(alias string, windows bool) Dialer {
	return func(ctx context.Context) (io.ReadWriteCloser, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		args, err := thereArgs(alias, Agent(windows)+" job", nil)
		if err != nil {
			return nil, err
		}
		ssh, err := sshPath()
		if err != nil {
			return nil, err
		}
		return open(ssh, args)
	}
}

// thereArgs has fixed words of this program as the command: a shell reads them over there.
func thereArgs(alias, command string, more []string) ([]string, error) {
	if alias == "" || strings.HasPrefix(alias, "-") { // ssh would take the second one as an option
		return nil, fmt.Errorf("%q is no SSH alias", alias)
	}
	return append(append(slices.Clone(sshOptions), more...), alias, command), nil
}
