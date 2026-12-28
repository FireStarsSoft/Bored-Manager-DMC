package host

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel             = windows.NewLazySystemDLL("kernel32.dll")
	powerCreateRequest = kernel.NewProc("PowerCreateRequest")
	powerSetRequest    = kernel.NewProc("PowerSetRequest")
	powerClearRequest  = kernel.NewProc("PowerClearRequest")
)

// reasonContext is REASON_CONTEXT with a text in it. Its other form is longer, and Windows may look at all of it.
type reasonContext struct {
	version, flags uint32
	text           *uint16
	_              [2]uintptr
}

const (
	simpleText     = 1 // POWER_REQUEST_CONTEXT_SIMPLE_STRING
	systemRequired = 1 // PowerRequestSystemRequired
)

// KeepAwake asks Windows not to go to sleep by itself until free is called, or until this process ends. No setting is changed, the screen
// can go dark, and somebody who sends the computer to sleep still does. The administrator sees the text with powercfg /requests.
var KeepAwake = func() (free func(), err error) {
	_, free, err = keepAwake()
	return free, err
}

// keepAwake also gives the handle of the request, for tests.
func keepAwake() (request windows.Handle, free func(), err error) {
	text, err := windows.UTF16PtrFromString("A job of dmc runs on this computer, or somebody works here over SSH")
	if err != nil {
		return 0, nil, err
	}
	h, _, err := powerCreateRequest.Call(uintptr(unsafe.Pointer(&reasonContext{flags: simpleText, text: text})))
	if windows.Handle(h) == windows.InvalidHandle {
		return 0, nil, fmt.Errorf("PowerCreateRequest: %w", err)
	}
	if ok, _, err := powerSetRequest.Call(h, systemRequired); ok == 0 {
		windows.CloseHandle(windows.Handle(h))
		return 0, nil, fmt.Errorf("PowerSetRequest: %w", err)
	}
	return windows.Handle(h), func() {
		powerClearRequest.Call(h, systemRequired)
		windows.CloseHandle(windows.Handle(h))
	}, nil
}
