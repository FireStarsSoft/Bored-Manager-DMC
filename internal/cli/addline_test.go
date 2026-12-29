package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// The line for Windows starts what it has loaded, and that has to be a program of Windows: this one. It only writes down its words.
func init() {
	if runtime.GOOS == "windows" && len(os.Args) > 1 && os.Args[1] == "install" {
		if os.WriteFile("words", []byte(strings.Join(os.Args[1:], "\n")), 0o600) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	// And a Linux without curl or wget still tries the line, with this program under their names.
	if name := filepath.Base(os.Args[0]); name == "curl" || name == "wget" {
		answer, err := http.Get(os.Args[len(os.Args)-1])
		if err != nil || answer.StatusCode != http.StatusOK {
			os.Stderr.WriteString("no such file\n")
			os.Exit(22)
		}
		if _, err := io.Copy(os.Stdout, answer.Body); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}

// tools returns a folder with all that the line for Linux may use, and with only one of curl and wget.
func tools(t *testing.T, loads string) string {
	dir := t.TempDir()
	for _, name := range []string{"sh", "rm", "chmod", "sha256sum", loads} {
		path, err := exec.LookPath(name)
		if err != nil && name == loads {
			t.Logf("no %s here: a stand-in takes its place", name)
			path, err = os.Executable()
		}
		if err == nil {
			err = os.Symlink(path, filepath.Join(dir, name))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestInstallLines(t *testing.T) {
	v := invitation{address: "192.0.2.10:7443", hash: strings.Repeat("ab", 32), code: "dmc-join-1.AbC-_9", key: "AAAAC3Nz+/8="}
	for _, c := range []struct {
		kind, more, want string
		only             bool
	}{
		{"windows", "", `powershell -NoProfile -Command "cd ~; rm dmc-agent.exe -ea 0; curl.exe -fsSo dmc-agent.exe http://192.0.2.10:7443/w; if (-not (Test-Path dmc-agent.exe)) { 'The controller did not give the file. Wait a minute, check the network, then paste this line again.' } elseif ((Get-FileHash dmc-agent.exe).Hash -eq 'HASH') { .\dmc-agent.exe install --join dmc-join-1.AbC-_9 --jobs AAAAC3Nz+/8= } else { 'Not the file that the controller named, or not all of it. Paste this line again. When that does not help, get a new line on your PC.' }"`, false},
		{"linux", "--docker", `cd ~ && rm -f dmc-agent && u=http://192.0.2.10:7443/l && (curl -fsS $u || wget -qO- $u) > dmc-agent && echo 'HASH  dmc-agent' | sha256sum -c && chmod +x dmc-agent && ./dmc-agent install --join dmc-join-1.AbC-_9 --jobs AAAAC3Nz+/8= --docker`, false},
		{"linux", "", `cd ~ && rm -f dmc-agent && u=http://192.0.2.10:7443/l && (curl -fsS $u || wget -qO- $u) > dmc-agent && echo 'HASH  dmc-agent' | sha256sum -c && chmod +x dmc-agent && ./dmc-agent install`, true},
	} {
		one := v
		one.kind, one.more = c.kind, c.more
		if c.only {
			one.code, one.key = "", ""
		}
		got, err := one.line()
		if err != nil || got != strings.ReplaceAll(c.want, "HASH", v.hash) {
			t.Errorf("%v\n%s\nwant\n%s", err, got, c.want)
		}
	}
	for name, change := range map[string]func(v *invitation){
		"address": func(v *invitation) { v.address = "192.0.2.10:7443/x; reboot" },
		"hash":    func(v *invitation) { v.hash = "ab'; reboot; '" },
		"code":    func(v *invitation) { v.code = "dmc-join-1.x y" },
		"key":     func(v *invitation) { v.key = "AAAA;reboot" },
	} {
		one := v
		if change(&one); true {
			if text, err := one.line(); err == nil {
				t.Errorf("%s: %s", name, text)
			}
		}
	}
}

// shells are where a person may paste the line here. Each gets it on stdin, as if it was typed.
func shells(t *testing.T) (names []string) {
	want := []string{"bash", "dash", "sh", "zsh"}
	if runtime.GOOS == "windows" {
		want = []string{"cmd", "powershell"}
	}
	for _, name := range want {
		if _, err := exec.LookPath(name); err == nil {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		t.Skip("there is no shell here")
	}
	return names
}

// The lines in a real shell, with a server here in place of the door. The home folder is one of the test: the line removes and starts a
// file there.
func TestInstallLinesInAShell(t *testing.T) {
	good, kind := []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > words\n"), view.KindLinux
	if runtime.GOOS == "windows" {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		if good, err = os.ReadFile(self); err != nil {
			t.Fatal(err)
		}
		kind = view.KindWindows
	}
	sum := sha256.Sum256(good)
	served := good
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if served == nil || r.URL.Path != map[string]string{view.KindLinux: "/l", view.KindWindows: "/w"}[kind] {
			http.NotFound(w, r)
			return
		}
		w.Write(served)
	}))
	defer server.Close()
	dead := httptest.NewServer(nil)
	dead.Close()

	ways := map[string]string{"": os.Getenv("PATH")}
	if kind == view.KindLinux {
		ways = map[string]string{"curl": tools(t, "curl"), "wget": tools(t, "wget")}
	}
	for _, shell := range shells(t) {
		for loads, path := range ways {
			for _, c := range []struct {
				name   string
				serves []byte
				from   *httptest.Server
				runs   bool
				says   map[string]string
			}{
				{"the right file", good, server, true, map[string]string{view.KindLinux: "dmc-agent: OK"}},
				{"another file", append([]byte("x"), good...), server, false, map[string]string{view.KindWindows: "Not the file that the controller named", view.KindLinux: "dmc-agent: FAILED"}},
				{"a refusal", nil, server, false, map[string]string{view.KindWindows: "The controller did not give the file"}},
				{"no answer", good, dead, false, map[string]string{view.KindWindows: "The controller did not give the file"}},
			} {
				home := t.TempDir()
				run := func(line string) string {
					args := map[string][]string{"cmd": {"/d", "/q"}, "powershell": {"-NoProfile", "-Command", "-"}}[shell]
					cmd := exec.Command(shell, args...) // looked up in the PATH of the test itself
					cmd.Dir = home
					cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "HOMEDRIVE="+filepath.VolumeName(home), "HOMEPATH="+strings.TrimPrefix(home, filepath.VolumeName(home)),
						"LOCALAPPDATA="+home, "APPDATA="+home, "PATH="+path)
					cmd.Stdin = strings.NewReader(line + "\n")
					out, _ := cmd.CombinedOutput()
					return string(out)
				}
				where := map[string]string{view.KindLinux: "cd; pwd", view.KindWindows: `powershell -NoProfile -Command "cd ~; (pwd).Path"`}[kind]
				real, err := filepath.EvalSymlinks(home)
				if err != nil {
					t.Fatal(err)
				}
				if at := run(where); !strings.Contains(at, home) && !strings.Contains(at, real) {
					t.Fatalf("%s: the home folder is not that of the test, so the line is not tried: %s", shell, at)
				}
				// One from before must not be started in place of one that has not come.
				old := filepath.Join(home, map[string]string{view.KindLinux: "dmc-agent", view.KindWindows: "dmc-agent.exe"}[kind])
				if err := os.WriteFile(old, good, 0o700); err != nil {
					t.Fatal(err)
				}
				served = c.serves
				line, err := invitation{kind: kind, address: strings.TrimPrefix(c.from.URL, "http://"), hash: hex.EncodeToString(sum[:]), code: "dmc-join-1.AbC-_9", key: "AAAAC3Nz+/8="}.line()
				if err != nil {
					t.Fatal(err)
				}
				said := run(line)
				words, _ := os.ReadFile(filepath.Join(home, "words"))
				want := ""
				if c.runs {
					want = "install\n--join\ndmc-join-1.AbC-_9\n--jobs\nAAAAC3Nz+/8="
				}
				if strings.TrimSpace(string(words)) != want || !strings.Contains(said, c.says[kind]) {
					t.Errorf("%s with %q, %s: it was started with %q\n%s", shell, loads, c.name, words, said)
				}
			}
		}
	}
}

// Where there is no home folder to go to, the line does nothing at all: what has the same name in the folder of that moment is of somebody else.
func TestTheLineWithoutAHomeFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("there it is PowerShell")
	}
	asked := 0
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
	defer server.Close()
	line, err := invitation{kind: view.KindLinux, address: strings.TrimPrefix(server.URL, "http://"), hash: strings.Repeat("ab", 32)}.line()
	if err != nil {
		t.Fatal(err)
	}
	without := slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "HOME=") })
	for _, shell := range shells(t) {
		for _, unset := range []bool{false, true} {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "dmc-agent"), []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
			pastes := func(text string) (string, error) {
				cmd := exec.Command(shell)
				cmd.Dir = dir
				if cmd.Env = without[:len(without):len(without)]; !unset {
					cmd.Env = append(cmd.Env, "HOME="+filepath.Join(dir, "none"))
				}
				cmd.Stdin = strings.NewReader(text + "\n")
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			if unset {
				// Some shells ask the system then, and find the real folder of whoever runs this test. The line must not work there.
				if to, err := pastes("cd ~ && pwd"); err == nil {
					t.Logf("%s finds %s without HOME", shell, to)
					continue
				}
			}
			out, _ := pastes(line)
			if is, _ := os.ReadFile(filepath.Join(dir, "dmc-agent")); string(is) != "mine" || asked > 0 {
				t.Errorf("%s, no HOME %v: the file is %q, and the controller was asked %d times\n%s", shell, unset, is, asked, out)
			}
		}
	}
}

