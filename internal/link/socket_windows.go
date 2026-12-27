package link

import (
	"io/fs"
	"os"

	"golang.org/x/sys/windows"
)

const refused = windows.WSAECONNREFUSED

// socketDir is only for tests: the controller runs on Linux.
func socketDir() (string, error) { return os.UserCacheDir() }

// private trusts the folders of the user: Windows has no mode, and gives them to nobody else.
func private(string, fs.FileInfo) error { return nil }
