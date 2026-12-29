package agentcli

import (
	"os"
	"sync"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// unread tells whether keys were pressed that nobody has read yet: y and Enter, each down and up.
func unread() bool {
	var n uint32
	return windows.GetNumberOfConsoleInputEvents(windows.Handle(os.Stdin.Fd()), &n) == nil && n >= 4
}

type conChild struct {
	in  *os.File
	mu  sync.Mutex
	out []byte
}

// begin starts this test program in a pseudo console, the terminal without a window that Windows has.
func begin(t *testing.T) terminal {
	inRead, inWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	c := &conChild{in: inWrite}
	var con windows.Handle
	if err := windows.CreatePseudoConsole(windows.Coord{X: 120, Y: 30}, windows.Handle(inRead.Fd()), windows.Handle(outWrite.Fd()), 0, &con); err != nil {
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
	line, err := windows.UTF16PtrFromString(`"` + os.Args[0] + `"`)
	if err != nil {
		t.Fatal(err)
	}
	// Handles of its own would be those of the test, which are no console.
	start := &windows.StartupInfoEx{ProcThreadAttributeList: list.List()}
	start.Cb, start.Flags = uint32(unsafe.Sizeof(*start)), windows.STARTF_USESTDHANDLES
	t.Setenv(inTerminal, "1")
	var p windows.ProcessInformation
	if err := windows.CreateProcess(nil, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, nil, &start.StartupInfo, &p); err != nil {
		t.Fatal(err)
	}
	windows.CloseHandle(p.Thread)
	done := make(chan struct{})
	go func() {
		defer close(done)
		b := make([]byte, 4096)
		for {
			n, err := outRead.Read(b)
			c.mu.Lock()
			c.out = append(c.out, b[:n]...)
			c.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		windows.TerminateProcess(p.Process, 1)
		windows.WaitForSingleObject(p.Process, 5000)
		windows.CloseHandle(p.Process)
		windows.ClosePseudoConsole(con)
		inWrite.Close()
		<-done
		outRead.Close()
	})
	return c
}

func (c *conChild) send(keys string) { c.in.WriteString(keys) }

func (c *conChild) output() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.out)
}
