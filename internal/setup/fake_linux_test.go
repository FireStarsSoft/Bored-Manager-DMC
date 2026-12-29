package setup

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
)

var asking = []string{"systemctl --user show", "is-enabled", "systemctl show", "show-user", "id -nG", "id -un", "docker version"}

// linux is what this computer has beside the files.
var linux struct {
	units   map[string]string // of the system: active or inactive
	enabled bool              // the unit of the agent
	linger  bool
	groups  string
	name    string // of this account; empty: the system cannot tell it
	docker  string // what it answers
	dockErr error
	icons   []string // which program was each icon that was started
	iconErr error
}

// update is the unit that systemd-run makes. This computer has no bus of the user.
var update struct {
	sync.Mutex
	state   string // empty: there is none
	stop    context.CancelFunc
	ended   chan struct{}
	journal []string
	dies    bool // its program is ended before it says anything
	quietly bool // and by a signal, which systemd does not call a failure
}

func (b *bench) prepare() {
	linux.units, linux.enabled, linux.linger, linux.groups, linux.docker, linux.dockErr = map[string]string{}, false, false, b.who, "", nil
	linux.icons, linux.iconErr, linux.name = nil, nil, b.who
	b.put("/etc/os-release", "NAME=\"Ubuntu\"\nVERSION_ID=\"24.04\"\nPRETTY_NAME=\"Ubuntu 24.04 LTS\"\n", 0o644)
	update.state, update.stop, update.ended, update.journal, update.dies, update.quietly = "", nil, nil, nil, false, false
	b.Cleanup(func() {
		if update.ended != nil {
			update.stop()
			<-update.ended
		}
	})
	b.sshPort(1) // nobody listens there
	b.tool("sudo")
	b.tool("apt-get")
	b.shown = b.does
}

func (b *bench) put(path, text string, mode os.FileMode) {
	must(b.T, os.MkdirAll(filepath.Dir(b.root+path), 0o755))
	must(b.T, os.WriteFile(b.root+path, []byte(text), mode))
}

func (b *bench) tool(name string) string {
	path := filepath.Join(b.dir, "bin", name)
	must(b.T, os.WriteFile(path, nil, 0o755))
	return path
}

func (b *bench) unit() string { return filepath.Join(b.home, ".config/systemd/user/dmc-agent.service") }

// does is what the commands do that somebody has said yes to.
func (b *bench) does(line string) error {
	switch {
	case line == "loginctl enable-linger":
		linux.linger = true
	case line == "sudo apt-get install docker.io":
		b.tool("docker")
		linux.units["docker.service"] = "active"
		linux.docker, linux.dockErr = "permission denied while trying to connect to the docker API", errors.New("exit status 1")
	case strings.HasPrefix(line, "sudo usermod -aG docker "):
		linux.groups += " docker"
	}
	return nil
}

// system is Linux as far as its commands go.
func (b *bench) system(_ context.Context, name string, args ...string) (string, error) {
	line := strings.Join(append([]string{filepath.Base(name)}, args...), " ")
	switch {
	case line == "systemctl --user show --property=Version":
		return "Version=255\n", nil
	case line == "systemctl --user is-enabled dmc-agent.service":
		return map[bool]string{true: "enabled\n", false: "disabled\n"}[linux.enabled], nil
	case line == "systemctl --user enable dmc-agent.service":
		linux.enabled = true
	case line == "systemctl --user disable dmc-agent.service":
		linux.enabled = false
	case line == "systemctl --user daemon-reload":
	case line == "systemctl --user start dmc-agent.service":
		if !b.works() {
			b.start()
		}
	case line == "systemctl --user stop dmc-agent.service":
		b.kill()
	case strings.HasPrefix(line, "systemctl show "):
		state, there := linux.units[args[1]]
		if !there {
			return "LoadState=not-found\nActiveState=inactive\n", nil
		}
		return "LoadState=loaded\nActiveState=" + state + "\n", nil
	case strings.HasPrefix(line, "loginctl show-user "):
		return map[bool]string{true: "Linger=yes\n", false: "Linger=no\n"}[linux.linger], nil
	case strings.HasPrefix(line, "id -nG"):
		return linux.groups + "\n", nil
	case line == "id -un":
		if linux.name == "" {
			return "", errors.New("id: exit status 1: cannot find name for user ID 1000")
		}
		return linux.name + "\n", nil
	case strings.HasPrefix(line, "docker version"):
		return linux.docker, linux.dockErr
	case strings.HasPrefix(line, "systemd-run ") && slices.ContainsFunc(args, func(a string) bool { return a == "--wait" || a == "--pipe" || a == "--pty" }):
		return "", errors.New("systemd-run: exit status 1: Failed to connect to user scope bus via local transport: No such file or directory")
	case strings.HasPrefix(line, "systemd-run --user --quiet --unit=dmc-agent-update "):
		at := slices.Index(args, SwapWord)
		if at != len(args)-1 && at != len(args)-3 {
			b.Errorf("it starts %q", line)
			return "", errors.New("unknown")
		}
		var next conf.Program
		if words := args[at+1:]; len(words) > 0 {
			next = conf.Program{Version: words[0], SHA256: words[1]}
		}
		update.Lock()
		defer update.Unlock()
		if update.state != "" && update.state != "inactive" {
			return "", errors.New("systemd-run: exit status 1: Unit dmc-agent-update.service was already loaded or has a fragment file.")
		}
		self, err := filepath.EvalSymlinks(args[at-1]) // as Linux says it to a program
		if err != nil {
			return "", err
		}
		o := b.optionsOf(self)
		o.Terminal = false
		o.Say = func(line string) { // that is the journal, which nobody reads
			update.Lock()
			defer update.Unlock()
			update.journal = append(update.journal, line)
		}
		after := ""
		for _, a := range args {
			if text, ok := strings.CutPrefix(a, "--property=ExecStopPost="); ok {
				after = text
			}
		}
		ctx, stop := context.WithCancel(context.Background()) // it does not end with who has started it
		ended := make(chan struct{})
		update.state, update.stop, update.ended = "active", stop, ended
		go func() {
			defer close(ended)
			state, code, status := "failed", "killed", "9"
			defer func() { // also when a test has ended it on its way
				b.afterwards(after, code, status)
				update.Lock()
				defer update.Unlock()
				update.state = state
			}()
			switch {
			case update.quietly:
				state, status = "inactive", "15"
			case !update.dies:
				n := Swap(ctx, o, next)
				if code, status = "exited", fmt.Sprint(n); n == OK {
					state = "inactive"
				}
			}
		}()
	case strings.HasPrefix(line, "systemd-run --user --quiet --collect --unit=dmc-agent-icon-"):
		c, _ := os.ReadFile(args[len(args)-2])
		linux.icons = append(linux.icons, string(c))
		return "", linux.iconErr
	case line == "systemctl --user show dmc-agent-update.service --property=ActiveState":
		update.Lock()
		defer update.Unlock()
		return "ActiveState=" + cmp.Or(update.state, "inactive") + "\n", nil
	case line == "systemctl --user kill --kill-who=main --signal=SIGINT dmc-agent-update.service":
		update.stop()
	case line == "systemctl --user reset-failed dmc-agent-update.service":
		update.Lock()
		defer update.Unlock()
		if update.state != "failed" {
			return "", errors.New("systemctl: exit status 1: Unit dmc-agent-update.service not loaded.")
		}
		update.state = ""
	default:
		b.Errorf("an unknown command: %s", line)
		return "", errors.New("unknown")
	}
	return "", nil
}

