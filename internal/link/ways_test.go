package link

import (
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
)

// gitSSH is the ssh that has a shell for its ProxyCommand: on Linux each one, on Windows that of Git.
func gitSSH(t *testing.T) string {
	t.Helper()
	path := `C:\Program Files\Git\usr\bin\ssh.exe`
	if runtime.GOOS != "windows" {
		path, _ = exec.LookPath("ssh")
	}
	if _, err := os.Stat(path); err != nil {
		t.Skip("there is no such ssh here")
	}
	return path
}

var lab = conf.Link{Controller: "lab-1", Program: "~/.local/bin/dmc"}

func TestPassing(t *testing.T) {
	got, err := Passing(filepath.FromSlash("/opt/a b/ssh"), lab, "win-2")
	want := `ProxyCommand='/opt/a b/ssh' '-T' '-o' 'BatchMode=yes' '-o' 'ConnectTimeout=10' '-o' 'ServerAliveInterval=15' '-o' 'ServerAliveCountMax=3'` +
		` '-o' 'ControlMaster=no' '-o' 'ControlPath=none' '-o' 'ClearAllForwardings=yes' '-o' 'ForwardAgent=no' '-o' 'ForwardX11=no'` +
		` 'lab-1' '$HOME/.local/bin/dmc' 'connect' '--pass' ''"'"'win-2'"'"''`
	if err != nil || got != want {
		t.Errorf("%v\n%s\nwant\n%s", err, got, want)
	}
	for _, c := range []struct {
		l       conf.Link
		machine string
	}{{lab, ""}, {lab, "-x"}, {lab, "win-2\nx"}, {conf.Link{Controller: "-oProxyCommand=x", Program: "dmc"}, "win-2"}, {conf.Link{Program: "dmc"}, "win-2"},
		{conf.Link{Controller: "lab-1\r", Program: "dmc"}, "win-2"}, {conf.Link{Controller: "lab-1"}, "win-2"}, {lab, `win\2`}} {
		if got, err := Passing("/opt/ssh", c.l, c.machine); err == nil {
			t.Errorf("%+v, %q: %s", c.l, c.machine, got)
		}
	}
}

// The real way of the words: this program, the ssh, its shell, and the program behind it. Nothing in a name does anything on that way.
func TestTheWordsArriveAsTheyAre(t *testing.T) {
	ssh := gitSSH(t)
	dir := filepath.Join(t.TempDir(), `~ it's 100%h $HOME & here`)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(dir, "ssh.exe")
	if err := os.WriteFile(inner, []byte("#!/bin/sh\nfor a; do printf '%s\\n' \"$a\"; done > \"$0.new\"\nmv \"$0.new\" \"$0.said\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	l := conf.Link{Controller: "lab-1", Program: "~/my 'own' %h/$(x)/dmc"}
	for _, machine := range []string{"win-2", "~/a", "it's 5% of %h", "$HOME `x` \"y\"; z"} {
		os.Remove(inner + ".said")
		command, err := Passing(inner, l, machine)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := ThereWith(t.Context(), "win-9", true, With{SSH: ssh, Options: []string{"-F", "none", "-o", command}})
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, conn)
		closed := conn.Close()
		if !Cut(conn) {
			t.Errorf("an ssh whose way has ended at once: %v", closed)
		}
		b, err := os.ReadFile(inner + ".said")
		want := append(Options(), "lab-1", "$HOME/my 'own' %h/$(x)/dmc", "connect", "--pass", inQuotes(machine))
		if got := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n"); err != nil || !slices.Equal(got, want) {
			t.Errorf("%v, %s\ngot  %q\nwant %q", err, Said(closed), got, want)
		}
	}
}

