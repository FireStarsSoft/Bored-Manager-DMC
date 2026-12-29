package setup

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/tray"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// inOwnUnit: the session that asks for an update may go through the agent that ends with it.
const inOwnUnit = true

const kindOfService = "a service of this account"

// unitText is the service of the agent. It is started again however it ends, and however often: without it nobody reaches this computer.
// The service does not have the environment of who installs it, so the folder of agent.toml stands in it, and [Files] reads it there.
const unitText = `# Written by dmc-agent install. dmc-agent uninstall removes it.
[Unit]
Description=dmc-agent: measures this computer for its controller
StartLimitIntervalSec=0

[Service]
ExecStart=%h/.local/bin/dmc-agent run
Restart=always
RestartSec=5
MemoryMax=64M
Environment=GOMEMLIMIT=40MiB
Environment="XDG_CONFIG_HOME=%s"
UMask=0077
NoNewPrivileges=yes

[Install]
WantedBy=default.target
`

func (s *setup) target() string { return filepath.Join(s.Home, ".local", "bin", "dmc-agent") }

func (s *setup) unitFile(name string) string {
	return filepath.Join(s.Home, ".config", "systemd", "user", name+".service")
}

func stagedName(target string) string { return target + ".new" }

func beforeName(target string, n int) string {
	if n == 0 {
		return target + ".before"
	}
	return fmt.Sprintf("%s.before-%d", target, n+1)
}

func (s *setup) asService() string { return " as a service of " + s.short() }
func (s *setup) service() string   { return "the service dmc-agent of " + s.short() }

// Typed is what somebody types here for the dmc-agent at a path: its whole path, where the name alone does not find it. Its words come behind
// that.
func Typed(program string) string {
	if found, err := exec.LookPath(agentName); program == "" || err == nil && sameFile(found, program) {
		return agentName
	}
	return command{program}.String()
}

