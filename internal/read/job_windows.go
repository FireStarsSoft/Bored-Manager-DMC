package read

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	openJobObject  = kernel32.NewProc("OpenJobObjectW")
	queryJobObject = kernel32.NewProc("QueryInformationJobObject")
)

// jobs reads the job objects with these names, as if each were the unit of systemd that it is on Linux. One that is not there, or that does
// not say what it uses, is left out: nobody knows is another answer than nothing.
//
// A handle that stays open here would keep the processes alive when their holder has died, so each is closed before the next is opened.
// When this program ends in between, Windows closes it.
func jobs(names []string) map[string]group {
	list := map[string]group{}
	in := map[string][]uintptr{}
	for _, name := range names {
		if g, ids, err := job(name); err == nil && len(ids) > 0 {
			list[name], in[name] = g, ids
		}
	}
	if len(list) == 0 {
		return nil
	}
	mem, err := memory()
	if err != nil {
		return nil
	}
	for name, ids := range in {
		g := list[name]
		for _, id := range ids {
			g.mem += mem[id]
		}
		list[name] = g
	}
	return list
}

// job is what one job object says: the time on a processor of all that has ever run in it, and what runs in it now.
func job(name string) (g group, ids []uintptr, err error) {
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return g, nil, err
	}
	const query = 4 // JOB_OBJECT_QUERY
	h, _, err := openJobObject.Call(query, 0, uintptr(unsafe.Pointer(n)))
	if h == 0 {
		return g, nil, err
	}
	defer windows.CloseHandle(windows.Handle(h))
	var a struct { // JOBOBJECT_BASIC_ACCOUNTING_INFORMATION. The times count 100 ns
		user, kernel, periodUser, periodKernel int64
		faults, all, active, ended             uint32
	}
	// Not windows.QueryInformationJobObject: it takes a mere number, so Go could move a to another place before Windows writes there. In this
	// form a stays where it is.
	if ok, _, err := queryJobObject.Call(h, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&a)), unsafe.Sizeof(a), 0); ok == 0 {
		return g, nil, err
	}
	g.cpu = (a.user + a.kernel) / 10
	for n := 256; ; n *= 4 {
		// JOBOBJECT_BASIC_PROCESS_ID_LIST: two counts of 32 bits, then the IDs. It is on no stack, because its size is not known before.
		b := make([]uintptr, 1+n)
		err := windows.QueryInformationJobObject(windows.Handle(h), windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&b[0])), uint32(uintptr(len(b))*unsafe.Sizeof(b[0])), nil)
		if errors.Is(err, windows.ERROR_MORE_DATA) && n < 1<<20 {
			continue
		}
		if err != nil {
			return g, nil, err
		}
		return g, b[1:][:(*[2]uint32)(unsafe.Pointer(&b[0]))[1]], nil
	}
}

// memory returns for each process the memory that it alone uses. What it shares with others counts for the computer once, so it is not in
// here: too little stays with the load from outside, too much would hide some of it.
func memory() (map[uintptr]int64, error) {
	b := make([]uint64, 1<<17) // 1 MiB, in the alignment of the structure
	for range 8 {
		size, need := uint32(len(b)*8), uint32(0)
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&b[0]), size, &need)
		if errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) || errors.Is(err, windows.STATUS_BUFFER_TOO_SMALL) {
			b = make([]uint64, (max(need, size)+max(need, size)/4)/8+1) // some more: processes start meanwhile
			continue
		}
		if err != nil {
			return nil, err
		}
		mem := map[uintptr]int64{}
		for at := uint32(0); at+uint32(unsafe.Sizeof(windows.SYSTEM_PROCESS_INFORMATION{})) <= size; {
			p := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Add(unsafe.Pointer(&b[0]), at))
			mem[p.UniqueProcessID] = p.WorkingSetPrivateSize
			if p.NextEntryOffset == 0 {
				break
			}
			at += p.NextEntryOffset
		}
		return mem, nil
	}
	return nil, windows.STATUS_INFO_LENGTH_MISMATCH
}
