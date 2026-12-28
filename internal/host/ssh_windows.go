package host

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// sshTask is the scheduled task that runs the ssh server for jobs. Windows does not start it again when it has ended.
const sshTask = "dmc-ssh"

// StartSSH starts the ssh server for jobs again. When it runs, nothing happens: the task is there only once.
var StartSSH = func(ctx context.Context) error {
	ctx, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	c, err := startsTask(ctx)
	if err != nil {
		return err
	}
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("the task %s cannot be started: %w: %s", sshTask, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// startsTask is the command that does it. Tests look at it, and do not run it.
func startsTask(ctx context.Context) (*exec.Cmd, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	c := exec.CommandContext(ctx, filepath.Join(system, "schtasks.exe"), "/run", "/tn", sshTask)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return c, nil
}