// inUnit writes a path as a unit has it between quotes, and outOfUnit reads it.
var (
	inUnit    = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "%", "%%")
	outOfUnit = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\n`, "\n", "%%", "%")
)

func (s *setup) wanted(string) string {
	return strings.Replace(unitText, "%s", inUnit.Replace(filepath.Dir(filepath.Dir(s.Files.Config))), 1)
}

// Files are those of the agent that is installed here, when files are those of who types a command: the two can have another XDG_CONFIG_HOME.
func Files(files host.Files, home string) host.Files {
	d, err := readUnit((&setup{Options: Options{Home: home}}).unitFile(agentName))
	if err != nil || !d.there || d.other != "" {
		return files
	}
	in := func(config string) string { return filepath.Join(config, "dmc-agent", "agent.toml") }
	said := ""
	for name, value := range settings(d.text) {
		value = strings.TrimSuffix(strings.TrimPrefix(value, `"`), `"`)
		if dir, ok := strings.CutPrefix(value, "XDG_CONFIG_HOME="); ok && name == "Environment" {
			said = outOfUnit.Replace(dir)
		}
	}
	there := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	if usual := in(filepath.Join(home, ".config")); filepath.IsAbs(said) {
		files.Config = in(said)
	} else if !there(files.Config) && there(usual) { // a unit that does not say it
		files.Config = usual
	}
	files.Pause = filepath.Join(filepath.Dir(files.Config), filepath.Base(files.Pause)) // else a pause would stop nothing
	files.Update = filepath.Join(filepath.Dir(files.Config), filepath.Base(files.Update))
	return files
}

// settings are the lines of a unit that set something.
func settings(text string) iter.Seq2[string, string] {
	return func(yield func(name, value string) bool) {
		for line := range strings.Lines(text) {
			name, value, ok := strings.Cut(line, "=")
			if ok && !yield(strings.TrimSpace(name), strings.TrimSpace(value)) {
				return
			}
		}
	}
}

// readUnit reads a unit. One is of another program unless it is a file that starts the agent and nothing else: a link was made by somebody,
// and one to /dev/null keeps the service away.
func readUnit(path string) (d defined, err error) {
	i, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return d, nil
	} else if err != nil {
		return d, err
	}
	if !i.Mode().IsRegular() {
		to, _ := os.Readlink(path)
		return defined{there: true, other: path + " is no file, but leads to " + cmp.Or(to, "something else")}, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return d, err
	}
	d.text, d.there = string(b), true
	ours := func(starts string) bool { return strings.HasSuffix(starts, "/dmc-agent run") }
	starts := ""
	for name, value := range settings(d.text) {
		if name == "ExecStart" && (starts == "" || ours(starts)) {
			starts = value
		}
	}
	if !ours(starts) {
		d.other = cmp.Or(starts, "unknown")
	}
	return d, nil
}

// defined looks for a service. An error means that nobody knows, and never that there is none.
func (s *setup) defined(ctx context.Context, name string) (d defined, err error) {
	d, err = readUnit(s.unitFile(name))
	if ctx.Err() != nil {
		return defined{}, errStopped
	}
	if err == nil && d.there && d.other == "" && d.text == s.wanted(name) {
		out, _ := s.System.Run(ctx, "systemctl", "--user", "is-enabled", name+".service")
		d.right = strings.TrimSpace(out) == "enabled"
	}
	return d, err
}

// define writes the unit, and removes it when the text is empty.
func (s *setup) define(ctx context.Context, name, text string) error {
	path := s.unitFile(name)
	if text == "" {
		s.System.Run(ctx, "systemctl", "--user", "disable", name+".service")
		err := os.Remove(path)
		s.System.Run(ctx, "systemctl", "--user", "daemon-reload")
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", []byte(text), 0o644); err != nil {
		return err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return err
	}
	if _, err := s.System.Run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	_, err := s.System.Run(ctx, "systemctl", "--user", "enable", name+".service")
	return err
}

func (s *setup) start(ctx context.Context, name string) error {
	_, err := s.System.Run(ctx, "systemctl", "--user", "start", name+".service")
	return err
}

func (s *setup) stop(ctx context.Context, name string) (err error) {
	if _, there := os.Lstat(s.unitFile(name)); there == nil {
		_, err = s.System.Run(ctx, "systemctl", "--user", "stop", name+".service")
	}
	return err
}

// These are for somebody who has to do it by hand.
func startByHand(name string) string { return "systemctl --user start " + name }
func (s *setup) removeByHand(name string) string {
	return "systemctl --user disable --now " + name + ", then delete " + s.unitFile(name)
}

// ---- the icon ----

// config is the folder in which this user has the settings of all his programs, as the service of the agent knows it.
func (s *setup) config() string { return filepath.Dir(filepath.Dir(s.Files.Config)) }

// signsIn are the files that can start the icon when this user signs in. The desktop may look in another folder than the service.
func (s *setup) signsIn() (list []string) {
	dirs := []string{s.config(), filepath.Join(s.Home, ".config")}
	if dir, err := os.UserConfigDir(); err == nil {
		dirs = append(dirs, dir)
	}
	for _, dir := range dirs {
		if path := tray.AutostartFile(dir); !slices.Contains(list, path) {
			list = append(list, path)
		}
	}
	return list
}

// signIn lets the icon come when this user signs in, unless there is a file for that already: somebody may have turned it off. The desktop
// looks in the usual folder, or in that of the service when it has the same XDG_CONFIG_HOME, and nobody knows which: so both get the file.
// undo takes the new ones away, and said is for the user. The agent works without an icon, so an error stops nothing.
func (s *setup) signIn() (made []string, undo func(), said string) {
	undo = func() {}
	if slices.ContainsFunc(s.signsIn(), there) {
		return nil, undo, ""
	}
	for _, dir := range slices.Compact([]string{filepath.Join(s.Home, ".config"), s.config()}) {
		path := tray.AutostartFile(dir)
		folder, before := there(filepath.Dir(path)), undo
		undo = func() {
			os.Remove(path)
			if !folder {
				os.Remove(filepath.Dir(path))
			}
			before()
		}
		if err := tray.Autostart(dir, s.target()); err != nil {
			s.say("The icon may not come by itself when %s signs in: %v", s.short(), err)
			continue
		}
		made = append(made, path)
	}
	if len(made) > 0 {
		said = fmt.Sprintf("On a desktop, the icon of dmc-agent comes when %s signs in. To turn that off: Show This Icon at Sign-In in its menu, or delete %s", s.short(), strings.Join(made, " and "))
	}
	return made, undo, said
}

// ofDesktop is what a program needs to find the desktop of a user and his browser. The words of a command can be seen by others, so nothing
// else of the environment of the icon goes into one.
var ofDesktop = []string{"DBUS_SESSION_BUS_ADDRESS", "DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_CONFIG_DIRS",
	"XDG_DATA_HOME", "XDG_DATA_DIRS", "XDG_CURRENT_DESKTOP", "XDG_SESSION_TYPE", "DESKTOP_SESSION", "KDE_FULL_SESSION", "KDE_SESSION_VERSION", "BROWSER", "LANG", "PATH"}

// endIcon ends the icon of this user and waits for that. again starts it from the program that is there then; nil: none was shown. It would
// not come by itself before the next sign-in.
func (s *setup) endIcon() (again func() error) {
	mine := s.mine()
	icon := func(p process) bool { return p.is(wordIcon) && mine(p.path) }
	list := processes()
	i := slices.IndexFunc(list, icon)
	if i < 0 {
		return nil
	}
	var args []string
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/environ", list[i].id))
	for v := range strings.SplitSeq(string(b), "\x00") {
		if name, _, ok := strings.Cut(v, "="); ok && slices.Contains(ofDesktop, name) {
			args = append(args, "--setenv="+v)
		}
	}
	end(icon)
	return func() error {
		// As a unit of its own: what the unit of an update has started ends with it. The name is a new one each time: that of a unit which has
		// just ended may still be taken. It ends with the desktop, as the one before, and only the icon itself does: a browser that it has
		// opened may have become one of its unit, and is not ours to end.
		all := []string{"--user", "--quiet", "--collect", fmt.Sprintf("--unit=%s-icon-%d", agentName, time.Now().UnixMilli()),
			"--property=PartOf=graphical-session.target", "--property=KillMode=process"}
		all = append(append(all, args...), s.target(), wordIcon)
		if _, err := s.System.Run(context.Background(), "systemd-run", all...); err != nil { // PATH can be another one here than where this is read
			return fmt.Errorf("the icon was not started again: %w. To start it: %s", err, command{s.target(), wordIcon})
		}
		return nil
	}
}

// ownGroup keeps a Ctrl-C in this terminal away from a command.
func ownGroup() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

// takeTurn: see turn. The home folder is locked, which keeps nobody from using it: it is there before anything is installed, and it is that of the unit
// of an update too.
func takeTurn(_, home string) (free func(), err error) {
	f, err := os.Open(home)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			err = errTaken
		}
		return nil, err
	}
	return func() {
		unix.Flock(int(f.Fd()), unix.LOCK_UN) // a program that is started at this moment has a copy of the file until it runs
		f.Close()
	}, nil
}

// afterUpdate is what systemd does when the unit of an update has ended. One that was ended by force can have stopped the agent, and nobody else would
// start it again. One that has come to its end by itself, with 0 or 1, has left all as it has to be. When the agent runs or is gone, nothing happens.
const afterUpdate = `-/bin/sh -c '[ "$EXIT_CODE" = exited ] && [ "$EXIT_STATUS" -le 1 ] || systemctl --user start ` + agentName + `.service'`

// updateUnit is the unit in which a program is changed.
const updateUnit = agentName + "-update"

// beginApart starts a program that stops the agent which starts it, and returns when it has ended.
func (s *setup) beginApart(ctx context.Context, program string, args ...string) error {
	s.System.Run(ctx, "systemctl", "--user", "reset-failed", updateUnit+".service") // as in swapApart
	all := append([]string{"--user", "--quiet", "--unit=" + updateUnit, "--property=ExecStopPost=" + afterUpdate, program}, args...)
	if _, err := s.System.Run(ctx, "systemd-run", all...); err != nil {
		return err
	}
	began := time.Now()
	for seen := began; ctx.Err() == nil; {
		out, err := s.System.Run(ctx, "systemctl", "--user", "show", updateUnit+".service", "--property=ActiveState")
		if state := strings.TrimPrefix(strings.TrimSpace(out), "ActiveState="); err == nil && (state == "inactive" || state == "failed") {
			return nil
		}
		if err == nil {
			seen = time.Now()
		} else if time.Since(seen) > unseenMost {
			return fmt.Errorf("nobody can see how the program of the update stands: %w", err)
		}
		pause := lookAgain
		if time.Since(began) > unitMost { // most have stopped this agent by then
			pause *= 10
		}
		time.Sleep(pause)
	}
	return ctx.Err()
}

// unseenMost is how long systemd may give only errors about the unit of an update. Only a test changes it.
var unseenMost = time.Minute

// syncFolder lets a new name in it outlive a power cut. An error says only that nobody knows that.
func syncFolder(dir string) {
	if f, err := os.Open(dir); err == nil {
		f.Sync()
		f.Close()
	}
}

// startApart is not needed: see beginApart.
var startApart func(program string, args ...string) (ended func() error, err error)

// serverLacks: the SSH server here is one of the system, which keeps it up to date.
func (s *setup) serverLacks(context.Context) []string { return nil }

// swapApart lets the new program take its place by itself. Then it does not matter that the session here can end with the agent. mine is the hash
// of the new program, which is this one.
func (s *setup) swapApart(ctx context.Context, staged string, mine []byte) error {
	program := staged
	if program == "" {
		program = s.target() // only its service changes
	}
	const unit = updateUnit
	s.say("%s", strings.TrimSpace(map[bool]string{true: "The repair", false: "The update"}[staged == ""]+
		" goes on by itself now, also when this session ends. "+s.awaits(s.trial(staged, false), staged))) // the unit does not hear of a new code
	os.Remove(wordsName(s.target())) // those of an update whose session was cut
	before, _ := sum(s.target())
	still := context.WithoutCancel(ctx)                                         // it goes on without this program, so somebody has to see how it ends
	s.System.Run(still, "systemctl", "--user", "reset-failed", unit+".service") // one that has failed before keeps the name
	// Not with --wait: that needs the bus of the user, which a small system does not have. All else here gets by without it.
	s.turn.give() // it is that of the unit now
	_, failed := s.System.Run(still, "systemd-run", "--user", "--quiet", "--unit="+unit, "--property=ExecStopPost="+afterUpdate, program, SwapWord)
	stop := ctx.Done()
	for end := time.Now().Add(runMost); time.Now().Before(end); {
		out, err := s.System.Run(still, "systemctl", "--user", "show", unit+".service", "--property=ActiveState")
		state := strings.TrimPrefix(strings.TrimSpace(out), "ActiveState=")
		if err == nil && (state == "inactive" || state == "failed") {
			if !s.take(0) { // what lies here is of the other one now
				if s.lost = has(s.target(), mine); s.lost {
					return nil
				}
				return fmt.Errorf("nobody can tell here how the update has ended, because %s", takenThen)
			}
			os.Remove(staged)
			b, _ := os.ReadFile(wordsName(s.target()))
			os.Remove(wordsName(s.target()))
			first, words, _ := strings.Cut(string(b), "\n")
			switch {
			case state != "failed" && first == swapped: // also "inactive" is one that a signal has ended; and after an error of systemd-run it can have run
				for line := range strings.Lines(words) {
					s.say("%s", strings.TrimSpace(line))
				}
				return nil
			case words != "":
				return errors.New(strings.ReplaceAll(words, "\n", " "))
			case failed != nil && ctx.Err() != nil:
				failed = errStopped
			}
			return s.withoutWords(before, failed, "journalctl --user -u "+unit+" says more")
		}
		select {
		case <-stop: // it takes back what it has done by then, unless only the session here has ended
			if stop = nil; errors.Is(context.Cause(ctx), ErrGone) {
				continue
			}
			s.System.Run(still, "systemctl", "--user", "kill", "--kill-who=main", "--signal=SIGINT", unit+".service")
		case <-time.After(lookAgain):
		}
	}
	return fmt.Errorf("nobody knows how the update has ended, after %s. journalctl --user -u %s says more", view.Lasts(runMost), unit)
}

// withoutWords is for an update that has failed and does not say how: its program cannot run here, or something has ended it on its way. before
// is the hash of the program that was there. failed is why it could not be started, or nil.
func (s *setup) withoutWords(before []byte, failed error, more string) error {
	now, err := sum(s.target())
	works := s.wait(context.Background(), false, s.Waits.Start) == "" // see afterUpdate: it may begin just now
	stays := works && err == nil && bytes.Equal(now, before)
	why := errors.New("the update was ended before it was done")
	switch {
	case stays && failed == nil:
		return fmt.Errorf("the one before stays, because the new one could not be started or was ended. %s", more)
	case stays && failed == errStopped:
		return fmt.Errorf("%w. The one before stays", failed)
	case stays:
		return fmt.Errorf("the one before stays, because the update could not be started: %w", failed)
	case failed == errStopped:
		why = failed
	case failed != nil:
		why = fmt.Errorf("the update did not end as it should: %w", failed)
	}
	if works {
		return fmt.Errorf("%w. An agent runs, and %s may be another program than before. %s", why, s.target(), more)
	}
	return fmt.Errorf("%w. No agent runs. Type the same line again, which puts it right. %s", why, more)
}

// here is the system and the account.
func (s *setup) here(ctx context.Context) []host.Step {
	b, _ := os.ReadFile(s.System.Root + "/etc/os-release")
	steps := []host.Step{{Name: "Linux", State: host.StepOK, Text: systemName(string(b)) + ", 64-bit"}, s.account("not root")}
	if _, err := s.System.Run(ctx, "systemctl", "--user", "show", "--property=Version"); err != nil {
		steps = append(steps, host.Step{Name: "Services", State: host.StepFail,
			Text: fmt.Sprintf("systemd does not answer to %s: %v. dmc-agent is a service of the account, and needs it. Sign in as %s itself, not with su", s.short(), err, s.short())})
	}
	return steps
}

// systemName reads /etc/os-release.
func systemName(text string) string {
	words := map[string]string{}
	for line := range strings.Lines(text) {
		if name, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			words[name] = strings.Trim(value, `"'`)
		}
	}
	if words["NAME"] == "" {
		return "of a kind that is not known"
	}
	return strings.TrimSpace(words["NAME"] + " " + words["VERSION_ID"])
}