func TestWhetherSSHLeadsThroughTheAgent(t *testing.T) {
	self := filepath.FromSlash("C:/my tools/bin/dmc-0.3.0.exe")
	for says, want := range map[string]bool{
		"user anna\nhostname win-2\nproxycommand C:/tools/bin/dmc.exe connect %h\nhostkeyalias win-2\n": true,
		"hostname win-2\r\nproxycommand dmc connect %h\r\n":                                             true,
		"hostname win-2\nproxycommand /opt/tools/dmc connect win-2\n":                                   true,
		"hostname 192.0.2.7\nproxycommand /opt/tools/dmc connect %n\n":                                  true,
		"hostname 192.0.2.7\nproxycommand /opt/tools/dmc connect %k\nhostkeyalias win-2\n":              true,
		"hostname win-2\nproxycommand \"C:/my tools/bin/dmc-0.3.0.exe\" connect \"%h\"\n":               true,
		"hostname win-2\nproxycommand \"/opt/100%% mine/dmc\" connect %h\n":                             true,
		"hostname win-2\nproxycommand none\n":                                                           false,
		"hostname win-2\n":                                                                              false,
		"":                                                                                              false,
		"hostname 192.0.2.7\nproxycommand dmc connect %h\n":                                             false,
		"hostname win-2\nproxycommand dmc connect win-3\n":                                              false,
		"hostname win-2\nproxycommand dmc connect\n":                                                    false,
		"hostname win-2\nproxycommand dmc drop win-2\n":                                                 false,
		"hostname win-2\nproxycommand ssh -W %h:%p lab-1\n":                                             false,
		"hostname win-2\nproxycommand nc connect win-2\n":                                               false,
		"hostname win-2\nproxycommand /opt/dmc/nc connect win-2\n":                                      false,
		"hostname win-2\nproxyjump lab-1\n":                                                             false,
		"hostname win-2\nlocalcommand dmc connect win-2\n":                                              false,
		"hostname win-2\nproxycommand dmc connect win-2 || nc 192.0.2.7 22\n":                           false,
	} {
		if got := leads("win-2", "win-2", self, says); got != want {
			t.Errorf("%v for\n%s", got, says)
		}
	}
	// An alias that is not the name of the machine.
	if !leads("big", "win-2", self, "hostname big\nproxycommand dmc connect win-2\n") || leads("big", "win-2", self, "hostname big\nproxycommand dmc connect %h\n") {
		t.Error("the alias counts, and not the machine")
	}
}

// What dmc agent add proposes is what it accepts afterwards.
func TestItsOwnEntryLeads(t *testing.T) {
	for _, program := range []string{"/opt/dmc", "/opt/my tools/100%/dmc-0.3.0", "/opt/dmc.exe"} {
		for _, name := range [][2]string{{"win-2", "win-2"}, {"big", "win-2"}, {"Big-Box", "Big-Box"}} {
			alias, machine := name[0], name[1]
			text, err := entry{alias: alias, machine: machine, program: program}.text()
			if err != nil {
				t.Fatal(err)
			}
			says := "hostname " + strings.ToLower(alias) + "\n" // so does ssh
			for line := range strings.Lines(text) {
				if key, value, _ := strings.Cut(strings.TrimSpace(line), " "); key == "ProxyCommand" {
					says += "proxycommand " + value + "\n"
				}
			}
			if !leads(alias, machine, program, says) {
				t.Errorf("%s for %s:\n%s", program, alias, text)
			}
		}
	}
}
