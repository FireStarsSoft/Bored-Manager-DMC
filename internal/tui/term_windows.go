package tui

import (
	"errors"
	"fmt"
	"os"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var readConsoleInput = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReadConsoleInputW")

type console struct {
	out          *os.File
	in, screen   windows.Handle
	oldIn, oldTo uint32
	wake         windows.Handle // an event that ends a read
}

// inputRecord is INPUT_RECORD with a KEY_EVENT_RECORD in it.
type inputRecord struct {
	kind    uint16
	_       uint16
	down    int32
	repeat  uint16
	key     uint16
	scan    uint16
	char    uint16
	control uint32
}

const keyEvent = 1

// open lets each key come at once, unseen, with Ctrl-C as one of them and the arrows as sequences, and lets the screen obey sequences.
func open(in, out *os.File) (terminal, error) {
	t := &console{out: out, in: windows.Handle(in.Fd()), screen: windows.Handle(out.Fd())}
	if windows.GetConsoleMode(t.in, &t.oldIn) != nil || windows.GetConsoleMode(t.screen, &t.oldTo) != nil {
		return nil, errors.New("the screen needs a terminal: in the window of Git Bash start it with winpty; dmc queue and dmc machines write what is there now as text")
	}
	var err error
	if t.wake, err = windows.CreateEvent(nil, 1, 0, nil); err != nil {
		return nil, err
	}
	raw := t.oldIn&^(windows.ENABLE_ECHO_INPUT|windows.ENABLE_LINE_INPUT|windows.ENABLE_PROCESSED_INPUT|windows.ENABLE_MOUSE_INPUT) | windows.ENABLE_VIRTUAL_TERMINAL_INPUT
	if err = windows.SetConsoleMode(t.in, raw); err == nil {
		err = windows.SetConsoleMode(t.screen, t.oldTo|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING)
	}
	if err != nil {
		t.restore()
		windows.CloseHandle(t.wake)
		return nil, fmt.Errorf("cannot set the terminal up, which needs Windows 10 or later: %w", err)
	}
	return t, nil
}

func (t *console) Write(p []byte) (int, error) { return t.out.Write(p) }

func (t *console) size() (int, int) {
	var i windows.ConsoleScreenBufferInfo
	if windows.GetConsoleScreenBufferInfo(t.screen, &i) != nil {
		return 80, 24
	}
	return int(i.Window.Right-i.Window.Left) + 1, int(i.Window.Bottom-i.Window.Top) + 1
}

// read takes events, not bytes: a plain read would also wake up for a key that is let go, and then wait where stop cannot reach it.
func (t *console) read(wait time.Duration) ([]byte, error) {
	until := time.Now().Add(wait)
	for {
		ms := uint32(windows.INFINITE)
		if wait > 0 {
			ms = uint32(max(0, time.Until(until)/time.Millisecond))
		}
		// The event is first: when both are there it counts.
		switch which, err := windows.WaitForMultipleObjects([]windows.Handle{t.wake, t.in}, false, ms); {
		case which == uint32(windows.WAIT_TIMEOUT):
			return nil, nil
		case err != nil:
			return nil, err
		case which == windows.WAIT_OBJECT_0:
			return nil, errStopped
		}
		var all [64]inputRecord
		var n uint32
		if ok, _, err := readConsoleInput.Call(uintptr(t.in), uintptr(unsafe.Pointer(&all[0])), uintptr(len(all)), uintptr(unsafe.Pointer(&n))); ok == 0 {
			return nil, err
		}
		var chars []uint16
		for _, r := range all[:n] {
			if r.kind == keyEvent && r.down != 0 && r.char != 0 {
				for range max(r.repeat, 1) {
					chars = append(chars, r.char)
				}
			}
		}
		if chars != nil {
			return []byte(string(utf16.Decode(chars))), nil
		}
	}
}

func (t *console) stop() { windows.SetEvent(t.wake) }

func (t *console) restore() {
	windows.SetConsoleMode(t.in, t.oldIn)
	windows.SetConsoleMode(t.screen, t.oldTo)
}

func (t *console) resized() <-chan os.Signal { return nil } // show looks every second
