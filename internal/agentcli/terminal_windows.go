package agentcli

import (
	"errors"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const onLinux = false

func outlive() {}

var peekPipe = windows.NewLazySystemDLL("kernel32.dll").NewProc("PeekNamedPipe")

// drop throws away what waits in a terminal or a pipe. more: something was there, or has come within quiet. ended: nothing more can come.
func drop(f *os.File, quiet time.Duration) (more, ended bool, err error) {
	h := windows.Handle(f.Fd())
	if isTerminal(f) {
		if err := windows.FlushConsoleInputBuffer(h); err != nil {
			return false, false, err
		}
		time.Sleep(quiet)
		var n uint32
		err := windows.GetNumberOfConsoleInputEvents(h, &n)
		return n > 0, false, err
	}
	n, ended, err := waiting(h)
	if n == 0 && !ended && err == nil {
		time.Sleep(quiet)
		n, ended, err = waiting(h)
	}
	if n == 0 || err != nil {
		return false, ended, err
	}
	_, err = f.Read(make([]byte, min(n, 64<<10)))
	return true, false, err
}

// waiting is how much there is to read in a pipe, or that it has ended.
func waiting(pipe windows.Handle) (n uint32, ended bool, err error) {
	if ok, _, err := peekPipe.Call(uintptr(pipe), 0, 0, 0, uintptr(unsafe.Pointer(&n)), 0); ok == 0 {
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) {
			return 0, true, nil
		}
		return 0, false, err
	}
	return n, false, nil
}
