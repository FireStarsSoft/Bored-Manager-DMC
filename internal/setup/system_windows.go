package setup

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
)

// inOwnUnit: an update is typed at the computer or in a window of it, so the session does not end with the agent.
const inOwnUnit = false

const kindOfService = "a task of Windows"

// Files are those of the agent that is installed here. On Windows they lie in one place.
func Files(files host.Files, _ string) host.Files { return files }

func (s *setup) folder() string { return filepath.Dir(s.Files.Config) }
func (s *setup) target() string { return filepath.Join(s.folder(), "dmc-agent.exe") }

func stagedName(target string) string { return strings.TrimSuffix(target, ".exe") + ".new.exe" }

func beforeName(target string, n int) string {
	base := strings.TrimSuffix(target, ".exe") + ".before"
	if n > 0 {
		base += fmt.Sprintf("-%d", n+1)
	}
	return base + ".exe"
}

func (s *setup) asService() string {
	return ", and starts when " + s.short() + " signs in"
}
func (s *setup) service() string { return "the task dmc-agent (starts at sign-in)" }

// plainPath finds the paths that mean the same in every shell, and quoteMark all that PowerShell takes for a single quote.
var (
	plainPath = regexp.MustCompile(`^[\pL\pN_:/\\.~+-]+$`)
	quoteMark = regexp.MustCompile(`['\x{2018}-\x{201B}]`)
)

// Typed is what somebody types here for the dmc-agent at a path. Its words come behind that. PATH stays as it is, so it is the whole path. cmd
// and PowerShell start a path with a space in it in different ways, and nobody knows which of them is in use: both take this from another
// PowerShell, which puts the words behind the path by itself.
//
// No form is known that both take when a path has a $, a backtick or a curly double quote, which PowerShell reads, or the name of a variable
// between two %, which cmd reads. Then the line does not work in that one.
func Typed(program string) string {
	switch {
	case program == "":
		return agentName
	case plainPath.MatchString(program):
		return program
	}
	return `powershell -NoProfile -Command "& '` + quoteMark.ReplaceAllString(program, "$0$0") + `'"`
}

// ---- tasks ----

// ofWindows is the whole path of a program of Windows: in PATH another one with its name can stand before it.
func ofWindows(name string) string {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		dir = `C:\Windows\System32`
	}
	return filepath.Join(dir, name)
}

func conhost() string { return ofWindows("conhost.exe") }

func (s *setup) schtasks(ctx context.Context, args ...string) (string, error) {
	return s.System.Run(ctx, ofWindows("schtasks.exe"), args...)
}

// starts is what a task of dmc-agent starts. conhost gives a console program a console without a window.
func (s *setup) starts(name string) (command, arguments string) {
	if name == serverName {
		o := s.openssh()
		return conhost(), fmt.Sprintf(`--headless "%s" -D -f "%s" -E "%s"`, o.program("sshd.exe"), o.config, o.log)
	}
	return conhost(), fmt.Sprintf(`--headless "%s" run`, s.target())
}

func (s *setup) wanted(name string) string {
	command, arguments := s.starts(name)
	about := "dmc-agent: measures this computer for its controller"
	if name == serverName {
		about = "The SSH server for jobs of dmc-agent. It listens only on this computer itself"
	}
	return taskText(about, s.sid(), command, arguments)
}

func (s *setup) sid() string {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return s.user
	}
	return u.User.Sid.String()
}

// noTask is how schtasks ends when there is no such task: the number of "file not found", and the same in every language.
const noTask = 0x80070002

