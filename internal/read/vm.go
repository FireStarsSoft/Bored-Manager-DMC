package read

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// vmMost is how long wsl.exe may take for one thing, also when the caller sets no time.
const vmMost = 10 * time.Second

// offEvery is how often wsl.exe is asked while WSL is off, as long as there is no virtual machine either.
const offEvery = 30 * time.Second

// vm reads the virtual machine of WSL from Windows, through one program that stays inside it. Starting that program could start WSL,
// so before each time it looks whether everything is there already. Nothing in this file is only for Windows: the tests give
// another program for wsl.exe.
type vm struct {
	o      Options
	exe    string               // wsl.exe
	hide   func(*exec.Cmd)      // from the console
	alive  func() (bool, error) // the virtual machine, without asking wsl.exe
	now    func() time.Time
	docker *docker

	inside *inside // nil: not started
	meter  meter
	silent time.Time // since when Docker does not answer; zero: it does
	off    int       // how often in a row wsl.exe was asked and WSL was off
	asked  time.Time // when that was the last time
	failed error     // why the program inside could not be started then, or could not look even once; nil also when WSL was off
}

// The words for what is only off. An agent reports them as a trouble like others.
const (
	dockerOff = "Docker Desktop is not running"
	distroOff = "the distribution %s is not running, only %s"
	noneRuns  = "no distribution of WSL is running"
)

var offWords = regexp.MustCompile(dockerOff + `|` + fmt.Sprintf(distroOff, `\S+`, "") + `|` + noneRuns)

// SaysOff tells whether the trouble that an agent reports for a WSL is only that WSL or Docker Desktop is off.
func SaysOff(why string) bool { return offWords.MatchString(why) }

var distroName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func newVM(o Options, v vm) (*vm, error) {
	if !distroName.MatchString(o.Distro) {
		return nil, fmt.Errorf("%q is no name of a distribution of WSL", o.Distro)
	}
	if o.Disk != "" && (o.Disk[0] != '/' || strings.ContainsAny(o.Disk, "\r\n\x00")) {
		return nil, fmt.Errorf("the disk %q has to be a path inside the distribution, such as /", o.Disk)
	}
	v.o = o
	return &v, nil
}

func (v *vm) Read(ctx context.Context, fresh bool) (Round, error) {
	begun := v.inside == nil
	if begun {
		if err := v.open(ctx); err != nil {
			return Round{}, err
		}
	}
	k, err := v.look(ctx)
	if err != nil {
		if v.Close(); begun && ctx.Err() == nil {
			v.failed, v.asked = err, v.now() // it starts, but it is of no use: open waits as when it does not start
		}
		return Round{}, err
	}
	r, err := v.meter.round(k, v.now())
	if err != nil {
		return Round{}, err // the first one
	}
	if v.docker.name(ctx, &r, v.now(), fresh); ctx.Err() != nil {
		v.Close()
		return Round{}, ctx.Err()
	}
	if r.NoDocker == nil {
		v.silent = time.Time{}
	} else if v.silent.IsZero() {
		v.silent = v.now()
	} else if v.now().Sub(v.silent) >= Usual-Jitter {
		// Docker Desktop may be going down. The program inside must not be what keeps the virtual machine alive.
		v.Close()
	}
	return r, nil
}

func (v *vm) look(ctx context.Context) (kernel, error) {
	ctx, cancel := context.WithTimeout(ctx, vmMost)
	defer cancel()
	lines, err := v.inside.ask(ctx)
	if err != nil {
		return kernel{}, err
	}
	return vmKernel(v.o, lines)
}

// open starts the program inside, but only when the distribution runs already and Docker answers. A very short time is left in which
// the distribution could stop in between.
func (v *vm) open(ctx context.Context) error {
	if v.failed != nil && v.now().Sub(v.asked) < Usual-Jitter {
		return v.failed // each try starts a program of Windows, so there are no more of them when rounds come faster
	}
	err := v.start(ctx)
	if v.failed = err; errors.Is(err, ErrOff) || ctx.Err() != nil {
		v.failed = nil
	}
	return err
}

func (v *vm) start(ctx context.Context) error {
	if v.off >= 2 && v.now().Sub(v.asked) < offEvery {
		if alive, err := v.alive(); err == nil && !alive {
			return ErrOff // still
		}
	}
	names, err := v.running(ctx)
	v.asked = v.now()
	if errors.Is(err, ErrOff) {
		v.off++
	} else {
		v.off = 0
	}
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, v.o.Distro) }) {
		return fmt.Errorf(distroOff, v.o.Distro, strings.Join(names, ", "))
	}
	if err := v.docker.ask(ctx); err != nil {
		return fmt.Errorf("Docker does not answer: %w", err)
	}
	v.inside, err = enter(v.command(context.Background(), "-d", v.o.Distro, "--exec", "sh", "-c", loop), v.o.Disk)
	return err
}

// running lists the distributions that run now, which starts none. ErrOff ends every job there, so an answer without any name is not
// enough for it: wsl.exe says other things in place of the names too, in the language of the user.
func (v *vm) running(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, vmMost)
	defer cancel()
	out, err := v.command(ctx, "-l", "--running", "--quiet").Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("wsl.exe does not answer: %w", ctx.Err())
	}
	if exit := (*exec.ExitError)(nil); err != nil && !errors.As(err, &exit) {
		return nil, err
	}
	if bytes.IndexByte(out, 0) >= 0 { // an old one writes UTF-16 all the same: there may be names in it
		return nil, errors.New("cannot understand what wsl.exe writes, it may be too old")
	}
	var names []string
	for line := range strings.Lines(string(out)) {
		if line = strings.TrimSpace(line); distroName.MatchString(line) {
			names = append(names, line)
		}
	}
	if len(names) > 0 {
		return names, nil
	}
	if strings.Contains(string(out), "Wsl/") { // the code of an error, in every language
		return nil, fmt.Errorf("wsl.exe says: %s", view.Clean(string(out), 300))
	}
	alive, err := v.alive()
	if err != nil {
		return nil, fmt.Errorf("cannot see whether WSL is running: %w", err)
	}
	if alive {
		return nil, errors.New(noneRuns + ", but its virtual machine still is")
	}
	return nil, ErrOff
}

func (v *vm) command(ctx context.Context, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, v.exe, args...)
	c.Env = append(os.Environ(), "WSL_UTF8=1") // otherwise it writes UTF-16
	c.WaitDelay = time.Second
	v.hide(c)
	return c
}

func (v *vm) Limit(ctx context.Context, id string, to view.Amount) error {
	if v.inside == nil {
		return errors.New("the virtual machine of WSL is not being read now")
	}
	return v.docker.limit(ctx, id, to)
}

func (v *vm) Killed(ctx context.Context, id string) bool { return v.docker.killed(ctx, id) }

// Close ends the program inside. The next Read begins anew.
func (v *vm) Close() error {
	if v.inside != nil {
		v.inside.close()
	}
	v.inside, v.meter, v.silent, v.docker.asked = nil, meter{}, time.Time{}, time.Time{}
	return nil
}
