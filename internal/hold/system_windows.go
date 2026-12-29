package hold

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// clock counts from any time on, also while the computer sleeps.
func clock() time.Duration { return windows.DurationSinceBoot() }

// private makes a folder that only this account, SYSTEM and the administrators can open. One that is there stays as it is.
func private(dir string) error {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	rights, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + u.User.Sid.String() + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: rights}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if err := windows.CreateDirectory(path, &sa); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return &os.PathError{Op: "mkdir", Path: dir, Err: err}
	}
	return isFolder(dir)
}

func syncFolder(string) error { return nil } // NTFS writes down a new name by itself

// The rights of a new file come from its folder here.
func umask() *int                                { return nil }
func withUmask(_ *int, start func() error) error { return start() }

const killedFor = ""

// noStdin is what a read says when this program was started without one.
const noStdin = windows.ERROR_INVALID_HANDLE

func lockFile(path string) (free func(), err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	switch {
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION):
		return nil, errBusy
	case errors.Is(err, windows.ERROR_PATH_NOT_FOUND):
		return nil, fs.ErrNotExist
	case err != nil:
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return func() { windows.CloseHandle(h) }, nil
}

func isFull(err error) bool {
	return errors.Is(err, windows.ERROR_DISK_FULL) || errors.Is(err, windows.ERROR_HANDLE_DISK_FULL) || errors.Is(err, windows.ERROR_DISK_QUOTA_EXCEEDED)
}

// spawn starts the holder as a child of the agent, which is outside of everything that ends with the connection.
func (o Options) spawn(_ context.Context, q Request, dir string) error {
	args := append(o.self("hold"), dir)
	c := exec.Command(args[0], args[1:]...)
	c.Dir = o.Home
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if o.Agent != 0 {
		p, err := windows.OpenProcess(windows.PROCESS_CREATE_PROCESS|windows.PROCESS_DUP_HANDLE, false, uint32(o.Agent))
		if err != nil {
			return fmt.Errorf("cannot start the program that holds the job as a child of the agent: %w", err)
		}
		defer windows.CloseHandle(p)
		c.SysProcAttr.ParentProcess = syscall.Handle(p)
	} else {
		// Without an agent it can still leave by itself what sshd ends with the connection, when that lets it go.
		c.SysProcAttr.CreationFlags |= windows.CREATE_BREAKAWAY_FROM_JOB
	}
	err := c.Start()
	switch {
	case err != nil && o.Agent == 0:
		return fmt.Errorf("the agent of this computer does not run, and without it the job would end with the connection (%w)", err)
	case err != nil:
		return fmt.Errorf("cannot start the program that holds the job: %w", err)
	}
	return c.Process.Release()
}

// group is a job object. All that a process in it starts is in it too, and when its last handle is closed, Windows ends them all. The
// holder has the only one that stays open.
type group struct {
	job windows.Handle
	pid uint32
}

var createJobObject = windows.NewLazySystemDLL("kernel32.dll").NewProc("CreateJobObjectW")

func newTree(name string) (tree, error) {
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	// Not windows.CreateJobObject: it does not tell that Windows has only opened one that was there.
	h, _, err := createJobObject.Call(0, uintptr(unsafe.Pointer(n)))
	job := windows.Handle(h)
	switch {
	case h == 0:
		return nil, fmt.Errorf("a job object: %w", err)
	case errors.Is(err, windows.ERROR_ALREADY_EXISTS):
		windows.CloseHandle(job)
		return nil, fmt.Errorf("something with the name %s runs on this computer already", name)
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return nil, fmt.Errorf("a job object: %w", err)
	}
	return &group{job: job}, nil
}

// attributeJobs is PROC_THREAD_ATTRIBUTE_JOB_LIST, which package windows does not have.
const attributeJobs = 0x2000d

