package setup

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/sys/unix"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

const insideJobs = "container jobs"

// parts looks at all that jobs need beside the agent, and says what was found or where it was looked for. It changes nothing.
func (s *setup) parts(ctx context.Context) (list []part) {
	s.have = have{key: s.Key.text == ""}
	if s.jobs() {
		list = append(list, s.server(ctx)...)
	}
	list = append(list, s.linger(ctx))
	if s.Key.text != "" {
		list = append(list, s.keyForJobs())
	}
	if s.Docker {
		list = append(list, s.docker(ctx)...)
	}
	if path := s.System.Root + "/dev/kvm"; s.jobs() && unix.Access(path, unix.F_OK) == nil && unix.Access(path, unix.R_OK|unix.W_OK) != nil {
		text := "/dev/kvm is there, and " + s.short() + " may not use it. For jobs with virtual machines, an administrator can add this account to the group kvm"
		if name := s.realName(ctx); name != "" {
			text = fmt.Sprintf("/dev/kvm is there, and %s may not use it. For jobs with virtual machines: %s, then restart this computer", s.short(), command{"sudo", "usermod", "-aG", "kvm", name})
		}
		list = append(list, none("KVM", "%s", text))
	}
	return list
}

// realName is the name of this account for a command that changes its rights; empty: nobody can tell it. That of s.user can come from the
// environment, when the account is not in /etc/passwd.
func (s *setup) realName(ctx context.Context) string {
	out, err := s.System.Run(ctx, "id", "-un")
	if name := strings.TrimSuffix(out, "\n"); err == nil && name != "" && name[0] != '-' && !strings.ContainsFunc(name, unicode.IsControl) {
		return name
	}
	return ""
}

// asked is the name with which the system is asked about this account.
func (s *setup) asked(ctx context.Context) string { return cmp.Or(s.realName(ctx), s.user) }

func none(name, format string, args ...any) part {
	return part{Step: host.Step{Name: name, State: host.StepNone, Text: fmt.Sprintf(format, args...)}}
}

func good(name, format string, args ...any) part {
	return part{Step: host.Step{Name: name, State: host.StepOK, Text: fmt.Sprintf(format, args...)}}
}

// unit returns the first of these units that the system has, and whether it runs. One that runs is better than one that only is there.
func (s *setup) unit(ctx context.Context, names ...string) (found string, active bool) {
	for _, name := range names {
		out, err := s.System.Run(ctx, "systemctl", "show", name, "--property=LoadState,ActiveState")
		if err != nil || !strings.Contains(out, "LoadState=loaded") {
			continue
		}
		if strings.Contains(out, "ActiveState=active") {
			return name, true
		}
		if found == "" {
			found = name
		}
	}
	return found, false
}

// command is one word after the other: the name of an account can have a space.
type command []string

