package e2e

import "os/exec"

// Of its own group, and to all of it: see ctrlC.
func inGroup(c *exec.Cmd)         { ownGroup(c) }
func interrupt(c *exec.Cmd) error { return ctrlC(c) }