// space is what this account can still write there.
func space(dir string) (int64, error) {
	var f unix.Statfs_t
	if err := unix.Statfs(dir, &f); err != nil {
		return 0, fmt.Errorf("cannot see how much is free in %s: %w", dir, err)
	}
	return int64(f.Bavail) * int64(f.Frsize), nil
}

// mountPoint is where the file system of a folder begins.
func mountPoint(dir string) string {
	device := func(dir string) (uint64, bool) {
		i, err := os.Stat(dir)
		if err != nil {
			return 0, false
		}
		st, ok := i.Sys().(*syscall.Stat_t)
		return uint64(st.Dev), ok
	}
	own, ok := device(dir)
	for ok && filepath.Dir(dir) != dir {
		if above, is := device(filepath.Dir(dir)); !is || above != own {
			break
		}
		dir = filepath.Dir(dir)
	}
	return dir
}

// carried counts the sessions that come to the SSH server from this computer itself: that is how the agent brings them.
func carried(port int64) (n int) {
	for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, _ := os.ReadFile(file)
		n += established(string(b), port)
	}
	return n
}

// established counts the open connections to a port on this computer itself, in the form of /proc/net/tcp.
func established(text string, port int64) (n int) {
	for line := range strings.Lines(text) {
		f := strings.Fields(line) // number, own address, other address, state
		if len(f) < 4 || f[3] != "01" {
			continue
		}
		at, p, _ := strings.Cut(f[1], ":")
		if p == fmt.Sprintf("%04X", port) && (at == "0100007F" || at == "0000000000000000FFFF00000100007F" || at == "00000000000000000000000001000000") {
			n++
		}
	}
	return n
}

