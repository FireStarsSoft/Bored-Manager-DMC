package read

import (
	"regexp"
	"slices"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

func TestWindows(t *testing.T) {
	a, err := bootMark()
	if err != nil || !regexp.MustCompile(`^[1-9][0-9]*-[1-9a-f][0-9a-f]*$`).MatchString(a) {
		t.Errorf("boot %q: %v", a, err)
	}
	if b, _ := bootMark(); b != a {
		t.Errorf("boot %q, and then %q", a, b)
	}
	if InWSL() {
		t.Error("Windows is inside WSL")
	}
	r, err := Here(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Limit(t.Context(), id("a"), view.Amount{CPU: 1000}) == nil {
		t.Error("Windows takes a limit")
	}
	// The two ways to see whether WSL runs have to agree, or its jobs would end by mistake.
	w, err := WSL(Options{Distro: "docker-desktop"})
	if err != nil {
		t.Fatal(err)
	}
	names, _ := w.(*vm).running(t.Context())
	if alive, err := vmAlive(); err != nil || len(names) > 0 && !alive {
		t.Errorf("%q run, but the virtual machine is there: %v, %v", names, alive, err)
	}
}

func TestProcessOfTheVirtualMachine(t *testing.T) {
	for name, want := range map[string]bool{"vmmemWSL": true, "vmmem": true, "Vmmem.exe": true, "wsl.exe": false, "vmmemOther": false, "": false} {
		if isVM(name) != want {
			t.Errorf("%q: %v", name, !want)
		}
	}
}

// The programs that dmc starts are not in the console of the user.
func TestHide(t *testing.T) {
	w, err := WSL(Options{Distro: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	c := w.(*vm).command(t.Context(), "-l")
	if c.SysProcAttr == nil || c.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 || !slices.Contains(c.Env, "WSL_UTF8=1") {
		t.Errorf("%+v", c.SysProcAttr)
	}
}
