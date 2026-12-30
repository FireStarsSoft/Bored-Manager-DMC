package host

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
)

// Whether the owner may come directly follows the file, and the connections stay.
func TestDirectFollowsTheFile(t *testing.T) {
	s, _ := looks(t)
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	c := conf.OwnAgent{Machine: "win-2", Address: "127.0.0.1:1", Door: []pin.Fingerprint{k.Fingerprint()}}
	s.sees(t, c)
	first := s.line
	if first == nil || first.carrier.Direct == nil || first.carrier.Direct() != 0 || first.isDirect() {
		t.Fatalf("without an entry: %+v", first)
	}
	for _, port := range []int64{7444, 7445} {
		c.Direct = &port
		if s.sees(t, c); s.line != first || first.carrier.Direct() != int(port) || !first.isDirect() {
			t.Errorf("%d: the same line: %v, port %d", port, s.line == first, s.line.carrier.Direct())
		}
	}
	c.Address = "127.0.0.1:2" // the next line begins with what the file says
	if s.sees(t, c); s.line == first || s.line.carrier.Direct() != 7445 || !s.line.isDirect() {
		t.Errorf("another door: the same line: %v, port %d", s.line == first, s.line.carrier.Direct())
	}
	c.Direct = nil
	if s.sees(t, c); s.line.carrier.Direct() != 0 || s.line.isDirect() {
		t.Errorf("turned off: port %d", s.line.carrier.Direct())
	}
}

// Somebody who has come without the door works here as much as one who has come through it: an update would cut both.
func TestAnUpdateWaitsForADirectConnection(t *testing.T) {
	listen := func() net.Listener {
		t.Helper()
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	port := func(l net.Listener) int64 { return int64(l.Addr().(*net.TCPAddr).Port) }
	ssh := listen()
	go func() {
		for {
			c, err := ssh.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	free := listen()
	at := port(free)
	free.Close()

	s, said := looks(t)
	s.o.Times.Door = far.Times{Dial: 3 * time.Second, Ping: time.Second, Silent: 10 * time.Second, Stuck: 3 * time.Second, End: time.Second}
	s.o.Files.Update = filepath.Join(filepath.Dir(s.o.Files.Config), "update.json")
	if err := os.MkdirAll(filepath.Dir(s.o.Files.Key), 0o700); err != nil {
		t.Fatal(err)
	}
	k, err := pin.OpenKey(s.o.Files.Key)
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	if err := os.Chmod(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := pin.OpenKey(filepath.Join(folder, "door-key")); err != nil {
		t.Fatal(err)
	}
	pins := fmt.Sprintf(`{"format":1,"pins":[{"machine":"win-2","role":"agent","key":%q,"since":"2026-12-28T10:00:00Z"}]}`, k.Fingerprint())
	if err := os.WriteFile(filepath.Join(folder, "pins.json"), []byte(pins), 0o600); err != nil {
		t.Fatal(err)
	}
	outside, owner := listen(), listen()
	d, err := door.New(door.Options{Folder: folder, Socket: filepath.Join(folder, "none"), Owner: owner, Address: outside.Addr().String(), Version: "0.4.0",
		Listen: func() (net.Listener, error) { return outside, nil }, Limits: door.DefaultLimits(), Log: func(string) {}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { d.Serve(ctx); close(ended) }()
	t.Cleanup(func() { s.hangUp(); stop(); <-ended })

	server := port(ssh)
	s.sees(t, conf.OwnAgent{Machine: "win-2", Address: outside.Addr().String(), Door: []pin.Fingerprint{d.Fingerprint()}, SSHPort: &server, Direct: &at})
	var a door.Answer
	for end := time.Now().Add(20 * time.Second); !a.OK; time.Sleep(20 * time.Millisecond) { // until the agent stands at the door
		if time.Now().After(end) {
			t.Fatalf("nobody can come: %+v\n%s", a, strings.Join(said(), "\n"))
		}
		c, err := net.Dial("tcp4", owner.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		a = door.Answer{}
		if _, err = io.WriteString(c, `{"want":"direct","machine":"win-2","from":["127.0.0.1"]}`+"\n"); err == nil {
			err = json.NewDecoder(c).Decode(&a)
		}
		if c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	c, err := net.Dial("tcp4", a.At)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(20 * time.Second))
	b := make([]byte, 5)
	if _, err := io.WriteString(c, "hello"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "hello" {
		t.Fatalf("%q, %v", b, err)
	}
	waits := func() string {
		s.tell(t.Context())
		n := s.last
		n.State = Up // there is a door and no controller
		return present{status: &n}.waits()
	}
	if why := waits(); why != "somebody works here over SSH" {
		t.Errorf("with a direct connection it waits because %q", why)
	}
	c.Close()
	for end := time.Now().Add(20 * time.Second); waits() != ""; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the connection has ended, and it waits because %q", waits())
		}
	}
}
