package setup

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

const insideJobs = "Linux jobs"

// serverName is that of the task of the SSH server for jobs.
const serverName = "dmc-ssh"

// parts looks at all that jobs need beside the agent, and says what was found or where it was looked for. It changes nothing.
func (s *setup) parts(ctx context.Context) (list []part) {
	s.have = have{}
	if s.jobs() {
		list = append(list, s.server(ctx)...)
	}
	if s.WSL {
		list = append(list, s.wsl()...)
	}
	return list
}

func none(name, format string, args ...any) part {
	return part{Step: host.Step{Name: name, State: host.StepNone, Text: fmt.Sprintf(format, args...)}}
}

func good(name, format string, args ...any) part {
	return part{Step: host.Step{Name: name, State: host.StepOK, Text: fmt.Sprintf(format, args...)}}
}

// ---- the SSH server for jobs ----

// openssh is the folder of the SSH server. All in it belongs to dmc-agent.
type openssh struct{ dir, config, key, keys, log string }

func (s *setup) openssh() openssh {
	dir := filepath.Join(s.folder(), "openssh")
	return openssh{dir, filepath.Join(dir, "sshd_config"), filepath.Join(dir, "host_key"), filepath.Join(dir, "authorized_keys"), filepath.Join(dir, "sshd.log")}
}

func (o openssh) programs() string           { return filepath.Join(o.dir, openSSH.version) }
func (o openssh) program(name string) string { return filepath.Join(o.programs(), name) }

// server tells whether a program is the SSH server for jobs, of whatever version: the one before must not go on beside the new one. The
// programs of its sessions are others.
func (o openssh) server() func(path string) bool {
	inside := within(o.dir)
	return func(path string) bool { rest, _ := inside(path); return strings.HasSuffix(rest, `\sshd.exe`) }
}

func (o openssh) wanted(port int64) string {
	return serverConfig(port, o.key, o.keys, o.program("sftp-server.exe"))
}

// found is what there is of the SSH server.
type found struct {
	task                                 defined
	programs, config, key, keys, answers bool
	old                                  string // another version of the programs
	port                                 int64
	some                                 bool     // anything at all
	off                                  []string // see turnedOff
}

// seen looks at all of it. An error says why nothing may be done with it.
func (s *setup) seen(ctx context.Context) (f found, err error) {
	o := s.openssh()
	f.task, err = s.defined(ctx, serverName)
	switch {
	case errors.Is(err, errStopped):
		return f, err
	case err != nil:
		return f, fmt.Errorf("cannot see whether there is a task with the name %s: %w", serverName, err)
	case f.task.other != "":
		return f, fmt.Errorf("a task with the name %s is of another program: %s. Take that one away first", serverName, f.task.other)
	}
	agent, err := s.defined(ctx, agentName)
	if errors.Is(err, errStopped) {
		return f, err
	} else if err != nil {
		return f, fmt.Errorf("cannot see whether there is a task with the name %s: %w", agentName, err)
	}
	f.off = turnedOff(agent, f.task)
	there := func(path string) bool {
		i, err := os.Stat(path)
		return err == nil && i.Mode().IsRegular() && i.Size() > 0
	}
	f.programs = true
	for _, name := range serverPrograms { // one that is damaged answers nobody, and stays so until it is fetched again
		is, err := sum(o.program(name))
		f.programs = f.programs && err == nil && hex.EncodeToString(is) == openSSH.sums[name]
	}
	entries, _ := os.ReadDir(o.dir)
	for _, e := range entries {
		if e.IsDir() && releaseFolder.MatchString(e.Name()) && !strings.HasPrefix(e.Name(), openSSH.version) && there(filepath.Join(o.dir, e.Name(), "sshd.exe")) {
			f.old = e.Name()
		}
	}
	b, _ := os.ReadFile(o.config)
	if f.port = configPort(string(b)); f.port != 0 {
		f.config = string(b) == o.wanted(f.port)
		f.answers = greets(f.port)
	}
	f.key = there(o.key) && there(o.key+".pub")
	f.keys = there(o.keys) && s.closed(o.keys)
	f.some = f.task.there || len(entries) > 0
	return f, nil
}

