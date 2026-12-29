package host

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// GuardAgain is how long the guard waits before it starts a program again, as systemd does for the service on Linux.
const GuardAgain = 5 * time.Second

// Guard starts a program and starts it again whenever it ends, until it has ended with code 0. The task scheduler of Windows does not do
// that. When this process ends, however that happens, Windows ends the program too; what the program itself has started goes on.
func Guard(program func() *exec.Cmd, again time.Duration, say func(string)) error {
	job, err := leash()
	if err != nil {
		return fmt.Errorf("cannot make the job object that ends the agent with its guard: %w", err)
	}
	defer windows.CloseHandle(job)
	// A Ctrl-C, or the end of the session, comes to both. The program ends by itself then, and this one waits for it.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(stop)
	for {
		c := program()
		err := c.Start()
		if err == nil {
			if err := fasten(job, c.Process.Pid); err != nil {
				say("the agent would not end with its guard: " + err.Error())
			}
			err = c.Wait()
		}
		if err == nil {
			return nil
		}
		select {
		case <-stop:
			return nil
		default:
		}
		say(fmt.Sprintf("the agent has ended: %v. It starts again in %s", err, view.Lasts(again)))
		select {
		case <-stop:
			return nil
		case <-time.After(again):
		}
	}
}

// leash makes a job object that ends what is in it when its last handle is closed. The guard has the only one. What a program in it starts
// is outside: a browser that the agent has opened must not close with it.
func leash() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

// fasten puts a process that was started just now into the job object. It may have ended already, and then there is
// nothing to do; its ID is not given to another one before Wait.
func fasten(job windows.Handle, pid int) error {
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(p)
	if err = windows.AssignProcessToJobObject(job, p); err != nil {
		if over, _ := windows.WaitForSingleObject(p, 0); over == windows.WAIT_OBJECT_0 {
			return nil
		}
	}
	return err
}
