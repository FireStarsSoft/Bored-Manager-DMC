package agentcli

import (
	"os/exec"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

func guarded(p *program) int {
	if len(p.Self) == 0 {
		return p.fail(codeWrong, "cannot tell where this program is")
	}
	err := host.Guard(func() *exec.Cmd {
		c := exec.Command(p.Self[0], append(p.Self[1:len(p.Self):len(p.Self)], work)...)
		c.Stdout, c.Stderr = p.out, p.errs
		return c
	}, host.GuardAgain, p.logger())
	if err != nil {
		return p.fail(codeAway, "%v", err)
	}
	return codeOK
}