// lacks names what is not as it has to be.
func (f found) lacks() (list []string) {
	for _, c := range []struct {
		good bool
		text string
	}{{f.programs, "the programs of OpenSSH " + openSSH.version}, {f.config, "its configuration"}, {f.key, "its own key"},
		{f.keys, "the file of the keys that may sign in, closed to others"}, {f.task.right, "the task " + serverName}} {
		if !c.good {
			list = append(list, c.text)
		}
	}
	return list
}

func (s *setup) server(ctx context.Context) []part {
	const name = "SSH for jobs"
	o := s.openssh()
	f, err := s.seen(ctx)
	if err != nil {
		return []part{none(name, "%v", err)}
	}
	lacks := f.lacks()
	b, _ := os.ReadFile(o.keys)
	keyed := s.Key.text == "" || s.Key.in(b)
	var others []string
	if s.Key.text != "" {
		others, _ = s.Key.others(b)
	}
	if len(lacks) == 0 && f.answers {
		s.have.server, s.have.port, s.have.print = true, f.port, hostKey(o.key+".pub")
		s.have.key = keyed
		p := good(name, "OpenSSH %s answers on 127.0.0.1:%d", openSSH.version, f.port)
		if keyed {
			if s.have.others, s.have.keys = others, o.keys; s.keyed && len(others) > 0 {
				return []part{p, s.onlyThis(others)}
			}
			return []part{p}
		}
		k := none("Key for jobs", "not in %s", o.keys)
		k.jobs = true
		k.ask = &question{
			found: o.keys + " without this key", does: "Adds", what: "one line, " + s.Key.Fingerprint(),
			changes: append([]string{"who has that key can sign in here as " + s.short()}, already(others)...),
			without: "nobody can send jobs to " + s.name() + " with this key", ask: "Add the key?",
		}
		k.do = func(context.Context) error { return s.letIn() }
		return []part{p, k}
	}
	p := none(name, "not found: no task %s, nothing in %s", serverName, o.dir)
	p.jobs = true
	installs := fmt.Sprintf("OpenSSH %s by Microsoft, 6 MB from github.com/PowerShell/Win32-OpenSSH", openSSH.version)
	p.ask = &question{
		title: "SSH server for jobs",
		found: "none that belongs to dmc-agent: no task " + serverName + ", no folder openssh", does: "Installs", what: installs,
		changes: []string{fmt.Sprintf("files in %s, and the task %s. It listens on 127.0.0.1:%d only.", s.folder(), serverName, s.freePort(f.port))},
		without: s.name() + " is measured but takes no job", ask: "Install the SSH server for jobs?",
	}
	if s.Key.text != "" {
		p.ask.changes = append(p.ask.changes, "The key "+s.Key.Fingerprint()+" can then sign in here as "+s.short()+".")
		p.ask.changes = append(p.ask.changes, already(others)...)
	}
	if f.answers {
		s.have.lacks = strings.Join(lacks, ", ")
		if !keyed {
			s.have.lacks += ", and the key of this line is missing"
		}
		if s.have.takes = keyed && f.keys && s.own.SSHPort != nil && *s.own.SSHPort == f.port; s.have.takes {
			p.ask.without = "the server goes on as it is, and " + s.name() + " takes jobs through it as before"
		}
	}
	if f.some {
		what := "it does not answer"
		if f.task.off {
			what += ", and Start at Sign-In is off"
		}
		if len(lacks) > 0 {
			what = "missing or not as it has to be: " + strings.Join(lacks, ", ")
		}
		if f.old != "" && !f.programs {
			what = "OpenSSH " + f.old + ", and this dmc-agent brings " + openSSH.version
		}
		p.Text = "there in part: " + what
		p.ask.found, p.ask.does, p.ask.ask = "a part of it. "+strings.ToUpper(what[:1])+what[1:], "Repairs", "Repair the SSH server for jobs?"
		p.ask.what = "what is not right, and starts it again"
		if !f.programs {
			p.ask.what += ", with " + installs
		}
	}
	if len(f.off) > 0 {
		p.ask.changes = append(p.ask.changes, "Start at Sign-In is off. It is turned on again, for the agent and for this server.")
	}
	p.do = s.serve
	if s.Key.text == "" && !f.keys {
		p.ask, p.do = nil, nil
		p.Text += ". Nobody could sign in without a key: make a new line with dmc agent add on your PC"
	}
	return []part{p}
}

// skipsMark: see asRead.
const skipsMark = true

