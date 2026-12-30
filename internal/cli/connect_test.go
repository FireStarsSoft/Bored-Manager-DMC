package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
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
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
)

// over is an ssh to the machine of the controller, and says this. Then it ends as an ssh does.
type over struct {
	io.Reader
	end    error
	closed bool
	said   bytes.Buffer
}

func (o *over) Write(b []byte) (int, error) { return o.said.Write(b) }
func (o *over) CloseWrite() error           { return nil }
func (o *over) Close() error                { o.closed = true; return o.end }

type code int

func (c code) Error() string { return fmt.Sprintf("ssh ended with code %d", int(c)) }
func (c code) ExitCode() int { return int(c) }

// mute never says anything until it is closed.
type mute struct{ net.Conn }

func (mute) CloseWrite() error { return nil }

func TestConnectOverSSH(t *testing.T) {
	config := filepath.Join(t.TempDir(), "client.toml")
	if err := os.WriteFile(config, []byte("machine = \"win-1\"\ncontroller = \"lab-1\"\nprogram = \"/usr/local/bin/dmc\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DMC_CONFIG", config)
	t.Cleanup(func() { beside = link.Beside })
	const ok = `{"ok":true}` + "\n"
	no := func(lacks string) string { return `{"ok":false,"why":"why not","lacks":"` + lacks + `"}` + "\n" }
	for name, c := range map[string]struct {
		says      string
		end       error
		code      int
		out, errs string
	}{
		"yes":                {ok + "SSH-2.0-there\n\x00\xff", nil, 0, "SSH-2.0-there\n\x00\xff", ""},
		"after a login text": {"Welcome to lab-1\n{}\n[1]\n" + strings.Repeat("x", 9000) + "\n" + ok + "SSH", nil, 0, "SSH", ""},
		"no door":            {no("door"), code(69), 69, "", "why not"},
		"no such machine":    {no("machine"), nil, 3, "", "why not"},
		"no ssh there":       {no("ssh"), nil, 3, "", "why not"},
		"no agent":           {no("agent"), nil, 69, "", "why not"},
		"no place":           {no("place"), nil, 75, "", "why not"},
		"another no":         {no("what a newer one says"), nil, 69, "", "why not"},
		"a key of CI":        {`{"t":"bye","b":{"reason":"this is no gate"}}` + "\n", code(0), 2, "", "needs your own"},
		"an older dmc there": {"", code(2), 69, "", "ssh ended with code 2"},
		"no way there":       {"", code(255), 255, "", "ssh ended with code 255"},
		"no dmc there":       {"", code(127), 127, "", "ssh ended with code 127"},
		"cut":                {"", nil, 69, "", "cut before the door has answered"},
		"words without end":  {strings.Repeat("hello\n", 1000), nil, 69, "", "no answer of a door"},
	} {
		var o *over
		beside = func(l conf.Link, machine string, words ...string) (link.Half, error) {
			if l.Controller != "lab-1" || machine != "win-2" || strings.Join(words, " ") != "connect --pass" {
				t.Errorf("%s: %+v, %s, %q", name, l, machine, words)
			}
			o = &over{Reader: strings.NewReader(c.says), end: c.end}
			return o, nil
		}
		out, errs, code := main("connect", "win-2")
		if code != c.code || out != c.out || !strings.Contains(errs, c.errs) || c.errs == "" && errs != "" || !o.closed {
			t.Errorf("%s: code %d, stdout %q, stderr %q, closed %v", name, code, out, errs, o.closed)
		}
	}

	// A key for CI leads to dmc gateway, which waits for a gate: without a limit of its own ssh would wait with it. And nothing that ssh
	// says to the machine may go there.
	defer func(d time.Duration) { doorWithin = d }(doorWithin)
	doorWithin = 50 * time.Millisecond
	here, there := net.Pipe()
	got := make(chan string, 1)
	go func() { b, _ := io.ReadAll(there); got <- string(b) }()
	beside = func(conf.Link, string, ...string) (link.Half, error) { return mute{here}, nil }
	var out, errs bytes.Buffer
	if code := Main([]string{"connect", "win-2"}, strings.NewReader("SSH-2.0-secret"), &out, &errs); code != 69 || !strings.Contains(errs.String(), "with a key for CI") {
		t.Errorf("silent: code %d, %s", code, &errs)
	}
	if text := <-got; text != "" || out.Len() != 0 {
		t.Errorf("before the door has said yes, %q went out and %q came", text, &out)
	}

	if err := os.WriteFile(config, []byte("machine = \"win-1\"\nconnect = [\"dmc\", \"gateway\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errs, code := main("connect", "win-2"); code != 2 || !strings.Contains(errs, "controller and program") {
		t.Errorf("a way of its own: code %d, %s", code, errs)
	}
}

// shortDir is a folder for a socket: its path may have 100 bytes, and that of t.TempDir has the names of the user and of the test in it.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dmc-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// standDoor is a door that says this to everybody, then what it gets once more, and keeps the questions.
func standDoor(t *testing.T, answer door.Answer) (socket string, asked chan string) {
	t.Helper()
	dir := shortDir(t)
	l, err := link.Listen(filepath.Join(dir, "run", door.SocketName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	asked = make(chan string, 10)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			r := bufio.NewReader(c)
			line, _ := r.ReadString('\n')
			asked <- line
			b, _ := json.Marshal(answer)
			c.Write(append(b, '\n'))
			c.SetReadDeadline(time.Now().Add(30 * time.Second)) // a test that hangs says so
			if answer.OK {
				rest, _ := io.ReadAll(r)
				c.Write(rest)
			}
			c.Close()
		}
	}()
	return filepath.Join(dir, "run", "control.sock"), asked
}

func TestConnectOnTheMachineOfTheController(t *testing.T) {
	t.Setenv("DMC_CONFIG", filepath.Join(t.TempDir(), "none.toml")) // it is not read
	big := strings.Repeat("0123456789", 100_000)
	run := func(args ...string) (string, string, int) {
		var out, errs bytes.Buffer
		code := Main(append([]string{"connect", "win-2"}, args...), io.MultiReader(strings.NewReader(big), soon{}), &out, &errs)
		return out.String(), errs.String(), code
	}
	socket, asked := standDoor(t, door.Answer{OK: true})
	if out, errs, code := run("--socket", socket); code != 0 || out != big || errs != "" {
		t.Errorf("code %d, %d bytes, %s", code, len(out), errs)
	}
	if got := <-asked; got != `{"want":"carry","machine":"win-2"}`+"\n" {
		t.Errorf("it asks %s", got)
	}
	// For the other dmc the answer of the door goes on.
	if out, errs, code := run("--pass", "--socket", socket); code != 0 || out != `{"ok":true}`+"\n"+big || errs != "" {
		t.Errorf("--pass: code %d, %d bytes, %s", code, len(out), errs)
	}
	socket, _ = standDoor(t, door.Answer{Why: "none", Lacks: door.LacksMachine})
	if out, errs, code := run("--socket", socket); code != 3 || out != "" || !strings.Contains(errs, "none") {
		t.Errorf("a no: code %d, %s%s", code, out, errs)
	}
	out, errs, code := run("--pass", "--socket", filepath.Join(shortDir(t), "x"))
	var a door.Answer
	if err := json.Unmarshal([]byte(out), &a); err != nil || a.OK || a.Lacks != door.LacksDoor || !strings.Contains(a.Why, "start dmc door") || code != 69 || errs == "" {
		t.Errorf("no door: code %d, %v, %+v, %s", code, err, a, errs)
	}
}

// A door that takes the question and hangs, or ends without a word. The dmc over here must not stay: its ssh may have gone long ago.
func TestConnectPassWithADoorThatDoesNotAnswer(t *testing.T) {
	t.Setenv("DMC_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	defer func(d time.Duration) { doorWithin = d }(doorWithin)
	for why, c := range map[string]struct {
		within time.Duration
		hangs  bool
	}{
		"has not answered in 0.2 s": {300 * time.Millisecond, true},
		"before it has answered":    {time.Minute, false},
	} {
		doorWithin = c.within
		dir, err := os.MkdirTemp("", "dmc-test-")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		l, err := link.Listen(filepath.Join(dir, "run", door.SocketName))
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		go func() {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			bufio.NewReader(conn).ReadString('\n')
			if c.hangs {
				io.Copy(io.Discard, conn)
				<-t.Context().Done()
			}
			time.Sleep(50 * time.Millisecond) // Windows now and then loses an end that comes at once
			conn.Close()
		}()
		var out, errs bytes.Buffer
		ended := make(chan int, 1)
		go func() {
			ended <- Main([]string{"connect", "win-2", "--pass", "--socket", filepath.Join(dir, "run", "control.sock")}, strings.NewReader(""), &out, &errs)
		}()
		select {
		case code := <-ended:
			var a door.Answer
			if err := json.Unmarshal(out.Bytes(), &a); err != nil || a.OK || a.Lacks != door.LacksDoor || !strings.Contains(a.Why, why) || code != 69 || !strings.Contains(errs.String(), why) {
				t.Errorf("%s: code %d, %v, %+v, %s", why, code, err, a, &errs)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: it is still there after 20 s", why)
		}
	}
}

// soon ends a moment after what was read before it: Windows now and then loses the end of a half that comes at once after the last write.
type soon struct{}

func (soon) Read([]byte) (int, error) { time.Sleep(50 * time.Millisecond); return 0, io.EOF }

type closed struct{}

func (closed) Write([]byte) (int, error) { return 0, errors.New("closed") }

// ssh has gone: that is no error of the way, and the way ends.
func TestConnectWhenSSHHasGone(t *testing.T) {
	t.Setenv("DMC_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	socket, _ := standDoor(t, door.Answer{OK: true})
	var errs bytes.Buffer
	if code := Main([]string{"connect", "win-2", "--socket", socket}, io.MultiReader(strings.NewReader("x"), soon{}), closed{}, &errs); code != 0 || errs.Len() != 0 {
		t.Errorf("code %d, %s", code, &errs)
	}
}
