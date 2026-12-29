package cli

import (
	"os/exec"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
)

// setApart keeps the Ctrl-C of the terminal from a program of dmc test.
func setApart(c *exec.Cmd) { c.SysProcAttr = link.Apart() }
