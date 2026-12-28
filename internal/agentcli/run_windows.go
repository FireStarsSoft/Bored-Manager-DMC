package agentcli

import (
	"context"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/tray"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

func guarded(p *program) int {
	if len(p.Self) == 0 {
		return p.fail(codeWrong, "cannot tell where this program is")
	}
	plain := p.logger()
	say, long := plain, func() {}
	if files, _, err := places(); err == nil {
		say, long = keepShort(plain, files)
	}
	err := host.Guard(func() *exec.Cmd {
		long() // an agent that crashes writes a lot each time
		c := exec.Command(p.Self[0], append(p.Self[1:len(p.Self):len(p.Self)], work)...)
		c.Stdout, c.Stderr = p.out, p.errs
		return c
	}, host.GuardAgain, say)
	if err != nil {
		return p.fail(codeAway, "%v", err)
	}
	return codeOK
}

// mostLog is how long the log of an agent may be when it starts. A longer one is put aside, in place of the one before.
const mostLog = 1 << 20

func tooLong(path string) bool {
	i, err := os.Stat(path)
	return err == nil && i.Size() > mostLog
}

func shorten(path string) {
	if tooLong(path) {
		os.Rename(path, path+".old")
	}
}

// keepShort is record for the guard, which outlives many agents. long is for when none is there, because Windows does not move a file that
// is open: it puts a log aside that has become too long. Only one goroutine may use the two.
func keepShort(plain func(string), files host.Files) (say func(string), long func()) {
	path := tray.LogFile(files)
	shorten(path)
	now, done := opened(plain, files)
	return func(text string) { now(text) }, func() {
		if tooLong(path) {
			done()
			shorten(path)
			now, done = opened(plain, files)
		}
	}
}

// record also writes what is said into the file that Open Log in the menu of the icon opens: the task starts the agent without a terminal.
// The guard and the agent both add lines to it. When that cannot be, the agent works all the same.
func record(say func(string), files host.Files) func(string) {
	say, _ = opened(say, files)
	return say
}

// opened is record with a way to close the file.
func opened(say func(string), files host.Files) (_ func(string), done func()) {
	path := tray.LogFile(files)
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return say, func() {}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		say("there will be no log: " + err.Error())
		return say, func() {}
	}
	debug.SetCrashOutput(f, debug.CrashOptions{}) // else nobody would ever see why it has crashed
	out := log.New(f, "", log.LstdFlags)
	return func(text string) {
			say(text)
			out.Print(view.Clean(text, 1000))
		}, func() {
			debug.SetCrashOutput(nil, debug.CrashOptions{}) // it has the file open too
			f.Close()
		}
}

// beside has the icon next to the agent until ctx ends. gone waits for its end. Quit in its menu calls quit.
func (p *program) beside(ctx context.Context, quit func(), files host.Files, say func(string)) (gone func()) {
	if !p.Icon || len(p.Self) == 0 {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if tray.Keep(ctx, func() *exec.Cmd {
			c := exec.Command(p.Self[0], append(p.Self[1:len(p.Self):len(p.Self)], "tray", "--"+pipeFlag)...)
			tray.Apart(c)
			return c
		}, say) {
			say("the user has said Quit")
			quit()
		}
	}()
	return func() { <-done }
}
