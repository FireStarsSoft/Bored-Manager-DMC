package agentcli

import (
	"os"

	"golang.org/x/sys/windows"
)

// hide lets a terminal show nothing of what is typed, until show is called. Anything else than a terminal stays as it is.
func hide(f *os.File) (show func()) {
	h := windows.Handle(f.Fd())
	var mode uint32
	if windows.GetConsoleMode(h, &mode) != nil || windows.SetConsoleMode(h, mode&^windows.ENABLE_ECHO_INPUT) != nil {
		return func() {}
	}
	return func() { windows.SetConsoleMode(h, mode) }
}