// RefuseRights says why these rights are the wrong ones.
func RefuseRights() string {
	if os.Geteuid() == 0 {
		return "Type this as the person who uses this computer, without sudo."
	}
	return ""
}

// environment is what the commands of systemd need: one that ssh starts does not always have it.
func environment() []string {
	env := os.Environ()
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		env = append(env, fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/%d", os.Getuid()))
	}
	return env
}

// find returns where a program is: in PATH, or at one of the fixed places. PATH of an account often lacks /usr/sbin.
func (s *setup) find(name string, places ...string) string {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if runs(filepath.Join(dir, name)) {
			return filepath.Join(dir, name)
		}
	}
	for _, p := range places {
		if runs(s.System.Root + p) {
			return p
		}
	}
	return ""
}

func runs(path string) bool {
	i, err := os.Stat(path)
	return err == nil && i.Mode().IsRegular() && i.Mode()&0o111 != 0
}

// ---- processes ----

// endMost is how long a process may take to end by itself.
const endMost = 10 * time.Second

// end ends all processes of this user that are meant, but never this one.
func end(meant func(process) bool) {
	again := func(signal syscall.Signal) (some bool) {
		for _, p := range processes() {
			if p.id != os.Getpid() && meant(p) && syscall.Kill(p.id, signal) == nil {
				some = true
			}
		}
		return some
	}
	if !again(syscall.SIGTERM) {
		return
	}
	for until := time.Now().Add(endMost); time.Now().Before(until); time.Sleep(lookAgain) {
		if !again(0) {
			return
		}
	}
	again(syscall.SIGKILL)
}