// afterwards runs what a unit has as its ExecStopPost, in the shell itself, with a systemctl that only writes down what it is told.
func (b *bench) afterwards(text, code, status string) {
	script, ok := strings.CutPrefix(text, "-/bin/sh -c '")
	script, whole := strings.CutSuffix(script, "'")
	if !ok || !whole || strings.ContainsAny(script, "'\\%") || strings.Contains(script, "${") { // systemd would read these
		if text != "" {
			b.Errorf("systemd does not take %q as it stands", text)
		}
		return
	}
	dir := filepath.Join(b.dir, "down", "after")
	os.MkdirAll(dir, 0o700)
	os.Remove(filepath.Join(dir, "told"))
	os.WriteFile(filepath.Join(dir, "systemctl"), []byte("#!/bin/sh\necho \"$@\" >"+filepath.Join(dir, "told")+"\n"), 0o700)
	c := exec.Command("/bin/sh", "-c", script)
	c.Env = []string{"PATH=" + dir, "EXIT_CODE=" + code, "EXIT_STATUS=" + status}
	if out, err := c.CombinedOutput(); err != nil {
		b.Errorf("%s: %v, %s", script, err, out)
	}
	if told, err := os.ReadFile(filepath.Join(dir, "told")); err == nil {
		b.run(context.Background(), "systemctl", strings.Fields(string(told))...)
	}
}

// updateEnds waits until the unit of an update has ended.
func (b *bench) updateEnds() {
	if update.ended != nil {
		<-update.ended
	}
}

// locks keeps this account from a file.
func (b *bench) locks(path string) (release func()) {
	if os.Geteuid() == 0 {
		b.Skip("root can read every file")
	}
	must(b.T, os.Chmod(path, 0))
	return func() { os.Chmod(path, 0o700) }
}

func (b *bench) foreign() {
	must(b.T, os.MkdirAll(filepath.Dir(b.unit()), 0o755))
	must(b.T, os.WriteFile(b.unit(), []byte("[Service]\nExecStart=%h/.local/bin/other agent\n"), 0o644))
}

// service is what the system has of the agent.
func (b *bench) service() string {
	c, _ := os.ReadFile(b.unit())
	return string(c)
}

func (b *bench) spoil() {
	must(b.T, os.WriteFile(b.unit(), []byte(strings.Replace(b.service(), "Restart=always\n", "", 1)), 0o644))
}

// config is where the agent looks for agent.toml: its service has the environment that the unit names, and not that of who installs it.
func (b *bench) config() string {
	dir := filepath.Join(b.home, ".config")
	if _, rest, ok := strings.Cut(b.service(), `Environment="XDG_CONFIG_HOME=`); ok {
		dir, _, _ = strings.Cut(rest, "\"\n")
		for _, pair := range []string{`\"`, `\\`, "%%"} { // as systemd reads it
			dir = strings.ReplaceAll(dir, pair, pair[1:])
		}
	}
	return filepath.Join(dir, "dmc-agent", "agent.toml")
}

// sshPort is where the SSH server of the system listens, as its configuration says.
func (b *bench) sshPort(port int64) {
	b.put("/etc/ssh/sshd_config", fmt.Sprintf("# a system of a test\nPort %d\nPasswordAuthentication no\n", port), 0o644)
}
