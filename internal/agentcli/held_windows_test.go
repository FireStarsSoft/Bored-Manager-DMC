package agentcli

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// holds takes the lock of a record, as its holder does.
func holds(t *testing.T, dir string) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(filepath.Join(dir, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
}
