package host

import "golang.org/x/sys/windows"

// Worker is the process of the agent that writes this status, or 0. What is to outlive a connection of ssh is started as its child.
func Worker(status string) int {
	s, _, err := ReadStatus(status)
	if err != nil || s.PID <= 0 {
		return 0
	}
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(s.PID))
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(p)
	var made, ended, kernel, user windows.Filetime
	if windows.GetProcessTimes(p, &made, &ended, &kernel, &user) != nil || ended != (windows.Filetime{}) {
		return 0
	}
	if made.Nanoseconds() > s.At.UnixNano() { // Windows gives the number of an ended process to another one
		return 0
	}
	return s.PID
}
