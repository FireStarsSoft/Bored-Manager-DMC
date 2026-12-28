package page

import (
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

// startTied starts a program that Windows ends together with this one, and all that it has started: also when somebody ends the test in the
// middle.
func startTied(x *exec.Cmd) error {
	job, err := windows.CreateJobObject(nil, nil) // never closed here: that happens when this program ends
	if err != nil {
		return err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return err
	}
	if err := x.Start(); err != nil {
		return err
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(x.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, h)
		windows.CloseHandle(h)
	}
	if err != nil {
		x.Process.Kill()
		x.Wait()
	}
	return err
}
