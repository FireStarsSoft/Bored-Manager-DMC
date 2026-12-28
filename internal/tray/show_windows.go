package tray

import (
	"errors"
	"io"
	"os"
	"time"

	"golang.org/x/sys/windows"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// onlyIcon is the name of the claim to be the only icon of this user in this session.
const onlyIcon = `Local\dmc-agent-tray`

const (
	firstWait = 10 * time.Second // for the first status of an agent that has just started
	endWait   = 2 * time.Second  // for the window to close, before the process ends without it
)

// Show has the icon of the agent that has started this process, until the pipe from it breaks. It returns the exit code: QuitCode when the
// user wants the agent to end too.
func Show(o Options, pipe io.Reader) int {
	if procSetProcessDpiAwareness.Find() == nil { // else Windows would make a small picture larger, and blur it
		procSetProcessDpiAwareness.Call(perMonitor2)
	}
	return appear(o, realHands(o), realScreen(), pipe, onlyIcon, os.Exit)
}

func appear(o Options, h hands, s screen, pipe io.Reader, name string, exit func(int)) int {
	over := make(chan struct{})
	go func() {
		io.Copy(io.Discard, pipe)
		close(over)
	}()
	free := claim(name, over)
	if free == nil {
		return 0
	}
	defer free()
	m := newModel(o, h)
	// Before the first status the icon could only say something wrong.
	for end := time.Now().Add(firstWait); time.Now().Before(end); {
		if m.look(); m.now().Status != nil {
			break
		}
		select {
		case <-over:
			return 0
		case <-time.After(looks / 10):
		}
	}
	go m.ask(0) // it may take long, and the icon must not wait for it
	f := &face{m: m, screen: s}
	done := make(chan struct{})
	defer close(done)
	err := f.show(func(post func(uint32)) {
		post(msgLook)
		go func() {
			tick := time.NewTicker(looks)
			defer tick.Stop()
			for {
				select {
				case <-tick.C:
					m.look()
					post(msgLook)
				case <-done:
					return
				case <-over:
					post(msgEnd)
					select {
					case <-done:
					case <-time.After(endWait):
						exit(0)
					}
					return
				}
			}
		}()
	})
	switch {
	case err != nil:
		o.Say(err.Error())
		return 1
	case f.quit:
		return QuitCode
	}
	return 0
}

// claim waits until this process is the only icon, or gives nil when over comes first. The claim ends with the process, however that ends.
func claim(name string, over <-chan struct{}) (free func()) {
	for {
		h, err := windows.CreateMutex(nil, false, text(name))
		if err == nil {
			return func() { windows.CloseHandle(h) }
		}
		if h != 0 {
			windows.CloseHandle(h)
		}
		select {
		case <-over:
			return nil
		case <-time.After(looks / 4):
		}
	}
}

// Call is dmc-agent tray as somebody types it. On Windows the agent has its icon with it, so this starts the agent, as its task does. say
// prints what was done; the error is why nothing was. The task is started also when there is a new status: the guard may have been killed just
// now. While the agent runs, Windows does not start it a second time.
func Call(o Options, say func(string)) error { return call(o, schtasks, say) }

func call(o Options, tasks scheduler, say func(string)) error {
	_, _, before := host.ReadStatus(o.Files.Status)
	on, there := tasks.enabled(agentTask)
	if !there {
		return errors.New("this user has no task " + agentTask + " that starts the agent with its icon. dmc-agent install makes it")
	}
	if !on {
		if err := tasks.set(true); err != nil {
			return err
		}
		say("Start at Sign-In was off. It is on again.")
	}
	if _, err := tasks("/run", "/tn", agentTask); err != nil {
		return err
	}
	if !errors.Is(before, host.ErrNotRunning) {
		say("If the agent still runs, it goes on. If not, it starts now, with its icon. When no icon comes, sign out and in again.")
		return nil
	}
	say("The agent starts, and its icon comes with it.")
	return nil
}
