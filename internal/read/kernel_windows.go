package read

import (
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	kernel32       = windows.NewLazySystemDLL("kernel32.dll")
	getSystemTimes = kernel32.NewProc("GetSystemTimes")
	getPerformance = kernel32.NewProc("K32GetPerformanceInfo")
	bootKey        = `SYSTEM\CurrentControlSet\Control\Session Manager\Memory Management\PrefetchParameters`
)

// performance is PERFORMANCE_INFORMATION. The nine from commitTotal on count pages, and pageSize is in bytes.
type performance struct {
	size                                     uint32
	commitTotal, commitLimit, commitPeak     uintptr
	physicalTotal, physicalFree, systemCache uintptr
	kernelTotal, kernelPaged, kernelNonpaged uintptr
	pageSize                                 uintptr
	handles, processes, threads              uint32
}

// winKernel looks at Windows.
func winKernel() (kernel, error) {
	var k kernel
	var idle, sys, user windows.Filetime
	if ok, _, err := getSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&sys)), uintptr(unsafe.Pointer(&user))); ok == 0 {
		return k, fmt.Errorf("GetSystemTimes: %w", err)
	}
	k.all = ticks(sys) + ticks(user) // sys has idle in it
	k.busy = k.all - ticks(idle)

	var p performance
	p.size = uint32(unsafe.Sizeof(p))
	if ok, _, err := getPerformance.Call(uintptr(unsafe.Pointer(&p)), uintptr(p.size)); ok == 0 {
		return k, fmt.Errorf("GetPerformanceInfo: %w", err)
	}
	threads := windows.GetActiveProcessorCount(windows.ALL_PROCESSOR_GROUPS)
	if threads == 0 {
		return k, errors.New("Windows does not say how many threads it has")
	}
	page := int64(p.pageSize)
	k.total.CPU = int64(threads) * 1000
	k.total.Mem = int64(p.physicalTotal) * page
	k.used.Mem = int64(p.physicalTotal-p.physicalFree) * page
	k.total.Commit = int64(p.commitLimit) * page
	k.used.Commit = int64(p.commitTotal) * page
	return k, nil
}

func ticks(t windows.Filetime) int64 { return int64(t.HighDateTime)<<32 | int64(t.LowDateTime) }

// bootMark is another one after each restart and each sign-in. The count of starts alone is not enough: Windows may keep its kernel
// over a shutdown, but the programs of the user are gone all the same.
func bootMark() (string, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, bootKey, registry.QUERY_VALUE)
	if err != nil {
		return "", fmt.Errorf("cannot read how often Windows was started: %w", err)
	}
	defer key.Close()
	boot, _, err := key.GetIntegerValue("BootId")
	if err != nil {
		return "", fmt.Errorf("cannot read how often Windows was started: %w", err)
	}
	// The begin of TOKEN_STATISTICS is the token and then the session of the sign-in.
	var s struct {
		token, session windows.LUID
		rest           [40]byte
	}
	var n uint32
	err = windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenStatistics, (*byte)(unsafe.Pointer(&s)), uint32(unsafe.Sizeof(s)), &n)
	if err != nil {
		return "", fmt.Errorf("cannot read the session of this sign-in: %w", err)
	}
	return fmt.Sprintf("%d-%x", boot, uint64(uint32(s.session.HighPart))<<32|uint64(s.session.LowPart)), nil
}

// isVM tells whether a process stands for the virtual machine of WSL. Older systems call it vmmem, which can be that of another
// virtual machine too. That mistake is the harmless one: WSL then only counts as unclear, not as off.
func isVM(process string) bool {
	name := strings.TrimSuffix(strings.ToLower(process), ".exe")
	return name == "vmmemwsl" || name == "vmmem"
}

// vmAlive tells whether the virtual machine of WSL is there, without asking WSL.
func vmAlive() (bool, error) {
	list, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(list)
	p := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(list, &p); err == nil; err = windows.Process32Next(list, &p) {
		if isVM(windows.UTF16ToString(p.ExeFile[:])) {
			return true, nil
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return false, err
	}
	return false, nil
}
