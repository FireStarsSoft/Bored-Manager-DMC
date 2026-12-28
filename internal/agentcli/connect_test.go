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

// asked runs connect with a code of a door that calls this computer machine, up to the question. keys is what is typed after that.
func asked(t *testing.T, machine string) (out *screen, keys *io.PipeWriter, ended chan int) {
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
	in, keys := io.Pipe()
	t.Cleanup(func() { keys.Close() })
	out, ended = &screen{}, make(chan int, 1)
	go func() { ended <- Main(s, []string{"connect"}, in, out, out) }()
	io.WriteString(keys, j.Code()+"\n")
	for end := time.Now().Add(30 * time.Second); !strings.Contains(out.String(), "[y/N]"); time.Sleep(10 * time.Millisecond) {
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
	out, keys, ended := asked(t, "win-2\x1b]0;x\a\x1b[2K")
	io.WriteString(keys, "n\n")
	unchanged(t, out, ended)
	if text := out.String(); strings.ContainsAny(text, "\x1b\a") || !strings.Contains(text, "Connect this computer as win-2") {
		t.Errorf("%q", text)
	}
}

func TestCtrlCAtTheQuestion(t *testing.T) {
	out, _, ended := asked(t, "win-2")
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := self.Signal(os.Interrupt); err != nil {
		t.Skip("this system has no signal that a program could send: ", err)
	}
	unchanged(t, out, ended)
}
