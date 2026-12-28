package tray

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// The tasks of this user: the agent, and the SSH server for jobs, which only a computer with jobs has.
const (
	agentTask  = "dmc-agent"
	serverTask = "dmc-ssh"
)

// LogFile is where an agent on Windows writes what it says. On Linux the journal has it.
func LogFile(files host.Files) string { return filepath.Join(filepath.Dir(files.Status), "agent.log") }

// scheduler runs schtasks. A test has its own.
type scheduler func(words ...string) (string, error)

func schtasks(words ...string) (string, error) {
	return command(filepath.Join(system(), "schtasks.exe"), words...)
}

func system() string {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return `C:\Windows\System32`
	}
	return dir
}

// enabled tells whether a task runs when its time comes. there: it exists. What schtasks prints begins with the words that it is UTF-16, and
// is in the code page of the terminal. All that is looked for has only letters that are the same everywhere.
func (s scheduler) enabled(task string) (on, there bool) {
	out, err := s("/query", "/tn", task, "/xml")
	if err != nil {
		return false, false
	}
	_, settings, _ := strings.Cut(strings.ReplaceAll(out, "\x00", ""), "<Settings>") // a trigger has an Enabled of its own
	settings, _, _ = strings.Cut(settings, "</Settings>")
	_, value, said := strings.Cut(settings, "<Enabled>")
	return !said || !strings.HasPrefix(strings.TrimSpace(value), "false"), true
}

func (s scheduler) signIn() *bool {
	on, there := s.enabled(agentTask)
	if !there {
		return nil
	}
	return &on
}

// set turns both tasks on or off. What runs goes on.
func (s scheduler) set(on bool) error {
	word := "/disable"
	if on {
		word = "/enable"
	}
	var all []error
	for _, task := range []string{agentTask, serverTask} {
		is, there := s.enabled(task)
		if !there && task == serverTask || there && is == on {
			continue
		}
		if _, err := s("/change", "/tn", task, word); err != nil {
			all = append(all, fmt.Errorf("the task %s: %w", task, err))
		}
	}
	return errors.Join(all...)
}

func realHands(o Options) hands { return handsWith(o, schtasks, openConsole, openFile) }

func handsWith(o Options, tasks scheduler, console func(program string, show uint16, words ...string) error, file func(path string) error) hands {
	return hands{
		agent: agent(o.Self), signIn: tasks.signIn, setSignIn: tasks.set,
		offers: func(s *Seen) {
			s.Log = exists(LogFile(o.Files))
			s.Overview = findDmc() != "" && exists(clientFile())
		},
		open: func(a Action) error {
			if a == Overview {
				return console(findDmc(), windows.SW_SHOWNORMAL, "screen")
			}
			return file(LogFile(o.Files))
		},
	}
}

// findDmc finds the program dmc of this user, or "".
func findDmc() string {
	if path, err := exec.LookPath("dmc"); err == nil {
		return path
	}
	if home, err := os.UserHomeDir(); err == nil {
		if path := filepath.Join(home, ".local", "bin", "dmc.exe"); exists(path) {
			return path
		}
	}
	return ""
}

// clientFile is the one in which dmc finds its controller.
func clientFile() string {
	if path := os.Getenv("DMC_CONFIG"); path != "" {
		return path
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "dmc", "client.toml")
}

// openFile opens it with the program that this user has for such files.
func openFile(path string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED) == nil { // some of those programs are started that way
		defer windows.CoUninitialize()
	}
	return windows.ShellExecute(0, text("open"), text(path), nil, text(filepath.Dir(path)), windows.SW_SHOWNORMAL)
}

// openConsole starts a program in a window of its own. os/exec would give it the null device to read from in place of that window.
func openConsole(program string, show uint16, words ...string) error {
	if program == "" {
		return errors.New("dmc is not there any more")
	}
	home, _ := os.UserHomeDir()
	s := windows.StartupInfo{Flags: windows.STARTF_USESHOWWINDOW, ShowWindow: show, Title: text("dmc")}
	s.Cb = uint32(unsafe.Sizeof(s))
	var p windows.ProcessInformation
	line := windows.ComposeCommandLine(append([]string{program}, words...))
	if err := windows.CreateProcess(text(program), text(line), nil, nil, false, windows.CREATE_NEW_CONSOLE, nil, text(home), &s, &p); err != nil {
		return fmt.Errorf("cannot start %s: %w", program, err)
	}
	windows.CloseHandle(p.Thread)
	return windows.CloseHandle(p.Process)
}

// apart keeps a command from opening a window.
func apart(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

// Apart makes a program an icon that has nothing of the terminal of its agent.
func Apart(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
}

func shown(program string) string { return program }
