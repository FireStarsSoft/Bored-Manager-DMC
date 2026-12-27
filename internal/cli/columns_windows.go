package cli

import (
	"io"
	"os"

	"golang.org/x/sys/windows"
)

// columns is the width of the terminal, or 0 when w is none.
func columns(w io.Writer) int {
	var i windows.ConsoleScreenBufferInfo
	if f, ok := w.(*os.File); !ok || windows.GetConsoleScreenBufferInfo(windows.Handle(f.Fd()), &i) != nil {
		return 0
	}
	return int(i.Window.Right-i.Window.Left) + 1
}
