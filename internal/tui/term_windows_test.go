package tui

import (
	"os"
	"sync"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func modes() [2]uint32 {
	var m [2]uint32
	windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &m[0])
	windows.GetConsoleMode(windows.Handle(os.Stdout.Fd()), &m[1])
	return m
}

type conChild struct {
	t   *testing.T
	con windows.Handle
	in  *os.File
	mu  sync.Mutex
	out []byte
}

// begin starts this test program in a pseudo console, the terminal without a window that Windows has.
func begin(t *testing.T, mode string) child {
	inRead, inWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	c := &conChild{t: t, in: inWrite}
	if err := windows.CreatePseudoConsole(windows.Coord{X: 120, Y: 30}, windows.Handle(inRead.Fd()), windows.Handle(outWrite.Fd()), 0, &c.con); err != nil {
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
	if err := list.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&c.con)), unsafe.Sizeof(c.con)); err != nil {
		t.Fatal(err)
	}
	line, err := windows.UTF16PtrFromString(`"` + os.Args[0] + `"`)
	if err != nil {
		t.Fatal(err)
	}
	// Handles of its own would be those of the test, which are no console.
	start := &windows.StartupInfoEx{ProcThreadAttributeList: list.List()}
	start.Cb, start.Flags = uint32(unsafe.Sizeof(*start)), windows.STARTF_USESTDHANDLES
	t.Setenv(helper, mode)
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
		windows.ClosePseudoConsole(c.con)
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

func (c *conChild) resize(width, height int) {
	if err := windows.ResizePseudoConsole(c.con, windows.Coord{X: int16(width), Y: int16(height)}); err != nil {
		c.t.Fatal(err)
	}
}

func (c *conChild) terminate() bool { return false }