// firstPort is where the SSH server for jobs listens when nothing else does.
var firstPort int64 = 7422

// freePort is the port that is in use already for this, when that is right, or the first free one.
func (s *setup) freePort(now int64) int64 {
	free := func(port int64) bool {
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return false
		}
		l.Close()
		return true
	}
	server := s.openssh().server()
	if now != 0 && (free(now) || greets(now) && slices.ContainsFunc(processes(), func(p process) bool { return server(p.path) })) {
		return now
	}
	for port := firstPort; port < firstPort+100; port++ {
		if free(port) {
			return port
		}
	}
	return firstPort
}

// onlyThis offers to take the other keys out of the file. It belongs to dmc-agent alone, so nobody else can miss them there. The question names
// each of them: a yes is for no other.
func (s *setup) onlyThis(others []string) part {
	keys := s.openssh().keys
	p := none("Other keys", "%s in %s", count(others), keys)
	p.ask = &question{
		title: "Other keys that may sign in",
		found: count(others) + " in " + keys, does: "Removes", what: "their lines, and keeps that of " + s.Key.Fingerprint(),
		changes: append([]string{"who has one of these cannot sign in here any more:"}, shown(others, len(others))...),
		without: "they may sign in here as " + s.short() + ", as before", ask: "Keep only the key of this line?",
	}
	p.do = func(context.Context) error {
		b, err := os.ReadFile(keys)
		if err != nil {
			return err
		}
		now, rest := s.Key.others(b)
		if !slices.Equal(now, others) || !s.Key.in(rest) {
			return fmt.Errorf("%s has changed meanwhile, and nothing was removed. Type the same line again", keys)
		}
		return s.writeKeys(rest)
	}
	return p
}

// letIn puts the key for jobs into the file, and closes that to others: else the server refuses everybody.
func (s *setup) letIn() error {
	o := s.openssh()
	b, err := os.ReadFile(o.keys)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if s.Key.text != "" && !s.Key.in(b) {
		b = append(b, s.Key.add(b)...)
	}
	if err := s.writeKeys(b); err != nil {
		return err
	}
	s.keyed = s.Key.text != ""
	return nil
}

// writeKeys writes the file of the keys in one step.
func (s *setup) writeKeys(b []byte) error {
	o := s.openssh()
	half := o.keys + ".tmp"
	defer os.Remove(half)
	if err := os.WriteFile(half, b, 0o600); err != nil {
		return err
	}
	if err := s.closeFile(half); err != nil {
		return err
	}
	return os.Rename(half, o.keys)
}