// The configuration of the user keeps the name under which the key is known, and with that a wrong server is refused. Nothing connects here.
func TestStraightKeepsTheName(t *testing.T) {
	ssh := gitSSH(t)
	config := filepath.Join(t.TempDir(), "config")
	text := "Host win-2\n  User anna\n  HostName elsewhere\n  Port 7\n  StrictHostKeyChecking no\n  ProxyCommand dmc connect win-2\n  HostKeyAlias win-2-jobs\n"
	if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	args, err := thereArgs("win-2", Agent(true)+" job", Straight(netip.MustParseAddrPort("192.0.2.7:7444")))
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(ssh, append([]string{"-F", config, "-G"}, args...)...).Output()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.ReplaceAll(string(out), "\r", ""), "\n")
	for _, want := range []string{"hostname 192.0.2.7", "port 7444", "user anna", "hostkeyalias win-2-jobs", "stricthostkeychecking true", "batchmode yes"} {
		if !slices.Contains(lines, want) {
			t.Errorf("ssh does not say %s", want)
		}
	}
	if slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "proxycommand") && l != "proxycommand none" }) {
		t.Error("it still goes through the door")
	}
}

func TestKnown(t *testing.T) {
	if says, err := (With{SSH: gitSSH(t)}).Known(t.Context(), "no-such-machine.invalid"); err != nil || !strings.Contains(says, "hostname no-such-machine.invalid") {
		t.Errorf("%v: %.200s", err, says)
	}
	for _, alias := range []string{"", "-oProxyCommand=x"} {
		if _, err := (With{}).Known(t.Context(), alias); err == nil {
			t.Errorf("%q is taken", alias)
		}
		if _, err := ThereWith(t.Context(), alias, true, With{}); err == nil {
			t.Errorf("%q is taken", alias)
		}
	}
	if _, err := ThereWith(t.Context(), "win-2", true, With{SSH: filepath.Join(t.TempDir(), "none")}); err == nil {
		t.Error("a program that is not there starts")
	}
}

// lives tells the test that this process is there, until it is not.
func lives() {
	if c, err := net.Dial("tcp4", os.Getenv("LINK_TEST_AT")); err == nil {
		c.Write([]byte("x"))
		alive = c
	}
}

var alive net.Conn

// asSSH is an ssh with another program behind it, as that of Git. The stubborn one does not end with its stdin, and with the hanging one the
// program behind it does not either.
func asSSH(what string) {
	self, _ := os.Executable()
	cmd := exec.Command(self, "stand-in", "lives")
	if what == "hanging" {
		cmd.Args = append(cmd.Args, "on")
	}
	in, _ := cmd.StdinPipe()
	cmd.Start()
	lives()
	io.Copy(io.Discard, os.Stdin)
	if what != "obedient" {
		time.Sleep(time.Minute)
	}
	in.Close()
}

// Neither the ssh nor what it has started is left, whether dmc ends it or is killed itself.
func TestNothingStaysBehind(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LINK_TEST_AT", l.Addr().String())
	both := func() (conns []net.Conn) {
		for range 2 {
			l.(*net.TCPListener).SetDeadline(time.Now().Add(20 * time.Second))
			c, err := l.Accept()
			if err != nil {
				t.Fatal(err)
			}
			c.SetDeadline(time.Now().Add(20 * time.Second))
			if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
				t.Fatal(err)
			}
			conns = append(conns, c)
		}
		return conns
	}
	gone := func(what string, conns []net.Conn) {
		for _, c := range conns {
			if _, err := c.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
				t.Errorf("%s: a process is left", what)
			}
			c.Close()
		}
	}

	t.Setenv("LINK_TEST_SSH", "stubborn")
	conn, err := ThereWith(context.Background(), "win-2", true, With{SSH: self})
	if err != nil {
		t.Fatal(err)
	}
	conns := both()
	if !Cut(conn) {
		t.Error("it had to be killed, and that is not said")
	}
	gone("closed", conns)

	t.Setenv("LINK_TEST_SSH", "hanging")
	if conn, err = ThereWith(context.Background(), "win-2", true, With{SSH: self}); err != nil {
		t.Fatal(err)
	}
	conns = both()
	Kill(conn)
	gone("killed", conns)
	conn.Close()
	Kill(conn) // it has gone, and its number may be that of another program

	for _, what := range []string{"obedient", "stubborn"} {
		if what == "stubborn" && runtime.GOOS != "windows" {
			continue // there nothing ends with a program that was killed, but an ssh ends with its stdin
		}
		t.Setenv("LINK_TEST_SSH", what)
		cmd := exec.Command(self, "stand-in", "dmc")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		conns = both()
		cmd.Process.Kill()
		cmd.Wait()
		gone("dmc is killed, "+what, conns)
	}
}
