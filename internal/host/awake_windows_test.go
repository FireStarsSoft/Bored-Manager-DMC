package host

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// kept is what Windows says about all that keeps this computer awake, of every program.
func kept(t *testing.T) (system bool) {
	t.Helper()
	const systemExecutionState, required = 16, 1
	var state uint32
	call := windows.NewLazySystemDLL("powrprof.dll").NewProc("CallNtPowerInformation")
	if status, _, _ := call.Call(systemExecutionState, 0, 0, uintptr(unsafe.Pointer(&state)), unsafe.Sizeof(state)); status != 0 {
		t.Skipf("CallNtPowerInformation: %#x", status)
	}
	return state&required != 0
}

// The real call. While another program keeps the computer awake, Windows says the same with and without this one.
func TestKeepAwake(t *testing.T) {
	if kept(t) {
		t.Skip("another program keeps this computer awake, so what this one does cannot be seen. An administrator finds it with powercfg /requests")
	}
	free, err := KeepAwake()
	if err != nil {
		t.Fatal(err)
	}
	if !kept(t) {
		t.Error("Windows does not know of it")
	}
	free()
	if kept(t) {
		t.Error("it is still kept awake")
	}
}

// A request is over with its handle, whatever else keeps the computer awake.
func TestKeepAwakeLetsGo(t *testing.T) {
	h, free, err := keepAwake()
	if err != nil {
		t.Fatal(err)
	}
	open := func() bool {
		var flags uint32
		ok, _, _ := kernel.NewProc("GetHandleInformation").Call(uintptr(h), uintptr(unsafe.Pointer(&flags)))
		return ok != 0
	}
	if !open() {
		t.Error("there is no request")
	}
	if free(); open() {
		t.Error("the request is still open")
	}
}
