package setup

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

var asking = []string{"/query"}

// tasks are those of the bench, as schtasks prints them. server is the SSH server that such a task has started, and serverPath its program.
var (
	tasks      map[string]string
	server     net.Listener
	serverPath string
	sshdDead   bool // it is started, and does not answer
)

// serverID is the process of the server: it is none of this computer.
const serverID = -7391

func (b *bench) prepare() {
	tasks, server, sshdDead = map[string]string{}, nil, false
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(b.T, err)
	l.Close()
	oldPort, oldDistros, oldDocker, oldSSH, oldProcesses, oldTerminate := firstPort, distros, dockerAnswers, openSSH, processes, terminate
	firstPort = int64(l.Addr().(*net.TCPAddr).Port)
	distros, dockerAnswers = func() []distro { return nil }, func() bool { return false }
	processes = func() []process {
		if server == nil {
			return oldProcesses()
		}
		return append(oldProcesses(), process{id: serverID, path: serverPath})
	}
	terminate = func(p process) bool {
		if p.id != serverID {
			return oldTerminate(p)
		}
		server.Close()
		server = nil
		return true
	}

	var z bytes.Buffer
	w := zip.NewWriter(&z)
	for _, name := range append([]string{"LICENSE.txt"}, serverPrograms...) {
		f, err := w.Create("OpenSSH-Win64/" + name)
		must(b.T, err)
		io.WriteString(f, "this is "+name)
	}
	must(b.T, w.Close())
	sum := sha256.Sum256(z.Bytes())
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(z.Bytes()) }))
	openSSH.from, openSSH.sum, openSSH.sums = site.URL, hex.EncodeToString(sum[:]), map[string]string{}
	for _, name := range serverPrograms {
		sum := sha256.Sum256([]byte("this is " + name))
		openSSH.sums[name] = hex.EncodeToString(sum[:])
	}
	b.Cleanup(func() {
		site.Close()
		if server != nil {
			server.Close()
		}
		firstPort, distros, dockerAnswers, openSSH, processes, terminate = oldPort, oldDistros, oldDocker, oldSSH, oldProcesses, oldTerminate
	})
}

// notThere is how schtasks ends when it does not know a task: with 1, as after every error, and with /hresult so that it can be told.
type notThere int

func (n notThere) Error() string {
	return "schtasks: ERROR: The system cannot find the file specified."
}
func (n notThere) ExitCode() int { return int(n) }

// system is Windows as far as its commands go.
func (b *bench) system(_ context.Context, name string, args ...string) (string, error) {
	base := filepath.Base(name)
	if base == "ssh-keygen.exe" || base == "sshd.exe" {
		if _, err := os.Stat(name); err != nil {
			return "", err
		}
		path := args[len(args)-1]
		if base == "sshd.exe" {
			_, err := os.ReadFile(path)
			return "", err
		}
		k := publicKey(b.T, 9)
		os.WriteFile(path, []byte("a key of a test"), 0o600)
		return "", os.WriteFile(path+".pub", []byte(k.kind+" "+k.text+"\n"), 0o600)
	}
	if name != ofWindows("schtasks.exe") {
		b.Errorf("an unknown command: %s %v", name, args)
		return "", errors.New("unknown")
	}
	task := args[2]
	text, there := tasks[task]
	if !there && args[0] != "/create" {
		if args[len(args)-1] == "/hresult" {
			return "", notThere(0x80070002)
		}
		return "", notThere(1)
	}
	switch args[0] {
	case "/query":
		return text, nil
	case "/create":
		c, err := os.ReadFile(args[4])
		if err != nil {
			return "", err
		}
		var wide []uint16
		for i := 2; i+1 < len(c); i += 2 {
			wide = append(wide, binary.LittleEndian.Uint16(c[i:]))
		}
		tasks[task] = usualLeftOut(string(utf16.Decode(wide)))
	case "/delete":
		delete(tasks, task)
	case "/change": // it leaves out what is as usual here too
		on := "    <Enabled>false</Enabled>\r\n  </Settings>"
		text = strings.Replace(text, on, "  </Settings>", 1)
		if args[3] == "/disable" {
			text = strings.Replace(text, "  </Settings>", on, 1)
		}
		tasks[task] = text
	case "/run":
		if strings.Contains(text, "<Enabled>false</Enabled>") {
			return "", errors.New("schtasks: ERROR: The task is disabled.")
		}
		if task == agentName {
			b.start()
			return "", nil
		}
		if server != nil || sshdDead {
			return "", nil
		}
		c, err := os.ReadFile((&setup{Options: b.options()}).openssh().config)
		if err != nil {
			return "", nil // the task ends at once, and that is no error of schtasks
		}
		if server, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", configPort(string(c)))); err != nil {
			server = nil
			return "", nil
		}
		t, err := readTask(text)
		must(b.T, err)
		serverPath = strings.Split(t.Exec.Arguments, `"`)[1]
		go greet(server)
	case "/end": // it ends only conhost, so the server goes on
		if task == agentName {
			b.kill()
		}
	default:
		b.Errorf("an unknown command: %s %v", name, args)
	}
	return "", nil
}

func greet(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		io.WriteString(c, "SSH-2.0-OpenSSH_for_Windows_10.4\r\n")
		c.Close()
	}
}

// usualLeftOut does what the task scheduler does with a definition: it leaves out all that is as usual.
func usualLeftOut(text string) string {
	for _, usual := range []string{"      <Enabled>true</Enabled>\r\n", "      <RunLevel>LeastPrivilege</RunLevel>\r\n",
		"    <AllowStartOnDemand>true</AllowStartOnDemand>\r\n", "    <Enabled>true</Enabled>\r\n"} {
		text = strings.ReplaceAll(text, usual, "")
	}
	return text
}

func (b *bench) updateEnds() {}

// locks keeps everybody else from a file, as a program against viruses does while it looks at one.
func (b *bench) locks(path string) (release func()) {
	b.Helper()
	release = b.opens(path, 0)
	if _, err := os.ReadFile(path); err == nil {
		release()
		b.Skip("the file could be read although it is locked")
	}
	return release
}

// opens opens a file for reading, and lets others do only what share says.
func (b *bench) opens(path string, share uint32) (release func()) {
	name, err := windows.UTF16PtrFromString(path)
	must(b.T, err)
	h, err := windows.CreateFile(name, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, 0, 0)
	must(b.T, err)
	return func() { windows.CloseHandle(h) }
}

func (b *bench) foreign() {
	tasks[agentName] = taskText("another", "S-1-5-21-1", `C:\Windows\System32\conhost.exe`, `--headless C:\Tools\other.exe agent`)
}

// service is what the system has of the agent.
func (b *bench) service() string { return tasks[agentName] }

func (b *bench) spoil() { tasks[agentName] = strings.Replace(tasks[agentName], "PT0S", "PT72H", 1) }

func (b *bench) sshPort(int64) {}

// config is where the agent looks for agent.toml.
func (b *bench) config() string { return b.files.Config }
