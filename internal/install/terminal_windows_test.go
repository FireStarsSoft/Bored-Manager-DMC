package install

import (
	"os"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func isTerminal(f *os.File) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}

// alone takes the console of the tests away from a program.
func alone() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

// begin runs a command in a pseudo console, the terminal without a window that Windows has.
func begin(t *testing.T, args, env []string, dir string) *terminal {
	inRead, inWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	var con windows.Handle
	// It is wide, so that no sentence is broken into lines.
	if err := windows.CreatePseudoConsole(windows.Coord{X: 1000, Y: 50}, windows.Handle(inRead.Fd()), windows.Handle(outWrite.Fd()), 0, &con); err != nil {
		t.Skip("no pseudo console here: ", err)
	}
	inRead.Close()
	outWrite.Close()
	list, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		t.Fatal(err)
	}
	defer list.Delete()
	// The value is the handle itself, not a pointer to it.
	if err := list.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&con)), unsafe.Sizeof(con)); err != nil {
		t.Fatal(err)
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	if err != nil {
		t.Fatal(err)
	}
	var block []uint16
	for _, v := range env {
		one, err := windows.UTF16FromString(v)
		if err != nil {
			t.Fatal(err)
		}
		block = append(block, one...)
	}
	block = append(block, 0)
	in, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Handles of its own would be those of the test, which are no console.
	start := &windows.StartupInfoEx{ProcThreadAttributeList: list.List()}
	start.Cb, start.Flags = uint32(unsafe.Sizeof(*start)), windows.STARTF_USESTDHANDLES
	var p windows.ProcessInformation
	if err := windows.CreateProcess(nil, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT, &block[0], in, &start.StartupInfo, &p); err != nil {
		t.Fatal(err)
	}
	windows.CloseHandle(p.Thread)
	c := &terminal{in: inWrite}
	read := c.read(outRead)
	closed := false
	end := func() (code uint32) {
		if closed {
			return 0
		}
		closed = true
		windows.WaitForSingleObject(p.Process, 60000)
		windows.GetExitCodeProcess(p.Process, &code)
		windows.ClosePseudoConsole(con)
		<-read
		windows.CloseHandle(p.Process)
		return code
	}
	t.Cleanup(func() {
		if !closed {
			windows.TerminateProcess(p.Process, 1)
		}
		end()
		inWrite.Close()
		outRead.Close()
	})
	c.wait = func() int { return int(end()) }
	return c
}