// serve installs the SSH server for jobs, or what is missing of it, and starts it. When that fails, what was there before is there again.
func (s *setup) serve(ctx context.Context) (err error) {
	still := context.WithoutCancel(ctx)
	o := s.openssh()
	f, err := s.seen(ctx)
	if err != nil {
		return err
	}
	port := s.freePort(f.port)
	stopped := false
	halt := func() { s.stop(still, serverName); stopped = true }
	back := steps{func() error {
		if stopped && f.task.there { // with its files as they were
			if err := s.start(still, serverName); err != nil {
				return fmt.Errorf("the server of before was not started again: %w. To start it: %s", err, startByHand(serverName))
			}
		}
		return nil
	}}
	defer func() {
		if err != nil {
			if left := back.take(); len(left) > 0 {
				err = fmt.Errorf("%w. %s", err, notUndone(left))
			}
			os.Remove(o.dir) // only when nothing is in it
		}
	}()
	if err := os.MkdirAll(o.dir, 0o700); err != nil {
		return err
	}
	gone := ""
	if !f.programs {
		if gone, err = s.bring(ctx, o, halt); err != nil {
			return err
		}
		back = append(back, func() error {
			err := remove(o.programs())
			if gone != "" {
				return o.goesBack(gone)
			}
			if err != nil {
				return fmt.Errorf("the new programs are still there: %w. Delete %s", err, o.programs())
			}
			return nil
		})
	}
	if !f.key {
		if _, err := os.Lstat(o.key); err != nil {
			os.Remove(o.key + ".pub")
			if _, err := s.System.Run(ctx, o.program("ssh-keygen.exe"), "-q", "-t", "ed25519", "-N", "", "-C", "dmc-agent", "-f", o.key); err != nil {
				return fmt.Errorf("no key for the SSH server: %w", err)
			}
			back = append(back, func() error {
				for _, path := range []string{o.key, o.key + ".pub"} {
					if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
						return fmt.Errorf("the new key of the server is still there: %w. Delete %s", err, path)
					}
				}
				return nil
			})
		} else if public, err := s.System.Run(ctx, o.program("ssh-keygen.exe"), "-y", "-f", o.key); err != nil {
			return fmt.Errorf("the key %s cannot be read. Remove it for a new one: %w", o.key, err)
		} else if err := os.WriteFile(o.key+".pub", []byte(public), 0o600); err != nil {
			return err
		}
	}
	for _, path := range []string{o.config, o.keys} { // as they were, or not there
		b, err := os.ReadFile(path)
		back = append(back, func() error {
			if err != nil {
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("a new file is still there: %w. Delete %s", err, path)
				}
				return nil
			}
			err := os.WriteFile(path, b, 0o600)
			if err == nil && path == o.keys {
				err = s.closeFile(path)
			}
			if err != nil {
				return fmt.Errorf("%s is not as it was: %w. Type the same line again, which offers to repair it", path, err)
			}
			return nil
		})
	}
	if err := s.letIn(); err != nil {
		return err
	}
	if err := os.WriteFile(o.config, []byte(o.wanted(port)), 0o600); err != nil {
		return err
	}
	if _, err := s.System.Run(ctx, o.program("sshd.exe"), "-t", "-f", o.config); err != nil {
		return fmt.Errorf("the SSH server does not take its configuration: %w", err)
	}

	halt()
	os.Remove(o.log) // a server at work keeps it open, so this is the time
	if !f.task.right {
		back = append(back, func() error { return s.restore(still, serverName, f.task) })
		if err := s.define(ctx, serverName, s.wanted(serverName)); err != nil {
			return err
		}
	}
	if len(f.off) > 0 {
		again, err := s.turnOn(ctx, f.off)
		if err != nil {
			return err
		}
		back = append(back, again)
	}
	back = append(back, func() error { return s.stop(still, serverName) })
	if err := s.start(ctx, serverName); err != nil {
		return err
	}
	for end := time.Now().Add(s.Waits.Server); !greets(port); {
		if time.Now().After(end) || ctx.Err() != nil {
			return fmt.Errorf("the SSH server does not answer on port %d within %s%s", port, view.Lasts(s.Waits.Server), lastLine(o.log))
		}
		time.Sleep(lookAgain)
	}
	if gone != "" {
		os.RemoveAll(gone)
	}
	if f.old != "" {
		os.RemoveAll(filepath.Join(o.dir, f.old)) // what a session still uses stays, and goes with dmc-agent uninstall
	}
	if len(f.off) > 0 {
		s.say("Start at Sign-In was off. It is on again.")
	}
	return nil
}

func lastLine(path string) string {
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if text := strings.TrimSpace(lines[len(lines)-1]); text != "" {
		return ". It says: " + view.Clean(text, 200)
	}
	return ""
}

// bring gets the programs from Microsoft and puts them in their place in one step. What is there of them can still be a server that works, so it
// is only moved, to gone; halt ends that server, when it cannot be moved before.
func (s *setup) bring(ctx context.Context, o openssh, halt func()) (gone string, err error) {
	s.say("Getting OpenSSH %s from github.com ...", openSSH.version)
	from, err := s.System.Get(ctx, openSSH.url())
	if err != nil {
		return "", fmt.Errorf("OpenSSH cannot be downloaded: %w", err)
	}
	defer from.Close()
	archive, err := openSSH.fetch(from)
	if err != nil {
		return "", err
	}
	half := o.programs() + ".new"
	defer func() {
		if err != nil {
			os.RemoveAll(half)
		}
	}()
	os.RemoveAll(half)
	if err := openSSH.unpack(archive, half); err != nil {
		return "", err
	}
	if _, err := os.Lstat(o.programs()); err == nil {
		for n := 1; gone == ""; n++ {
			if n > mostBefore {
				return "", fmt.Errorf("%d former folders of it are in use in %s", mostBefore, o.dir)
			}
			if name := fmt.Sprintf("%s.broken-%d", o.programs(), n); os.RemoveAll(name) == nil {
				gone = name
			}
		}
		if os.Rename(o.programs(), gone) != nil {
			halt()
			if err := os.Rename(o.programs(), gone); err != nil {
				return "", err
			}
		}
	}
	if err := os.Rename(half, o.programs()); err != nil {
		if gone != "" {
			if left := o.goesBack(gone); left != nil {
				err = fmt.Errorf("%w. %s", err, notUndone([]string{left.Error()}))
			}
		}
		return "", err
	}
	return gone, nil
}