// String is the command as somebody types it in a shell.
func (c command) String() string {
	words := slices.Clone(c)
	for i, w := range words {
		if w == "" || strings.ContainsFunc(w, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:@%+=,", r))
		}) {
			words[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
	}
	return strings.Join(words, " ")
}

// sudo runs a command with the rights of an administrator, exactly as the question has shown it. sudo asks for the password by itself.
func (s *setup) sudo(ctx context.Context, c command) error {
	if s.find("sudo", "/usr/bin/sudo") == "" {
		return fmt.Errorf("there is no sudo here. An administrator can type: %s", c[1:])
	}
	return s.System.Show(ctx, c[0], c[1:]...)
}

// managers install packages on systems without apt. What they do is only named.
var managers = []struct{ program, install string }{{"dnf", "sudo dnf install"}, {"pacman", "sudo pacman -S"}, {"zypper", "sudo zypper install"}, {"apk", "sudo apk add"}}

// byHand says how to install a package where there is no apt.
func (s *setup) byHand(names map[string]string) string {
	for _, m := range managers {
		if s.find(m.program, "/usr/bin/"+m.program, "/sbin/"+m.program) != "" {
			name := names[m.program]
			if name == "" {
				name = names[""]
			}
			return m.install + " " + name
		}
	}
	return "install the package " + names[""] + " with the tool of this system"
}

func (s *setup) hasApt() bool { return s.find("apt-get", "/usr/bin/apt-get") != "" }

// ---- the SSH server ----

var installServer = command{"sudo", "apt-get", "install", "openssh-server"}

func (s *setup) server(ctx context.Context) (list []part) {
	const name = "SSH server"
	program := s.find("sshd", "/usr/sbin/sshd", "/usr/local/sbin/sshd")
	unit, active := s.unit(ctx, "ssh.service", "sshd.service", "ssh.socket", "sshd.socket")
	ports := []int64{}
	for _, text := range sshdValues(s.System.Root, "Port") {
		if n, err := strconv.ParseInt(text, 10, 64); err == nil {
			ports = append(ports, n)
		}
	}
	if len(ports) == 0 {
		ports = append(ports, 22)
	}
	if s.own.SSHPort != nil { // somebody can have chosen another one, and that stays
		ports = append([]int64{*s.own.SSHPort}, ports...)
	}
	for _, port := range ports {
		if port > 0 && greets(port) {
			s.have.server, s.have.port = true, port
			break
		}
	}
	runs := map[bool]string{true: "runs", false: "does not run"}[active]
	switch {
	case s.have.server:
		what := "a server that is in none of the usual places"
		if program != "" {
			what = program
		}
		if unit != "" {
			what += ", " + unit + " " + runs
		}
		list = append(list, good(name, "%s, port %d", what, s.have.port))
		for _, kind := range []string{"ed25519", "ecdsa", "rsa"} { // as ssh prefers them
			if s.have.print = hostKey(s.System.Root + sshdFolder + "/ssh_host_" + kind + "_key.pub"); s.have.print != "" {
				break
			}
		}
		if v := sshdValues(s.System.Root, "PasswordAuthentication"); (program != "" || unit != "") && (len(v) == 0 || !strings.EqualFold(v[0], "no")) {
			list = append(list, none("Passwords", "this SSH server also lets people in with a password. To end that: PasswordAuthentication no in %s/sshd_config", sshdFolder))
		}
	case program != "" || unit != "":
		text := "no sshd in PATH or /usr/sbin"
		if program != "" {
			text = program
		}
		if unit != "" {
			text += ", " + unit + " " + runs
		} else {
			text += ", no ssh.service"
		}
		list = append(list, none(name, "there in part: %s, and nothing answers on port %d. Put that right yourself, for example: sudo systemctl enable --now %s", text, ports[len(ports)-1], first(unit, "ssh.service")))
	case !s.hasApt():
		list = append(list, none(name, "not found: no sshd in PATH or /usr/sbin, no ssh.service. To add it: %s", s.byHand(map[string]string{"": "openssh-server", "pacman": "openssh", "zypper": "openssh"})))
	default:
		p := none(name, "not found: no sshd in PATH or /usr/sbin, no ssh.service")
		p.jobs = true
		p.ask = &question{
			found: "no sshd in PATH or /usr/sbin, no ssh.service", does: "Installs", what: "openssh-server, with: " + installServer.String(),
			changes: []string{"a system service, and port 22 is open in every network of this computer",
				"Who knows the password of an account here can sign in with it too, unless this system forbids that."},
			without: s.name() + " is measured but takes no job", ask: "Install the SSH server?",
		}
		p.do = func(ctx context.Context) error {
			if err := s.sudo(ctx, installServer); err != nil {
				return err
			}
			for end := time.Now().Add(s.Waits.Server); !greets(22) && time.Now().Before(end) && ctx.Err() == nil; {
				time.Sleep(lookAgain)
			}
			return nil
		}
		list = append(list, p)
	}
	return list
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// ---- it runs while nobody is signed in ----

func (s *setup) linger(ctx context.Context) part {
	name := s.asked(ctx)
	out, err := s.System.Run(ctx, "loginctl", "show-user", name, "--property=Linger")
	s.have.always = err == nil && strings.TrimSpace(out) == "Linger=yes"
	if err != nil { // it knows only those who are signed in, or who linger
		_, err := os.Lstat(s.System.Root + "/var/lib/systemd/linger/" + name)
		s.have.always = err == nil
	}
	if s.have.always {
		return good("Start", "with the computer: lingering is on")
	}
	p := none("Start", "only when %s signs in: lingering is off", s.short())
	p.first = true
	p.ask = &question{
		title: "Start without sign-in",
		found: "lingering is off for " + s.short(), does: "Runs", what: "loginctl enable-linger",
		changes: []string{"services of " + s.short() + " start with the computer and go on after sign-out"},
		without: s.name() + " is connected only while " + s.short() + " is signed in", ask: "Let the agent start with the computer?",
	}
	p.do = func(ctx context.Context) error {
		if err := s.System.Show(ctx, "loginctl", "enable-linger"); err != nil {
			name := s.realName(ctx)
			if name == "" {
				return fmt.Errorf("%w. An administrator can turn on lingering for this account. The system does not tell its name, so there is no command here", err)
			}
			return fmt.Errorf("%w. An administrator can type: %s", err, command{"sudo", "loginctl", "enable-linger", name})
		}
		return nil
	}
	return p
}

// ---- the key for jobs ----

// skipsMark: see asRead.
const skipsMark = false

func (s *setup) keyForJobs() part {
	const name = "Key for jobs"
	dir := filepath.Join(s.Home, ".ssh")
	path := filepath.Join(dir, "authorized_keys")
	if v := sshdValues(s.System.Root, "AuthorizedKeysFile"); len(v) > 0 && !slices.ContainsFunc(v, func(one string) bool {
		return one == ".ssh/authorized_keys" || one == "%h/.ssh/authorized_keys" || one == path
	}) {
		return none(name, "the SSH server here reads its keys from %s, and not from %s. Whoever looks after it has to add this one: %s", strings.Join(v, " "), path, strings.TrimSpace(s.Key.line()))
	}
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return none(name, "%v", err)
	}
	others, _ := s.Key.others(b)
	if s.Key.in(b) {
		for _, p := range []string{s.Home, dir, path} {
			if i, err := os.Stat(p); err == nil && i.Mode().Perm()&0o022 != 0 {
				return none(name, "in %s, but others can write to %s, so the SSH server does not trust it. Type: %s", path, p, command{"chmod", "go-w", p})
			} else if err == nil {
				if st, ok := i.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() && st.Uid != 0 {
					return none(name, "in %s, but %s belongs to another account, so the SSH server does not trust it", path, p)
				}
			}
		}
		s.have.key, s.have.others, s.have.keys = true, others, path
		return good(name, "in %s", path)
	}
	p := none(name, "not in %s", path)
	p.jobs = true
	p.ask = &question{
		found: path + " without this key", does: "Adds", what: "one line, " + s.Key.Fingerprint(),
		changes: append([]string{"who has that key can sign in here as " + s.short()}, already(others)...),
		without: s.name() + " is measured but takes no job", ask: "Add the key?",
	}
	p.do = func(context.Context) error {
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err != nil {
			return err
		}
		_, err = f.WriteString(s.Key.add(b))
		return errors.Join(err, f.Close())
	}
	return p
}

// ---- Docker ----

var installDocker = command{"sudo", "apt-get", "install", "docker.io"}

func (s *setup) docker(ctx context.Context) []part {
	const name = "Docker"
	program := s.find("docker", "/usr/bin/docker")
	unit, active := s.unit(ctx, "docker.service")
	again := s.typed("install --docker")
	switch {
	case program == "" && unit == "":
		const nothing = "no docker in PATH or /usr/bin, no docker.service"
		s.have.why = "Docker is not installed"
		s.have.later = fmt.Sprintf("To add Docker later: %s, then restart this computer. After that, on your PC:", again)
		if !s.hasApt() {
			by := s.byHand(map[string]string{"": "docker", "dnf": "moby-engine"})
			s.have.later = fmt.Sprintf("To add Docker later: %s, then %s. After that, on your PC:", by, again)
			return []part{none(name, "not found: %s. To add it: %s", nothing, by)}
		}
		p := none(name, "not found: %s", nothing)
		p.ask = &question{
			found: nothing, does: "Installs", what: "docker.io, with: " + installDocker.String(),
			changes: []string{"a system service, virtual networks and firewall rules of Docker"},
			without: "no container jobs here", ask: "Install Docker?",
		}
		p.do = func(ctx context.Context) error { return s.sudo(ctx, installDocker) }
		return []part{p}
	case program == "":
		s.have.why, s.have.later = "there is a docker.service and no program docker", fmt.Sprintf("When that is right: %s. After that, on your PC:", again)
		return []part{none(name, "there in part: %s, and no docker in PATH or /usr/bin. Put that right yourself", unit)}
	}
	soon, stop := context.WithTimeout(ctx, dockerMost)
	defer stop()
	version, err := s.System.Run(soon, program, "version", "--format", "{{.Server.Version}}")
	if err == nil {
		s.have.inside = true
		if st, _ := s.status(); st != nil && st.Docker != nil && !*st.Docker {
			s.have.inside, s.have.why = false, "Docker answers, but the agent has not seen it yet"
			s.have.later = "When that stays so, restart this computer. After that, on your PC:"
		}
		return []part{good(name, "%s, version %s answers", program, strings.TrimSpace(version))}
	}
	if !strings.Contains(version+err.Error(), "permission denied") {
		where := "no docker.service"
		if unit != "" {
			where = unit + map[bool]string{true: " runs", false: " does not run"}[active]
		}
		s.have.why, s.have.later = "Docker does not answer", fmt.Sprintf("When Docker answers: %s. After that, on your PC:", again)
		return []part{none(name, "there in part: %s, %s, and Docker does not answer. Put that right yourself, for example: sudo systemctl enable --now docker", program, where)}
	}
	groups, _ := s.System.Run(ctx, "id", "-nG", s.asked(ctx))
	if slices.Contains(strings.Fields(groups), "docker") {
		s.have.why, s.have.later = "the right to use Docker counts only after a restart of this computer", "Restart this computer. After that, on your PC:"
		return []part{none(name, "%s, and %s is in the group docker since the last start. That counts after a restart of this computer", program, s.short())}
	}
	account := s.realName(ctx)
	if account == "" {
		s.have.why, s.have.later = s.short()+" may not use Docker", fmt.Sprintf("When an administrator has added this account to the group docker, restart this computer, and type %s. After that, on your PC:", again)
		return []part{none("Docker right", "%s is there, and %s may not use it. The system does not tell the name of this account, so nothing is offered here", program, s.short())}
	}
	join := command{"sudo", "usermod", "-aG", "docker", account}
	s.have.why, s.have.later = s.short()+" may not use Docker", fmt.Sprintf("To change that later: %s, then restart this computer. After that, on your PC:", again)
	p := none("Docker right", "%s is there, and %s may not use it", program, s.short())
	p.ask = &question{
		title: "Right to use Docker",
		found: program + ", and " + s.short() + " is not in the group docker", does: "Runs", what: join.String(),
		changes: []string{s.short() + " gets into the group docker, which is as good as root.", "The agent sees Docker only after a restart of this computer."},
		without: "no container jobs here", ask: "Let " + s.short() + " use Docker?",
	}
	p.do = func(ctx context.Context) error { return s.sudo(ctx, join) }
	return []part{p}
}

// dockerMost is how long Docker may take to answer.
const dockerMost = 15 * time.Second

func (s *setup) readyFor() string {
	text := "Ready for Linux jobs"
	if s.have.always {
		text += ", also while nobody is signed in."
	} else {
		text += " while " + s.short() + " is signed in."
	}
	if s.Docker && s.have.inside {
		text += " Container jobs too: Docker answers."
	}
	return text
}

// dockerData is the drive that containers write to.
func (s *setup) dockerData() (where string, free int64) {
	const folder = "/var/lib/docker"
	if _, err := os.Stat(s.System.Root + folder); err != nil {
		return "", 0
	}
	where = mountPoint(s.System.Root + folder)
	free, _ = space(where)
	return where, free
}

func driveOf(folder string) string { return mountPoint(folder) }