// start makes the process inside the job object. Go has no way to say that, and a process that is put there later is outside of
// everything when the holder is killed in between. It needs a whole path and files for stdin, stdout and stderr, as launch gives them.
func (g *group) start(c *exec.Cmd) error {
	path, err := windows.UTF16PtrFromString(c.Path)
	if err != nil {
		return err
	}
	line, err := windows.UTF16PtrFromString(c.SysProcAttr.CmdLine)
	if err != nil {
		return err
	}
	attributes, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return err
	}
	defer attributes.Delete()
	if err := attributes.Update(attributeJobs, unsafe.Pointer(&g.job), unsafe.Sizeof(g.job)); err != nil {
		return err
	}
	// It gets copies of these three, and nothing else that is open here.
	var files [3]windows.Handle
	self := windows.CurrentProcess()
	for i, f := range []any{c.Stdin, c.Stdout, c.Stderr} {
		if err := windows.DuplicateHandle(self, windows.Handle(f.(*os.File).Fd()), self, &files[i], 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return err
		}
		defer windows.CloseHandle(files[i])
	}
	if err := attributes.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&files[0]), unsafe.Sizeof(files)); err != nil {
		return err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput, si.StdOutput, si.StdErr = files[0], files[1], files[2]
	// The group is for the Ctrl-Break, which goes to all of a group.
	const flags = windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_UNICODE_ENVIRONMENT | windows.EXTENDED_STARTUPINFO_PRESENT
	var made windows.ProcessInformation
	if err := windows.CreateProcess(path, line, nil, nil, true, flags, &environment(c.Environ())[0], nil, &si.StartupInfo, &made); err != nil {
		return err
	}
	defer windows.CloseHandle(made.Process) // until then the number is that of no other process
	windows.CloseHandle(made.Thread)
	if c.Process, err = os.FindProcess(int(made.ProcessId)); err != nil {
		g.kill()
		return err
	}
	g.pid = made.ProcessId
	return nil
}

// environment is what Windows takes: sorted by name, each with a zero behind it, and one more at the end.
func environment(env []string) []uint16 {
	name := func(v string) string {
		n, _, _ := strings.Cut(strings.ToUpper(v), "=")
		return n
	}
	slices.SortFunc(env, func(a, b string) int { return cmp.Compare(name(a), name(b)) })
	return append(utf16.Encode([]rune(strings.Join(env, "\x00"))), 0, 0)
}

func (g *group) ask() error {
	if g.pid == 0 {
		return errNotStarted
	}
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, g.pid)
}

func (g *group) kill() {
	windows.TerminateJobObject(g.job, killed)
	for end := time.Now().Add(killTime); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ids, err := g.pids(); err == nil && len(ids) == 0 {
			return
		}
	}
}

// freezeInformation is JOBOBJECT_FREEZE_INFORMATION. Microsoft has not written it down, nor the class; the system refuses what it does not
// know, and then the job goes on.
type freezeInformation struct {
	flags        uint32 // 1: the next field counts
	freeze, swap byte
	_            [2]byte
	high, low    uint32
}

const jobObjectFreezeInformation = 18

func (g *group) freeze(on bool) error {
	f := freezeInformation{flags: 1}
	if on {
		f.freeze = 1
	}
	if _, err := windows.SetInformationJobObject(g.job, jobObjectFreezeInformation, uintptr(unsafe.Pointer(&f)), uint32(unsafe.Sizeof(f))); err != nil {
		return fmt.Errorf("%w: %w", errFirm, err)
	}
	return nil
}

// probe suspends an empty job of its own: Windows gives an error too when it is asked to let go on what is not suspended.
func (g *group) probe() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(job)
	return (&group{job: job}).freeze(true)
}

// pids are the processes in it.
func (g *group) pids() ([]uint32, error) {
	for n := 256; ; n *= 4 {
		// JOBOBJECT_BASIC_PROCESS_ID_LIST: two counts of 32 bits, then the IDs.
		b := make([]uintptr, 1+n)
		err := windows.QueryInformationJobObject(g.job, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&b[0])), uint32(uintptr(len(b))*unsafe.Sizeof(b[0])), nil)
		if errors.Is(err, windows.ERROR_MORE_DATA) && n < 1<<20 {
			continue
		}
		if err != nil {
			return nil, err
		}
		listed := (*[2]uint32)(unsafe.Pointer(&b[0]))[1]
		var ids []uint32
		for _, id := range b[1:][:listed] {
			ids = append(ids, uint32(id))
		}
		return ids, nil
	}
}

func (g *group) names() (names []string, err error) {
	ids, err := g.pids()
	if err != nil {
		return nil, err
	}
	in := map[uint32]bool{}
	for _, id := range ids {
		in[id] = true
	}
	list, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(list)
	p := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(list, &p); err == nil; err = windows.Process32Next(list, &p) {
		if in[p.ProcessID] {
			names = append(names, windows.UTF16ToString(p.ExeFile[:]))
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return names, nil
}

// strays are none: Windows lets no process out of this job object.
func (g *group) strays() []int { return nil }

func (g *group) close() { windows.CloseHandle(g.job) }
