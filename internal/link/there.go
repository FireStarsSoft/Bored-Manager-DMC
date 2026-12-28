package link

import (
	"context"
	"fmt"
	"io"
	"strings"
)

// Where dmc-agent is on a computer whose jobs come from elsewhere. The shell over there reads the ~, and cmd.exe the name in %.
const (
	agentLinux   = "~/.local/bin/dmc-agent job"
	agentWindows = `"%LocalAppData%\dmc-agent\dmc-agent.exe" job`
)

// There is the way to the program that holds jobs on another computer. alias is that of its runner.
func There(alias string, windows bool) Dialer {
	return func(ctx context.Context) (io.ReadWriteCloser, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		args, err := thereArgs(alias, windows)
		if err != nil {
			return nil, err
		}
		ssh, err := sshPath()
		if err != nil {
			return nil, err
		}
		return start(ssh, args)
	}
}

func thereArgs(alias string, windows bool) ([]string, error) {
	if alias == "" || strings.HasPrefix(alias, "-") { // ssh would take the second one as an option
		return nil, fmt.Errorf("%q is no SSH alias", alias)
	}
	program := agentLinux
	if windows {
		program = agentWindows
	}
	return append(sshOptions[:len(sshOptions):len(sshOptions)], alias, program), nil
}
