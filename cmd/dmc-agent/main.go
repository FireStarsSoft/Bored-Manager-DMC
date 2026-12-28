// Command dmc-agent is the agent of a computer that reaches the controller through its door: it measures this computer and reports. It has
// no queue and no command of the owner.
package main

import (
	"os"

	"github.com/FireStarsSoft/DevMachinesController/internal/agentcli"
)

func main() {
	os.Exit(agentcli.Main(agentcli.Program(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
