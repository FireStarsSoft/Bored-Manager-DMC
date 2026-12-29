package read

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// Here returns the reader of Windows itself.
func Here(o Options) (Reader, error) {
	if o.Disk == "" {
		o.Disk = `C:\`
	}
	boot, err := bootMark()
	if err != nil {
		return nil, err
	}
	return &win{disk: disk{path: o.Disk, room: room}, drives: newDrives(o, lookAt, kindOf), boot: boot, jobs: o.Jobs}, nil
}

// WSL returns the reader of the virtual machine that all distributions share. It does not have to run now. Disk is a path inside
// the distribution; without one it is where Docker Desktop keeps its data.
func WSL(o Options) (Reader, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	return newVM(o, vm{
		exe:    filepath.Join(dir, "wsl.exe"),
		hide:   hide,
		alive:  vmAlive,
		now:    time.Now,
		docker: newDocker(dialPipe),
	})
}

// InWSL tells whether this is a distribution of WSL.
func InWSL() bool { return false }

// win reads Windows. The containers belong to the virtual machine of WSL, so it says nothing about Docker.
type win struct {
	disk   disk
	drives *drives // nil: there is only disk
	boot   string
	jobs   func() []string // see Options.Jobs
	meter  meter
}

func (w *win) Read(ctx context.Context, _ bool) (Round, error) {
	if err := ctx.Err(); err != nil {
		return Round{}, err
	}
	k, err := winKernel()
	if err == nil {
		k.boot = w.boot
		err = k.room(ctx, &w.disk, w.drives)
	}
	if err == nil && w.jobs != nil {
		k.units = jobs(w.jobs())
	}
	if err != nil {
		w.meter = meter{}
		return Round{}, err
	}
	return w.meter.round(k, time.Now())
}

func (w *win) Limit(context.Context, string, view.Amount) error {
	return errors.New("Windows itself has no containers")
}

func (w *win) Killed(context.Context, string) bool { return false }

func (w *win) Close() error { return nil }

func room(path string) (free, size int64, err error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var forMe, all uint64
	err = windows.GetDiskFreeSpaceEx(p, &forMe, &all, nil)
	return int64(forMe), int64(all), err
}

// hide keeps a program that is started away from the console: no window, and no Ctrl-C.
func hide(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
