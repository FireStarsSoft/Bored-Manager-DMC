package agentcli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// screen is what a program has printed, for somebody who reads it meanwhile.
type screen struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *screen) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(b)
}

func (s *screen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// asked runs connect with a code of a door that calls this computer machine, up to the question. ahead comes together with the code, and keys
// is what is typed after the question. That is question, or what stands in it. Nothing may be thrown away once it is there.
func asked(t *testing.T, machine, ahead, question string, args ...string) (out *screen, keys *os.File, ended chan int) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"LocalAppData", "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(name, dir)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				conn, _, err := k.Accept(context.Background(), c, nil, true)
				if err != nil {
					return // it was only looked at whether the port is open
				}
				bufio.NewReader(conn).ReadString('\n')
				json.NewEncoder(conn).Encode(wire.DoorCheck{DoorAnswer: wire.DoorAnswer{OK: true, Machine: machine}, LeftS: 600, Version: "9.9.9", Now: time.Now(), Controller: true})
			}()
		}
	}()
	j, err := pin.NewJoin(l.Addr().String(), k.Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	s := Usual()
	s.Place = func() (func(), error) { return func() {}, nil }
	in, keys, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { keys.Close() })
	out, ended = &screen{}, make(chan int, 1)
	s.Forget = func(in io.Reader) bool {
		done := forget(in)
		if strings.Contains(out.String(), question) {
			t.Errorf("an answer can be thrown away: %s", out)
		}
		return done
	}
	go func() { ended <- Main(s, append([]string{"connect"}, args...), in, out, out) }()
	io.WriteString(keys, j.Code()+"\n"+ahead)
	for end := time.Now().Add(30 * time.Second); !strings.Contains(out.String(), question); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("there is no question: %s", out)
		}
	}
	return out, keys, ended
}

func unchanged(t *testing.T, out *screen, ended chan int) {
	t.Helper()
	select {
	case code := <-ended:
		if code != codeNo || !strings.Contains(out.String(), "Nothing was changed, and the code is still good.") {
			t.Errorf("code %d, %s", code, out)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("it still waits: %s", out)
	}
	files, err := host.UserFiles()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(files.Config); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("agent.toml: %v", err)
	}
}

func TestTheNameFromTheDoorIsCleaned(t *testing.T) {
	out, keys, ended := asked(t, "win-2\x1b]0;x\a\x1b[2K", "", "[y/N]")
	io.WriteString(keys, "n\n")
	unchanged(t, out, ended)
	if text := out.String(); strings.ContainsAny(text, "\x1b\a") || !strings.Contains(text, "Connect this computer as win-2") {
		t.Errorf("%q", text)
	}
}

// A yes that came with the code was none to a question that nobody had seen.
func TestAYesBeforeTheQuestionOfConnect(t *testing.T) {
	out, keys, ended := asked(t, "win-2", "y\ny\n", "[y/N]")
	io.WriteString(keys, "n\n")
	unchanged(t, out, ended)
}

// The page has no other question than the line with the steps, and may answer as soon as it has read it.
func TestTheLineForThePageIsTheQuestion(t *testing.T) {
	out, keys, ended := asked(t, "win-2", "y\ny\n", "}\n", "--"+pageFlag)
	io.WriteString(keys, "n\n")
	unchanged(t, out, ended)
	n := 0
	for line := range strings.Lines(out.String()) {
		var l looked
		if strings.HasPrefix(line, "{") && json.Unmarshal([]byte(line), &l) == nil && l.Machine == "win-2" && len(l.Steps) > 0 {
			n++
		}
	}
	if n != 1 || strings.Contains(out.String(), "[y/N]") {
		t.Errorf("%s", out)
	}
}

func TestCtrlCAtTheQuestion(t *testing.T) {
	out, _, ended := asked(t, "win-2", "", "[y/N]")
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := self.Signal(os.Interrupt); err != nil {
		t.Skip("this system has no signal that a program could send: ", err)
	}
	unchanged(t, out, ended)
}