// processes are those of which this account may see the program.
func processes() (list []process) {
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		id, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		path, err := os.Readlink("/proc/" + e.Name() + "/exe")
		if err != nil {
			continue
		}
		b, _ := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if args := strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"); len(b) > 0 {
			list = append(list, process{id, strings.TrimSuffix(path, " (deleted)"), args[1:]})
		}
	}
	return list
}

// ---- what goes with dmc-agent uninstall ----

func (s *setup) services() []string { return []string{agentName} }

func (s *setup) belongings() (files, others []string) {
	target := s.target()
	files = []string{target, stagedName(target), wordsName(target), backName(target)}
	for n := range mostBefore {
		files = append(files, beforeName(target, n))
	}
	files = append(files, host.PartName(stagedName(target)))
	for _, path := range s.signsIn() {
		if tray.Starts(path, target) {
			files = append(files, path)
		} else if there(path) {
			others = append(others, "the file "+path+" for the sign-in, which this program has not written")
		}
	}
	return append(files, filepath.Dir(s.Files.Config), filepath.Dir(s.Files.Key), filepath.Dir(s.Files.Status)), others
}

// atWork tells whether the service of the agent has something that runs.
func (s *setup) atWork(string) bool { return s.agentWorks() }

// away says why the drive of a folder that is not there is not there either; empty: it is. at is the folder in which the drive was mounted.
// Without that only the home folder is known to be there.
func (s *setup) away(folder, at string) string {
	if at == "" {
		if rel, err := filepath.Rel(s.Home, folder); err == nil && filepath.IsLocal(rel) {
			return ""
		}
		return "it is not there, and its drive may be away"
	}
	b, _ := os.ReadFile("/proc/self/mountinfo")
	spaces := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) > 4 && spaces.Replace(f[4]) == filepath.Clean(at) {
			return ""
		}
	}
	return "its drive is not there"
}

