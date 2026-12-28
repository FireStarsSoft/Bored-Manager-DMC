package e2e

import (
	"unsafe"

	win "golang.org/x/sys/windows"
)

var memoryInfo = win.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

// peak is the most memory that a process has had until now, in bytes.
func peak(pid int) (int64, error) {
	h, err := win.OpenProcess(win.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, err
	}
	defer win.CloseHandle(h)
	var c struct { // PROCESS_MEMORY_COUNTERS
		size, faults uint32
		peak         uintptr
		_            [7]uintptr
	}
	c.size = uint32(unsafe.Sizeof(c))
	if ok, _, err := memoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(c.size)); ok == 0 {
		return 0, err
	}
	return int64(c.peak), nil
}
