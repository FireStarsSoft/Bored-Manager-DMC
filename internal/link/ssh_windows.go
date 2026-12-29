package link

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// sshProgram is another ssh for the tests: they build a dmc with it, because the one of Windows has a fixed place.
var sshProgram string

// sshPath takes the ssh of Windows and not the first one in PATH: that of Git Bash reads another configuration.
func sshPath() (string, error) {
	if sshProgram != "" {
		return sshProgram, nil
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	path := filepath.Join(system, "OpenSSH", "ssh.exe")
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("%w. Add the optional feature OpenSSH Client to Windows", err)
	}
	return path, nil
}

// pipeSize is what each pipe holds. Usually that is only 4 KiB, and then the ssh of Git takes in what comes from the network at a small part of
// its speed: it waits for its stdout most of the time.
const pipeSize = 1 << 20

// pipes are stdin and stdout of a program that is not started yet. theirs are the ends that it gets, when nobody else closes them here.
func pipes(cmd *exec.Cmd) (in io.WriteCloser, out io.ReadCloser, theirs []*os.File, err error) {
	inThere, inHere, err := widePipe()
	if err != nil {
		return nil, nil, nil, err
	}
	outHere, outThere, err := widePipe()
	if err != nil {
		inThere.Close()
		inHere.Close()
		return nil, nil, nil, err
	}
	cmd.Stdin, cmd.Stdout = inThere, outThere
	return inHere, outHere, []*os.File{inThere, outThere}, nil
}

// widePipe is os.Pipe with more room. No other program gets an end of it: to the one that it is for, os/exec gives a copy of its own.
func widePipe() (r, w *os.File, err error) {
	var from, to windows.Handle
	if err := windows.CreatePipe(&from, &to, nil, pipeSize); err != nil {
		return nil, nil, os.NewSyscallError("CreatePipe", err)
	}
	return os.NewFile(uintptr(from), "|0"), os.NewFile(uintptr(to), "|1"), nil
}

// tied is a job object with a program and all that this starts. Windows ends them with its last handle, which only this program has: also
// when it is killed itself.
type tied struct{ job windows.Handle }

func tieUp(p *os.Process) (*tied, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if err == nil {
		var h windows.Handle // the number is still that of this program: p has a handle of it
		if h, err = windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(p.Pid)); err == nil {
			if err = windows.AssignProcessToJobObject(job, h); err != nil {
				if over, _ := windows.WaitForSingleObject(h, 0); over == windows.WAIT_OBJECT_0 {
					err = nil // it has ended already, and its own words say why
				}
			}
			windows.CloseHandle(h)
		}
	}
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	return &tied{job}, nil
}

func (t *tied) kill() { windows.TerminateJobObject(t.job, 1) }

func (t *tied) free() { windows.CloseHandle(t.job) }

// Apart starts a program with a console of its own that has no window: Windows sends a Ctrl-C to every program of a console.
func Apart() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
