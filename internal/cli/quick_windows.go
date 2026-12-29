package cli

import (
	"os/exec"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
)

// setApart keeps the Ctrl-C of the terminal from a program of dmc test. Its command line stays.
func setApart(c *exec.Cmd) {
	apart := link.Apart()
	if c.SysProcAttr != nil {
		apart.CmdLine = c.SysProcAttr.CmdLine
	}
	c.SysProcAttr = apart
}