// These are for Windows, where the menu of the icon can keep the agent from starting at the sign-in.
func (s *setup) off(context.Context, defined) ([]string, error) { return nil, nil }
func (s *setup) turnOn(context.Context, []string) (undo func() error, err error) {
	return func() error { return nil }, nil
}
func (s *setup) serveAgain(context.Context, []string) (undo func()) { return nil }
func (s *setup) serverAnswers(context.Context) bool                 { return true }

// throughServer: here a program goes on when its session ends, see outlive in agentcli.
func (s *setup) throughServer() bool { return false }

// mine tells whether a program is this one or a former one of it. The system says the path of a program without the links on the way to it.
func (s *setup) mine() func(path string) bool {
	targets := []string{s.target()}
	if dir, err := filepath.EvalSymlinks(filepath.Dir(s.target())); err == nil {
		targets = append(targets, filepath.Join(dir, filepath.Base(s.target())))
	}
	return func(path string) bool {
		return slices.ContainsFunc(targets, func(t string) bool { return path == t || strings.HasPrefix(path, t+".") })
	}
}

func (s *setup) clear(path string) (left []string, err error) {
	if left, err = clearLinks(path, ""); err != nil {
		return left, err
	}
	return left, os.RemoveAll(path)
}

// behindLinks is the name of a folder without the links on the way to it.
func behindLinks(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

// leaves names what was added here with a yes, or may have been, and stays.
func (s *setup) leaves(ctx context.Context) (list []string) {
	s.linger(ctx)
	if s.have.always {
		list = append(list, "lingering of "+s.short()+". To end it: loginctl disable-linger")
	}
	keys := filepath.Join(s.Home, ".ssh", "authorized_keys")
	b, _ := os.ReadFile(keys)
	for line := range strings.Lines(string(b)) {
		if strings.HasSuffix(strings.TrimSpace(line), " "+mark) {
			list = append(list, "the key for jobs, in "+keys+": the line that ends with "+mark)
			break
		}
	}
	if program := s.find("sshd", "/usr/sbin/sshd"); program != "" {
		list = append(list, "the SSH server, "+program)
	}
	if program := s.find("docker", "/usr/bin/docker"); program != "" {
		text := "Docker, " + program
		if groups, _ := s.System.Run(ctx, "id", "-nG", s.asked(ctx)); slices.Contains(strings.Fields(groups), "docker") {
			text += ", and " + s.short() + " in the group docker"
		}
		list = append(list, text)
	}
	return list
}

// closesDirect is the command that takes back what a firewall was opened with for direct connections: the one of dmc-agent direct off. Package
// agentcli has that, and may not be imported here.
func closesDirect(port int64) string { return fmt.Sprintf("sudo ufw delete allow %d/tcp", port) }
