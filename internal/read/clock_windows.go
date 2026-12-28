package read

import (
	"time"
	"unsafe"
)

var (
	queryCounter     = kernel32.NewProc("QueryPerformanceCounter")
	queryPerSecond   = kernel32.NewProc("QueryPerformanceFrequency")
	counterPerSecond = func() (n int64) {
		queryPerSecond.Call(uintptr(unsafe.Pointer(&n)))
		return max(n, 1)
	}()
)

// Clock counts from any time on. The one of package time moves in steps of half a millisecond to 16 ms here, longer than a ping takes.
func Clock() time.Duration {
	var n int64
	queryCounter.Call(uintptr(unsafe.Pointer(&n)))
	whole, rest := n/counterPerSecond, n%counterPerSecond
	return time.Duration(whole)*time.Second + time.Duration(rest)*time.Second/time.Duration(counterPerSecond)
}
