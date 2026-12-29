package link

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	getProcessHandleCount = kernel32.NewProc("GetProcessHandleCount")
	getHandleInformation  = kernel32.NewProc("GetHandleInformation")
)

func handles(t *testing.T) int {
	t.Helper()
	var n uint32
	if ok, _, err := getProcessHandleCount.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&n))); ok == 0 {
		t.Fatal(err)
	}
	return int(n)
}

// With the size that a pipe has otherwise the ssh of Git takes in only a part of what the network brings.
func TestThePipesAreWide(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := start(self, []string{"stand-in", "echo"})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for name, end := range map[string]any{"stdin": p.Writer, "stdout": p.Reader} {
		h := windows.Handle(end.(*os.File).Fd())
		var out, in, flags uint32
		if err := windows.GetNamedPipeInfo(h, nil, &out, &in, nil); err != nil {
			t.Fatal(err)
		}
		if max(out, in) < 1<<20 {
			t.Errorf("%s holds %d and %d bytes", name, out, in)
		}
		if ok, _, err := getHandleInformation.Call(uintptr(h), uintptr(unsafe.Pointer(&flags))); ok == 0 || flags&windows.HANDLE_FLAG_INHERIT != 0 {
			t.Errorf("another program that is started can get this end of %s: %v", name, err)
		}
	}
}

// Neither a program that does not start nor one that has ended leaves an end of a pipe here.
func TestNoHandleIsLeft(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	none := filepath.Join(t.TempDir(), "none.exe")
	const times = 30
	for what, try := range map[string]func(){
		"it does not start": func() {
			if _, err := startAs(exec.Command(none), true); err == nil {
				t.Fatal("a program that is not there starts")
			}
		},
		"it ends": func() {
			p, err := startAs(exec.Command(self, "stand-in", "echo"), true)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
		},
	} {
		try() // what is loaded once does not count
		before := handles(t)
		for range times {
			try()
		}
		if more := handles(t) - before; more >= times/3 {
			t.Errorf("%s: %d times leave %d handles", what, times, more)
		}
	}
}
