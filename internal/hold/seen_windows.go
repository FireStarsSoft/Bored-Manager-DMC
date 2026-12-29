package hold

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// heldFile tells whether somebody has a lock. It lets everybody else in while it looks, and never makes the file.
func heldFile(path string) (bool, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	switch {
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION):
		return true, nil
	case err != nil:
		return false, err
	}
	windows.CloseHandle(h)
	return false, nil
}

var openJobObject = windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenJobObjectW")

// lives asks for the job object of a command. The holder has it open until nothing of the command runs any more, and when the holder dies
// Windows closes it. It is on no drive.
func lives(unit string) (works, known bool) {
	name, err := windows.UTF16PtrFromString(unit)
	if err != nil {
		return false, false
	}
	const query = 4 // JOB_OBJECT_QUERY
	h, _, err := openJobObject.Call(query, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return false, errors.Is(err, windows.ERROR_FILE_NOT_FOUND)
	}
	defer windows.CloseHandle(windows.Handle(h)) // at once: an open handle would keep the processes alive when their holder dies
	ids, err := (&group{job: windows.Handle(h)}).pids()
	return len(ids) > 0, err == nil
}