// defined looks for a task. An error means that nobody knows, and never that there is none.
func (s *setup) defined(ctx context.Context, name string) (d defined, err error) {
	out, err := s.schtasks(ctx, "/query", "/tn", name, "/xml", "/hresult")
	var ended interface{ ExitCode() int }
	switch {
	case ctx.Err() != nil:
		return d, errStopped
	case errors.As(err, &ended) && uint32(ended.ExitCode()) == noTask:
		return d, nil
	case err != nil:
		return d, err
	}
	d.text, d.there = out, true
	// schtasks prints in the code page of the terminal, which may not have the letters of a name. The file has them.
	if b, err := os.ReadFile(filepath.Join(s.System.Root+filepath.Dir(conhost()), "Tasks", name)); err == nil && len(b) > 2 {
		wide := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			wide = append(wide, binary.LittleEndian.Uint16(b[i:]))
		}
		d.text = string(utf16.Decode(wide))
	}
	t, err := readTask(d.text)
	command, arguments := s.starts(name)
	ours := map[string]string{agentName: `\dmc-agent\dmc-agent.exe`, serverName: `\dmc-agent\openssh\`}[name]
	if err != nil || !strings.Contains(strings.ToLower(t.Exec.Arguments), ours) {
		d.other = cmp.Or(strings.TrimSpace(t.Exec.Command+" "+t.Exec.Arguments), "unknown")
		return d, nil
	}
	if !strings.EqualFold(t.Principal.UserID, s.sid()) {
		d.other = t.Exec.Command + " " + t.Exec.Arguments + ", for another account"
		return d, nil
	}
	d.right, d.off = t.right(command, arguments), strings.EqualFold(t.Settings.Enabled, "false")
	return d, nil
}

// ---- Start at Sign-In ----

// turnedOff names the tasks that do not start at the sign-in. The menu of the icon turns both off together, and they are turned on together.
func turnedOff(agent, server defined) (names []string) {
	if agent.off {
		names = append(names, agentName)
	}
	if server.off {
		names = append(names, serverName)
	}
	return names
}

// off is turnedOff for the agent that was seen just now.
func (s *setup) off(ctx context.Context, agent defined) ([]string, error) {
	server, err := s.defined(ctx, serverName)
	if err != nil && !errors.Is(err, errStopped) {
		err = fmt.Errorf("cannot see whether there is %s with the name %s: %w", kindOfService, serverName, err)
	}
	return turnedOff(agent, server), err
}

// turnOn lets these tasks start at the sign-in again, all of them or none. undo turns them off.
func (s *setup) turnOn(ctx context.Context, off []string) (undo func() error, err error) {
	still := context.WithoutCancel(ctx)
	var back steps
	undo = func() error {
		if left := back.take(); len(left) > 0 {
			return errors.New(strings.Join(left, "; "))
		}
		return nil
	}
	for _, name := range off {
		if _, err := s.schtasks(ctx, "/change", "/tn", name, "/enable"); err != nil {
			err = fmt.Errorf("Start at Sign-In cannot be turned on for the task %s: %w", name, err)
			if left := back.take(); len(left) > 0 {
				err = fmt.Errorf("%w. %s", err, notUndone(left))
			}
			return nil, err
		}
		back = append(back, func() error { return s.turnOff(still, name) })
	}
	return undo, nil
}

func (s *setup) turnOff(ctx context.Context, name string) error {
	if _, err := s.schtasks(ctx, "/change", "/tn", name, "/disable"); err != nil {
		return fmt.Errorf("the task %s starts at the sign-in now, and could not be turned off again: %w. To turn it off: schtasks /change /tn %s /disable", name, err, name)
	}
	return nil
}

// serveAgain starts the SSH server for jobs when its task was off and it does not run: the agent could not do that. When it does not come, the
// look at the parts says so. undo ends it again; nil: it was not started.
func (s *setup) serveAgain(ctx context.Context, off []string) (undo func()) {
	b, _ := os.ReadFile(s.openssh().config)
	port := configPort(string(b))
	if !slices.Contains(off, serverName) || port == 0 || greets(port) || s.start(ctx, serverName) != nil {
		return nil
	}
	s.serverAnswers(ctx)
	return func() { s.stop(context.WithoutCancel(ctx), serverName) }
}

// serverAnswers waits until the SSH server for jobs does, and tells whether it has.
func (s *setup) serverAnswers(ctx context.Context) bool {
	b, _ := os.ReadFile(s.openssh().config)
	port := configPort(string(b))
	for end := time.Now().Add(s.Waits.Server); port != 0; time.Sleep(lookAgain) {
		if greets(port) {
			return true
		}
		if time.Now().After(end) || ctx.Err() != nil {
			break
		}
	}
	return false
}

// define registers the task, and removes it when the text is empty.
func (s *setup) define(ctx context.Context, name, text string) error {
	if text == "" {
		_, err := s.schtasks(ctx, "/delete", "/tn", name, "/f")
		return err
	}
	if err := os.MkdirAll(s.folder(), 0o700); err != nil {
		return err
	}
	path := filepath.Join(s.folder(), name+".task.xml")
	defer os.Remove(path)
	b := []byte{0xff, 0xfe}
	for _, c := range utf16.Encode([]rune(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n"))) {
		b = binary.LittleEndian.AppendUint16(b, c)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return err
	}
	_, err := s.schtasks(ctx, "/create", "/tn", name, "/xml", path, "/f")
	return err
}

func (s *setup) start(ctx context.Context, name string) error {
	if d, err := s.defined(ctx, name); err == nil && d.off { // Windows starts no task that is off, and what was started goes on
		if _, err := s.schtasks(ctx, "/change", "/tn", name, "/enable"); err != nil {
			return err
		}
		defer func() {
			if err := s.turnOff(context.WithoutCancel(ctx), name); err != nil {
				s.say("Start at Sign-In was off: %v", err)
			}
		}()
	}
	_, err := s.schtasks(ctx, "/run", "/tn", name)
	return err
}

// These are for somebody who has to do it by hand.
func startByHand(name string) string             { return "schtasks /run /tn " + name }
func (s *setup) removeByHand(name string) string { return "schtasks /delete /tn " + name }

// ownGroup keeps a Ctrl-C in this window away from a command.
func ownGroup() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

// stop ends a task of dmc-agent, and what it has started: the task scheduler ends only the first program of the chain. There is no error: the
// file of a program that goes on cannot be removed, and that says it.
func (s *setup) stop(ctx context.Context, name string) error {
	s.schtasks(ctx, "/end", "/tn", name)
	if name == serverName {
		server := s.openssh().server()
		end(func(p process) bool { return server(p.path) }) // the sessions have programs of their own, and go on
		return nil
	}
	inside, target := within(s.folder()), filepath.Base(s.target())
	ours := func(p process) bool { rest, _ := inside(p.path); return rest == target && !p.job() }
	icon := func(p process) bool { return ours(p) && p.is(wordIcon) }
	end(func(p process) bool { return ours(p) && !icon(p) })
	// The icon goes by itself when its agent has gone. One that is ended by force leaves its picture on the screen.
	for until := time.Now().Add(iconMost); (s.gone == nil || !s.gone()) && slices.ContainsFunc(processes(), icon) && time.Now().Before(until); {
		time.Sleep(lookAgain)
	}
	end(ours)
	return nil
}

// iconMost is how long the icon may take to go. Only a test changes it.
var iconMost = 5 * time.Second

// The icon belongs to the agent here, which starts it and ends it.
func (s *setup) signIn() ([]string, func(), string) { return nil, func() {}, "" }
func (s *setup) endIcon() (again func() error)      { return nil }

// ---- what goes with dmc-agent uninstall ----

func (s *setup) services() []string { return []string{agentName, serverName} }

func (s *setup) belongings() (files, others []string) { return []string{s.folder()}, nil }

// atWork tells whether a task of dmc-agent has something that runs.
func (s *setup) atWork(name string) bool {
	if name == serverName {
		server := s.openssh().server()
		return slices.ContainsFunc(processes(), func(p process) bool { return server(p.path) })
	}
	return s.agentWorks()
}

// away says why the drive of a folder that is not there is not there either; empty: it is. at is the folder in which the drive was mounted, or
// empty when it has a letter.
func (s *setup) away(folder, at string) string {
	_, err := os.Stat(filepath.VolumeName(folder) + `\`)
	if at != "" {
		p, wrong := windows.UTF16PtrFromString(strings.TrimSuffix(at, `\`) + `\`)
		if err = wrong; err == nil {
			name := make([]uint16, 50) // \\?\Volume{ and 36 characters }\
			err = windows.GetVolumeNameForVolumeMountPoint(p, &name[0], uint32(len(name)))
		}
	}
	if err != nil {
		return "its drive is not there"
	}
	return ""
}

// mine tells whether a program is one of dmc-agent: all in its folder, and where that is a link only those with a name of its own.
func (s *setup) mine() func(path string) bool {
	inside, link := within(s.folder()), isLink(s.folder())
	return func(path string) bool {
		rest, ok := inside(path)
		return ok && (!link || isOne(ownFiles, filepath.ToSlash(rest)))
	}
}

// within tells whether a program lies in a folder, and what of its path comes behind that, in small letters. Windows says the path of a program
// without the links on the way to it, so both names of the folder count.
func within(dir string) func(path string) (rest string, ok bool) {
	names := []string{strings.ToLower(dir + `\`), strings.ToLower(behindLinks(dir) + `\`)}
	return func(path string) (rest string, ok bool) {
		for _, name := range names {
			if rest, ok = strings.CutPrefix(strings.ToLower(path), name); ok {
				return rest, true
			}
		}
		return "", false
	}
}

// behindLinks is the name of a folder without the links on the way to it. filepath.EvalSymlinks leaves the junctions of Windows as they are.
func behindLinks(dir string) string {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return dir
	}
	h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil { // it is not there, so nothing runs in it
		return dir
	}
	defer windows.CloseHandle(h)
	b := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &b[0], uint32(len(b)), 0)
	if err != nil || int(n) >= len(b) {
		return dir
	}
	path := windows.UTF16ToString(b[:n])
	if share, ok := strings.CutPrefix(path, `\\?\UNC\`); ok {
		return `\\` + share
	}
	return strings.TrimPrefix(path, `\\?\`)
}

// clear removes the folder. Windows does not remove a program at work, and this may be the one, so it moves to where such things are cleared
// away, or beside the folder when that is on another drive: only the name of such a program can change.
// left is what stays behind a link, see clearLinks.
func (s *setup) clear(path string) (left []string, err error) {
	self := ""
	if s.mine()(s.Self) {
		name := fmt.Sprintf("dmc-agent-removed-%d.exe", os.Getpid())
		dirs := []string{os.TempDir(), filepath.Dir(path)}
		if isLink(path) { // the real folder can be on a drive of its own, and it stays
			dirs = append(dirs, behindLinks(path))
		}
		for _, dir := range dirs {
			if to := filepath.Join(dir, name); os.Rename(s.Self, to) == nil {
				s.say("This program itself still runs. It is %s now, and can be deleted at any time.", to)
				self = to
				break
			}
		}
	}
	if left, err = clearLinks(path, self); err != nil {
		return left, err
	}
	return left, remove(path)
}

func (s *setup) leaves(context.Context) []string { return nil }

// closesDirect is the command that takes back what a firewall was opened with for direct connections: the one of dmc-agent direct off. Package
// agentcli has that, and may not be imported here.
func closesDirect(int64) string {
	return `netsh advfirewall firewall delete rule name="dmc-agent direct"`
}

func (s *setup) swapApart(context.Context, string, []byte) error { return errors.ErrUnsupported }

// beginApart starts a program that stops the agent which starts it, and returns when it has ended.
func (s *setup) beginApart(_ context.Context, program string, args ...string) error {
	ended, err := s.System.Start(program, args...)
	if err != nil {
		return err
	}
	return ended()
}

func syncFolder(string) {} // NTFS writes down a new name by itself

// startApart starts a program with a console of its own and without a window. It outlives the agent that starts it: /end of schtasks ends only the
// first program of the task and with it the console of that, which was tried with a real task, and the guard of the agent lets go what its worker
// starts, as with the programs that hold jobs.
func startApart(program string, args ...string) (ended func() error, err error) {
	c := exec.Command(program, args...)
	c.Dir = filepath.Dir(program)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
	if err := c.Start(); err != nil {
		return nil, err
	}
	return c.Wait, nil
}

// serverLacks says what of the SSH server for jobs is not as this version would set it up.
func (s *setup) serverLacks(ctx context.Context) []string {
	if s.own.SSHPort == nil {
		return nil
	}
	f, err := s.seen(ctx)
	if err != nil || !f.some { // somebody has put another server into agent.toml, or nobody can tell
		return nil
	}
	list := f.lacks()
	switch {
	case f.old != "" && !f.programs:
		return []string{"The SSH server for jobs is of an older version"}
	case len(list) > 0:
		return []string{"The SSH server for jobs is not as this version sets it up: " + strings.Join(list, ", ")}
	}
	return nil
}

// takeTurn: see turn. It is a name that this process has for as long as it lives. Nobody owns it, because in Go no thread belongs to anybody.
func takeTurn(target, _ string) (free func(), err error) {
	name, err := windows.UTF16PtrFromString(fmt.Sprintf(`Global\dmc-agent-setup-%x`, sha256.Sum256([]byte(strings.ToLower(target)))))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateMutex(nil, false, name)
	switch {
	case errors.Is(err, windows.ERROR_ALREADY_EXISTS):
		windows.CloseHandle(h)
		return nil, errTaken
	case errors.Is(err, windows.ERROR_ACCESS_DENIED): // it is there, and was made with more rights
		return nil, errTaken
	case err != nil:
		return nil, err
	}
	return func() { windows.CloseHandle(h) }, nil
}

// ---- processes ----

// endMost is how long a process may take to end.
const endMost = 10 * time.Second

// end ends all processes of this user that are meant, but never this one, and waits until they are gone.
func end(meant func(process) bool) {
	for range 3 { // a guard starts its program again until it is ended itself
		some := false
		for _, p := range processes() {
			if !meant(p) || p.id == os.Getpid() {
				continue
			}
			some = terminate(p) || some
		}
		if !some {
			return
		}
	}
}

// terminate ends one and waits until it is gone. It may have ended since the list was made, and its number may be that of another program
// now: that one stays. A test has some that are not real.
var terminate = func(p process) bool {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(p.id))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h) // until then nobody else gets the number
	if programOf(h) != p.path {
		return false
	}
	windows.TerminateProcess(h, 1)
	windows.WaitForSingleObject(h, uint32(endMost/time.Millisecond))
	return true
}

// processes are those of which this account may see the program. A test has some that are not real.
var processes = func() (list []process) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.ProcessID)
		if err != nil {
			continue
		}
		if path := programOf(h); path != "" {
			list = append(list, process{int(e.ProcessID), path, arguments(h)})
		}
		windows.CloseHandle(h)
	}
	return list
}

// throughServer tells whether this program was started in a session of the SSH server for jobs, which only the agent reaches from outside. It
// is false when nobody can tell, and for another server that somebody has put into agent.toml by hand as ssh_port.
func (s *setup) throughServer() bool {
	inside := within(s.openssh().dir)
	return slices.ContainsFunc(above(), func(path string) bool { _, ok := inside(path); return ok })
}

// above are the programs that have started this one, from the last one on, as far as they still run and this account may see them. A test has
// some that are not real.
var above = func() (list []string) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	parents := map[uint32]uint32{}
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		parents[e.ProcessID] = e.ParentProcessID
	}
	id := uint32(os.Getpid())
	_, since := look(id)
	for range len(parents) {
		id = parents[id]
		path, began := look(id)
		if path == "" || began > since { // it has ended, and another program has its number now
			break
		}
		list, since = append(list, path), began
	}
	return list
}

// look is the program of a process and when it began; nothing when this account may not see it.
func look(id uint32) (path string, began int64) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, id)
	if err != nil {
		return "", 0
	}
	defer windows.CloseHandle(h)
	var from, to, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &from, &to, &kernel, &user) != nil {
		return "", 0
	}
	return programOf(h), from.Nanoseconds()
}

// programOf is the path of the program of a process; empty: this account may not see it.
func programOf(h windows.Handle) string {
	b := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(b))
	if windows.QueryFullProcessImageName(h, 0, &b[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(b[:n])
}

func arguments(h windows.Handle) []string {
	b := make([]byte, 64<<10+16) // more than a command line can have
	var n uint32
	if windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&b[0]), uint32(len(b)), &n) != nil {
		return nil
	}
	args, err := windows.DecomposeCommandLine((*windows.NTUnicodeString)(unsafe.Pointer(&b[0])).String())
	if err != nil || len(args) == 0 {
		return nil
	}
	return args[1:]
}

// ---- this computer ----

// RefuseRights says why these rights are the wrong ones.
func RefuseRights() string { return refuse(windows.GetCurrentProcessToken()) }

func refuse(rights windows.Token) string {
	if rights.IsElevated() {
		return "Type this in an ordinary window, not as administrator."
	}
	return ""
}

func environment() []string { return nil } // that of this program

func (s *setup) here(context.Context) []host.Step {
	steps := []host.Step{{Name: "Windows", State: host.StepOK, Text: windowsName() + ", 64-bit"}, s.account("no administrator needed")}
	if shell := s.otherShell(); s.jobs() && shell != "" {
		steps = append(steps, host.Step{Name: "Shell of SSH", State: host.StepNone,
			Text: fmt.Sprintf(`an administrator has chosen %s, and jobs may not start with it. To take that back, as administrator: reg delete HKLM\SOFTWARE\OpenSSH /v DefaultShell`, shell)})
	}
	return steps
}

// otherShell is the shell that every SSH server of Microsoft on this computer starts, when it is not cmd.
func (s *setup) otherShell() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\OpenSSH`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	shell, _, err := k.GetStringValue("DefaultShell")
	if err != nil || strings.EqualFold(filepath.Base(shell), "cmd.exe") {
		return ""
	}
	return shell
}

