package run

import (
	"errors"
	"os"
	"os/exec"

	"github.com/FireStarsSoft/DevMachinesController/internal/program"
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
	cmd, err := program.Command(args)
	if err != nil {
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return &child{cmd}, nil
}

func (c *child) Start(env []string) error {
	c.cmd.Env = append(os.Environ(), program.Shared(env)...) // of two with one name the last one counts
	err := c.cmd.Start()
	if err == nil {
		return nil
	}
	return program.Failed(c.cmd, err)
}

func (c *child) Wait() int64 {
	c.cmd.Wait() // its error only repeats the exit code
	return program.ExitCode(c.cmd.ProcessState)
}