// goesBack puts the programs of before in their place again.
func (o openssh) goesBack(gone string) error {
	if err := os.Rename(gone, o.programs()); err != nil {
		return fmt.Errorf("the programs of before cannot go back to their place: %w. Give the folder %s the name %s", err, gone, o.programs())
	}
	return nil
}

// ---- WSL and Docker Desktop: they are only named ----

type distro struct{ name, folder string }

// distros are those of this account. A test has others.
var distros = func() (list []distro) {
	const path = `Software\Microsoft\Windows\CurrentVersion\Lxss`
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer k.Close()
	names, _ := k.ReadSubKeyNames(-1)
	for _, name := range names {
		one, err := registry.OpenKey(registry.CURRENT_USER, path+`\`+name, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		d, _, err := one.GetStringValue("DistributionName")
		folder, _, _ := one.GetStringValue("BasePath")
		one.Close()
		if err == nil {
			list = append(list, distro{d, folder})
		}
	}
	return list
}

// dockerAnswers tells whether the engine of Docker Desktop is there. A test has another one.
var dockerAnswers = func() bool {
	p, err := windows.UTF16PtrFromString(`\\.\pipe\docker_engine`)
	if err != nil {
		return false
	}
	var i windows.Win32finddata
	h, err := windows.FindFirstFile(p, &i)
	if err != nil {
		return false
	}
	windows.FindClose(h)
	return true
}

const dockerDesktop = "docker-desktop"

func (s *setup) wsl() (list []part) {
	const noWSL = "not found: no distribution of WSL for %s. To add one, as administrator: wsl --install -d Ubuntu, then restart this computer and paste this line again"
	const noDocker = "not found in %s. To add it: winget install Docker.DockerDesktop, then start it and read its terms, and paste this line again"
	var names []string
	for _, d := range distros() {
		if d.name != dockerDesktop && d.name != dockerDesktop+"-data" {
			names = append(names, d.name)
		}
	}
	if len(names) > 0 {
		list = append(list, good("WSL", "%s", strings.Join(names, ", ")))
	} else {
		list = append(list, none("WSL", noWSL, s.short()))
	}
	program := filepath.Join(os.Getenv("ProgramFiles"), "Docker", "Docker", "Docker Desktop.exe")
	_, err := os.Stat(program)
	switch {
	case dockerAnswers():
		list = append(list, good("Docker Desktop", "answers"))
	case err == nil:
		list = append(list, none("Docker Desktop", "%s is there, and does not answer. Start it, and let it start at the sign-in", program))
		s.have.why = "Docker Desktop does not run"
		s.have.later = "Start Docker Desktop. After that, on your PC:"
	default:
		list = append(list, none("Docker Desktop", noDocker, filepath.Dir(program)))
		s.have.why = "Docker Desktop is not installed"
		s.have.later = "To add it later: winget install Docker.DockerDesktop, then paste this line again. After that, on your PC:"
	}
	if len(names) == 0 && s.have.why == "" {
		s.have.why = "there is no distribution of WSL"
		s.have.later = "To add one later, as administrator: wsl --install -d Ubuntu. Then restart, and paste this line again. After that, on your PC:"
	}
	s.have.inside = s.have.why == ""
	return list
}

func (s *setup) readyFor() string {
	jobs := "Windows jobs"
	if s.WSL && s.have.inside {
		jobs = "Windows and Linux jobs"
	}
	return fmt.Sprintf("Ready for %s while %s is signed in and the computer does not sleep.", jobs, s.short())
}

// dockerData is the drive that Docker Desktop keeps its disk on. It is not said when nothing tells it.
func (s *setup) dockerData() (where string, free int64) {
	for _, d := range distros() {
		if d.name == dockerDesktop && d.folder != "" {
			where = driveOf(d.folder)
			free, _ = space(where + `\`)
			return where, free
		}
	}
	return "", 0
}