func windowsName() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return "of a version that is not known"
	}
	defer k.Close()
	name, _, _ := k.GetStringValue("ProductName")
	name = strings.TrimPrefix(name, "Windows ")
	if _, _, build := windows.RtlGetNtVersionNumbers(); build >= 22000 { // Windows 11 calls itself 10 there
		name = strings.Replace(name, "10", "11", 1)
	}
	return name
}

func space(dir string) (int64, error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, nil, nil); err != nil {
		return 0, fmt.Errorf("cannot see how much is free in %s: %w", dir, err)
	}
	return int64(free), nil
}

func driveOf(folder string) string {
	return strings.ToUpper(filepath.VolumeName(strings.TrimPrefix(folder, `\\?\`)))
}

// ---- connections ----

var tcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

const (
	tableOfConnections = 4 // TCP_TABLE_OWNER_PID_CONNECTIONS
	rowOfTable         = 24
	isEstablished      = 5
)

// carried counts the sessions that come to the SSH server from this computer itself: that is how the agent brings them.
func carried(port int64) (n int) {
	size := uint32(64 << 10)
	for range 5 {
		b := make([]byte, size)
		code, _, _ := tcpTable.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&size)), 0, windows.AF_INET, tableOfConnections, 0)
		if windows.Errno(code) == windows.ERROR_INSUFFICIENT_BUFFER {
			continue
		}
		if code != 0 {
			return 0
		}
		rows := b[4:]
		for range binary.LittleEndian.Uint32(b) { // state, own address and port, other address and port, process
			r := rows[:rowOfTable]
			if binary.LittleEndian.Uint32(r) == isEstablished && slices.Equal(r[4:8], []byte{127, 0, 0, 1}) && int64(binary.BigEndian.Uint16(r[8:])) == port {
				n++
			}
			rows = rows[rowOfTable:]
		}
		return n
	}
	return 0
}

// ---- rights ----

// trusted are who may write to the keys of the SSH server: else it refuses everybody.
func (s *setup) trusted() []string { return []string{s.sid(), "S-1-5-18", "S-1-5-32-544"} }

// closeFile leaves a file to this account, SYSTEM and the administrators.
func (s *setup) closeFile(path string) error {
	text := "D:P"
	for _, who := range s.trusted() {
		text += "(A;;FA;;;" + who + ")"
	}
	sd, err := windows.SecurityDescriptorFromString(text)
	if err != nil {
		return err
	}
	list, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, list, nil)
}

// closed tells whether nobody else has any right to a file.
func (s *setup) closed(path string) bool {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	return err == nil && s.closes(sd)
}

// closes tells whether these are such rights.
func (s *setup) closes(sd *windows.SECURITY_DESCRIPTOR) bool {
	owner, _, err := sd.Owner()
	if err != nil || !slices.Contains(s.trusted(), owner.String()) {
		return false
	}
	list, _, err := sd.DACL()
	if err != nil || list == nil { // no list: everybody may do everything
		return false
	}
	for i := range uint32(list.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(list, i, &ace) != nil {
			return false
		}
		if ace.Header.AceType != windows.ACCESS_DENIED_ACE_TYPE && !slices.Contains(s.trusted(), (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()) {
			return false
		}
	}
	return true
}
