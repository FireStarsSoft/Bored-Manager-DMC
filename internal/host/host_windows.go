package host

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

// onlyAgent claims to be the agent of this computer. The boot mark of Windows has the session of the user in it, so an agent in another
// session, or with the rights of an administrator, which are a session of their own, gives another mark: every job would end as lost.
func onlyAgent(name string) (free func(), err error) {
	if windows.GetCurrentProcessToken().IsElevated() {
		return nil, errors.New("the agent must not run as administrator: start it as a normal user")
	}
	sid, err := windows.CreateWellKnownSid(windows.WinInteractiveSid)
	if err != nil {
		return nil, err
	}
	if here, err := windows.Token(0).IsMember(sid); err != nil || !here {
		return nil, errors.New("the agent has to run in the session of the desktop, not as a service or over ssh: start it when you have signed in")
	}
	return claim(name)
}

// claim takes a mutex that ends with this process, however that ends.
func claim(name string) (free func(), err error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	m, err := windows.CreateMutex(nil, false, p)
	switch {
	case errors.Is(err, windows.ERROR_ALREADY_EXISTS), errors.Is(err, windows.ERROR_ACCESS_DENIED): // denied: that of another user
		if m != 0 {
			windows.CloseHandle(m)
		}
		return nil, errors.New("another agent runs on this computer already, and there can be only one. This one ends")
	case err != nil:
		return nil, fmt.Errorf("cannot see whether another agent runs: %w", err)
	}
	return func() { windows.CloseHandle(m) }, nil
}
