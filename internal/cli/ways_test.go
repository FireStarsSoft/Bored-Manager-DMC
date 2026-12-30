package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

const (
	behindDoor = "hostname win-2\nproxycommand dmc connect %h\nhostkeyalias win-2-jobs\n"
	hello      = `{"hold":1,"version":"9.9.9"}` + "\n"
)

// tries is a computer with an ssh for jobs, whose ways a test can break. They are noted in the order in which they are tried.
type tries struct {
	*testing.T
	*ways
	says         string           // ssh -G
	wrong        map[string]error // for a way: it does not start
	silent, ends map[string]bool  // it starts and hangs, or ends
	answer       door.Answer
	no           error  // of the door
	usualSays    string // ssh -G of the usual one, when that says something else
	turned       error  // how it is to look there
	all, notes   []string
	conns        []net.Conn
}

// name is how a test knows a way.
func (w *tries) name(with link.With) string {
	name := "usual ssh"
	if with.SSH != "" {
		name = "fast"
	}
	switch options := strings.Join(with.Options, " "); {
	case strings.Contains(options, "HostName=192.0.2.7 -o Port=7444"):
		return name + " direct"
	case strings.HasPrefix(options, "-o ProxyCommand='"+with.SSH+"' ") && strings.Contains(options, `'connect' '--pass'`):
		return name + " past dmc"
	case options != "":
		w.Errorf("options %q", options)
	}
	return name
}

func (w *tries) connect(name string) (io.ReadWriteCloser, error) {
	w.all = append(w.all, name)
	if err := w.wrong[name]; err != nil {
		return nil, err
	}
	here, there := net.Pipe()
	w.conns = append(w.conns, here, there)
	go func() {
		switch {
		case w.silent[name]:
		case w.ends[name]:
			there.Close()
		default:
			io.WriteString(there, hello)
		}
	}()
	return here, nil
}

func newTries(t *testing.T, direct, fast bool) *tries {
	w := &tries{T: t, says: behindDoor, answer: door.Answer{OK: true, At: "192.0.2.7:7444"}, wrong: map[string]error{}, silent: map[string]bool{}, ends: map[string]bool{}}
	w.ways = &ways{alias: "win-2", self: "/opt/dmc", direct: direct, fast: fast, conf: &conf.Client{JobSSH: "/opt/ssh", Command: conf.Link{Controller: "lab-1", Program: "~/dmc"}},
		say:   func(text string) { w.notes = append(w.notes, text) },
		usual: func(context.Context) (io.ReadWriteCloser, error) { return w.connect("usual") },
		known: func(_ context.Context, with link.With) (string, error) {
			if with.SSH == "" && w.usualSays != "" {
				return w.usualSays, nil
			}
			return w.says, w.wrong["-G "+w.name(with)]
		},
		open: func(_ context.Context, with link.With) (io.ReadWriteCloser, error) { return w.connect(w.name(with)) },
		ask: func(_ context.Context, machine string) (door.Answer, error) {
			w.all = append(w.all, "ask "+machine)
			return w.answer, w.no
		},
		look: func(_ context.Context, at netip.AddrPort) error {
			w.all = append(w.all, "look "+at.String())
			return w.turned
		},
	}
	t.Cleanup(func() {
		for _, c := range w.conns {
			c.Close()
		}
	})
	return w
}

// goes connects, and says what was tried for that and what was said.
func (w *tries) goes() (tried, said string) {
	w.Helper()
	w.all, w.notes = nil, nil
	conn, err := w.dial(w.Context())
	if err != nil {
		w.Fatal(err)
	}
	b := make([]byte, len(hello))
	if _, err := io.ReadFull(conn, b); err != nil || string(b) != hello {
		w.Errorf("the greeting is %q, %v", b, err)
	}
	conn.Close()
	return strings.Join(w.all, ", "), strings.Join(w.notes, "\n")
}

func TestWays(t *testing.T) {
	const looked = "ask win-2, look 192.0.2.7:7444, "
	for name, c := range map[string]struct {
		direct, fast bool
		change       func(w *tries)
		first, again string
		says         string // empty: nothing
		lines        int    // at most so many are said; 0: any number
	}{
		"none is asked for":     {first: "usual", again: "usual"},
		"direct":                {direct: true, first: looked + "usual ssh direct", again: looked + "usual ssh direct"},
		"direct with the other": {direct: true, fast: true, first: looked + "fast direct", again: looked + "fast direct"},
		"past dmc":              {fast: true, first: "fast past dmc", again: "fast past dmc"},
		"no door in the way":    {direct: true, fast: true, change: func(w *tries) { w.says = "hostname 192.0.2.8\nproxycommand none\n" }, first: "fast", again: "fast"},
		"another program":       {direct: true, fast: true, change: func(w *tries) { w.says = "hostname win-2\nproxycommand nc %h 22\n" }, first: "usual", again: "usual"},
		"another computer":      {direct: true, fast: true, change: func(w *tries) { w.says = "hostname win-2\nproxyjump lab-9\n" }, first: "usual", again: "usual"},
		"dmc with more words": {direct: true, fast: true, change: func(w *tries) { w.says = "hostname win-2\nproxycommand dmc connect --socket x win-2\n" },
			first: "usual", again: "usual"},

		"the ssh is not there": {fast: true, change: func(w *tries) { w.wrong["-G fast"] = errors.New("no file") }, first: "usual", again: "usual", says: "the usual one takes its place: /opt/ssh -G win-2: no file"},
		"it does not start": {fast: true, change: func(w *tries) { w.wrong["fast past dmc"] = errors.New("no memory") }, first: "fast past dmc, usual", again: "usual",
			says: "the usual one takes its place: no memory"},
		"it ends": {fast: true, change: func(w *tries) { w.ends["fast past dmc"] = true }, first: "fast past dmc, usual", again: "usual", says: "the usual one takes its place: the connection was cut"},
		"it hangs": {fast: true, change: func(w *tries) { w.silent["fast past dmc"] = true }, first: "fast past dmc, usual", again: "usual",
			says: "the usual one takes its place: nothing has answered in 20 s"},
		"it cannot carry a name": {fast: true, change: func(w *tries) { w.conf.Command.Program = `C:\dmc` }, first: "usual", again: "usual", says: "cannot be in a command"},

		"it is off": {direct: true, fast: true, change: func(w *tries) { w.no = errors.New("win-2 says: " + wire.NoDirect) }, first: "ask win-2, fast past dmc", again: "fast past dmc",
			says: "no direct connection to win-2, so the data goes through the controller: win-2 says: direct connections are off"},
		"a firewall": {direct: true, change: func(w *tries) { w.turned = errors.New("timeout") }, first: "ask win-2, look 192.0.2.7:7444, usual", again: "usual", says: "A firewall may be in the way"},
		"another address": {direct: true, fast: true, change: func(w *tries) { w.turned = errTurnedAway }, first: "ask win-2, look 192.0.2.7:7444, fast past dmc", again: "fast past dmc",
			says: "192.0.2.7:7444 has cut this computer off at once"},
		"the address is none": {direct: true, change: func(w *tries) { w.answer.At = "-oProxyCommand=x:1" }, first: "ask win-2, usual", again: "usual",
			says: "does not say in a way that can be read"},
		"another key": {direct: true, fast: true, change: func(w *tries) { w.ends["fast direct"], w.ends["usual ssh direct"] = true, true },
			first: looked + "fast direct, look 192.0.2.7:7444, usual ssh direct, fast past dmc", again: "fast past dmc", says: "no direct connection"},
		"only the usual ssh has the key": {direct: true, fast: true, change: func(w *tries) { w.ends["fast direct"] = true },
			first: looked + "fast direct, look 192.0.2.7:7444, usual ssh direct", again: looked + "usual ssh direct",
			says: "the ssh for jobs in client.toml does not get to win-2, and the usual one takes its place: the connection was cut", lines: 1},
		"the usual ssh goes to another machine": {direct: true, fast: true, change: func(w *tries) {
			w.ends["fast direct"] = true
			w.usualSays = "hostname win-3\nproxycommand dmc connect %h\nhostkeyalias win-3-jobs\n"
		}, first: looked + "fast direct, fast past dmc", again: "fast past dmc", says: "no direct connection"},
		"the usual ssh does not name the key": {direct: true, fast: true, change: func(w *tries) {
			w.ends["fast direct"] = true
			w.usualSays = "hostname win-2\nproxycommand dmc connect %h\n"
		}, first: looked + "fast direct, fast past dmc", again: "fast past dmc", says: "no direct connection"},
		"the key has no name": {direct: true, change: func(w *tries) { w.says = "hostname win-2\nproxycommand dmc connect %h\n" }, first: "usual", again: "usual",
			says: "has no HostKeyAlias"},
		"the other ssh is not there, but the direct way is": {direct: true, fast: true, change: func(w *tries) { w.wrong["-G fast"] = errors.New("no file") },
			first: looked + "usual ssh direct", again: looked + "usual ssh direct", says: "the usual one takes its place"},
		"nothing works but the usual one": {direct: true, fast: true, change: func(w *tries) {
			w.silent["fast direct"], w.ends["usual ssh direct"], w.ends["fast past dmc"] = true, true, true
		},
			first: looked + "fast direct, look 192.0.2.7:7444, usual ssh direct, fast past dmc, usual", again: "usual", says: "no direct connection to win-2"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newTries(t, c.direct, c.fast)
				if c.change != nil {
					c.change(w)
				}
				if tried, said := w.goes(); tried != c.first || !strings.Contains(said, c.says) || c.says == "" && said != "" || c.lines > 0 && strings.Count(said, "\n") >= c.lines {
					t.Errorf("it tries %s\nwant     %s\nand says %q", tried, c.first, said)
				}
				if tried, said := w.goes(); tried != c.again || said != "" {
					t.Errorf("the next time it tries %s\nwant                   %s\nand says %q", tried, c.again, said)
				}
			})
		})
	}
}

// Nobody waits any more: then no other way is tried, and nothing is said about one.
func TestStoppedOnAnotherWay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTries(t, false, true)
		w.silent["fast past dmc"] = true
		ctx, stop := context.WithCancel(t.Context())
		time.AfterFunc(3*time.Second, stop)
		if conn, err := w.dial(ctx); conn != nil || !errors.Is(err, context.Canceled) || len(w.all) != 1 || len(w.notes) != 0 {
			t.Errorf("%v, %v; it has tried %q and says %q", conn, err, w.all, w.notes)
		}
	})
}

// Without the two entries, or with a way to the controller of which nothing is known, there is only the usual way.
func TestWhenThereAreOtherWays(t *testing.T) {
	old := thereBy
	defer func() { thereBy = old }()
	usual, win2 := 0, &view.Machine{Name: "win-2", Kind: view.KindWindows, Direct: true}
	thereBy = func(string, bool) link.Dialer {
		return func(context.Context) (io.ReadWriteCloser, error) { usual++; return nil, nil }
	}
	for _, l := range []conf.Link{{}, {Controller: "local", Program: "dmc"}, {Connect: []string{"x"}}} {
		d := &desk{conf: &conf.Client{Command: l, JobSSH: filepath.Join(t.TempDir(), "none")}}
		var errs bytes.Buffer
		n := usual
		if d.onward(streams{errs: &errs}, true)("win-2", win2)(t.Context()); usual != n+1 || errs.Len() != 0 {
			t.Errorf("%+v: %d times the usual one, %s", l, usual-n, &errs)
		}
	}
	// The real one, with an ssh that is not there.
	d := &desk{conf: &conf.Client{Command: conf.Link{Controller: "lab-1", Program: "dmc"}, JobSSH: filepath.Join(t.TempDir(), "none")}}
	var errs bytes.Buffer
	dial := d.onward(streams{errs: &errs}, false)("win-2", win2)
	dial(t.Context())
	dial(t.Context())
	if usual != 5 || strings.Count(errs.String(), "dmc: the ssh for jobs in client.toml does not get to win-2, and the usual one takes its place: ") != 1 || strings.Count(errs.String(), "\n") != 1 {
		t.Errorf("%d times the usual one, %s", usual, &errs)
	}
}

// A direct connection is only tried where the controller says that they are on. Else nothing of that is started, and nothing is said about it.
func TestDirectOnlyWhereItIsOn(t *testing.T) {
	old := thereBy
	defer func() { thereBy = old }()
	usual := 0
	thereBy = func(string, bool) link.Dialer {
		return func(context.Context) (io.ReadWriteCloser, error) { usual++; return nil, nil }
	}
	// No ssh takes this alias, so whoever wants a direct way fails before anything is started, and has to say so. And this test never finds
	// the configuration of the one who runs it, or a way to a controller.
	const alias = "-win-2"
	t.Setenv("DMC_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	oldBeside := beside
	defer func() { beside = oldBeside }()
	beside = func(conf.Link, string, ...string) (link.Half, error) {
		t.Error("it asks the door")
		return nil, errors.New("no")
	}
	d := &desk{conf: &conf.Client{Command: conf.Link{Controller: "lab-1", Program: "dmc"}}}
	for _, c := range []struct {
		name, machine string // as the controller writes it
		asks          bool   // the command wants a direct way
		tries         int
	}{
		{"on", `{"name":"win-2","kind":"windows","agent":"0.4.0","direct":true}`, true, 1},
		{"off", `{"name":"win-2","kind":"windows","agent":"0.4.0"}`, true, 0},
		{"a word that needs no fast way", `{"name":"win-2","kind":"windows","agent":"0.4.0","direct":true}`, false, 0},
		{"an old agent, or an old controller", `{"name":"win-2","kind":"windows","agent":"0.3.1"}`, true, 0},
	} {
		var errs bytes.Buffer
		var m view.Machine
		if err := json.Unmarshal([]byte(c.machine), &m); err != nil {
			t.Fatal(err)
		}
		usual = 0
		dial := d.onward(streams{errs: &errs}, c.asks)(alias, &m)
		dial(t.Context())
		dial(t.Context())
		if n := strings.Count(errs.String(), "no direct connection to "+alias); usual != 2 || n != c.tries || strings.Count(errs.String(), "\n") != n {
			t.Errorf("%s: %d times the usual one, and it says %q", c.name, usual, &errs)
		}
	}
}

func TestTheQuestionForADirectConnection(t *testing.T) {
	config := filepath.Join(t.TempDir(), "client.toml")
	if err := os.WriteFile(config, []byte("machine = \"win-1\"\ncontroller = \"lab-1\"\nprogram = \"/usr/local/bin/dmc\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DMC_CONFIG", config)
	t.Cleanup(func() { beside, ownAddress = link.Beside, "" })
	ownAddress = "192.0.2.5"
	for says, c := range map[string]struct {
		end  error
		want string
	}{
		`{"ok":true,"at":"192.0.2.7:7444"}` + "\n":                    {nil, "192.0.2.7:7444 <nil>"},
		`{"ok":false,"why":"win-2 says: no"}` + "\n":                  {nil, " win-2 says: no"},
		`{"ok":false,"why":"this door does not know what..."}` + "\n": {nil, " this door does not know what..."},
		`{"t":"bye","b":{"reason":"this is no gate"}}` + "\n":         {code(0), " " + errNotOwner.Error()},
		"what a login script prints\n":                                {nil, " the connection was cut before the door has answered: EOF"},
	} {
		beside = func(l conf.Link, machine string, words ...string) (link.Half, error) {
			if l.Controller != "lab-1" || machine != "win-2" || strings.Join(words, " ") != "connect --pass --direct 192.0.2.5" {
				t.Errorf("%+v, %s, %q", l, machine, words)
			}
			return &over{Reader: strings.NewReader(says), end: c.end}, nil
		}
		a, err := askDirect(t.Context(), "win-2")
		if got := fmt.Sprint(a.At, " ", err); got != c.want {
			t.Errorf("%s: %q, want %q", says, got, c.want)
		}
	}

	// An older dmc there ends with a code, as each program with such flags does: this one too.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	beside = func(_ conf.Link, _ string, words ...string) (link.Half, error) {
		conn, err := link.To(conf.Link{Connect: append([]string{self}, words[2:]...)})(t.Context())
		if err != nil {
			return nil, err
		}
		return conn.(link.Half), nil
	}
	if a, err := askDirect(t.Context(), "win-2"); a.At != "" || err == nil || !strings.Contains(err.Error(), "has to be a newer one") {
		t.Errorf("an older dmc on the machine of the controller: %+v, %v", a, err)
	}

	// On the machine of the controller. No flag of this kind goes to the door without --pass, and none that means everybody gets past it.
	socket, asked := standDoor(t, door.Answer{OK: true, At: "192.0.2.7:7444"})
	out, errs, exit := main("connect", "win-2", "--pass", "--direct", "192.0.2.5,192.0.2.6", "--socket", socket)
	if exit != 0 || out != `{"ok":true,"at":"192.0.2.7:7444"}`+"\n" || errs != "" {
		t.Errorf("code %d, %s%s", exit, out, errs)
	}
	if got := <-asked; got != `{"want":"direct","machine":"win-2","from":["192.0.2.5","192.0.2.6"]}`+"\n" {
		t.Errorf("it asks %s", got)
	}
	if _, errs, exit := main("connect", "win-2", "--direct", "192.0.2.5"); exit != 2 || !strings.Contains(errs, "--pass") {
		t.Errorf("without --pass: code %d, %s", exit, errs)
	}
}

// The port of an agent takes everybody for a moment, and only then sees who it is.
func TestALookAtThePort(t *testing.T) {
	stand := func(meets func(net.Conn)) netip.AddrPort {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				meets(c)
			}
		}()
		return l.Addr().(*net.TCPAddr).AddrPort()
	}
	if err := lookAt(t.Context(), stand(func(c net.Conn) { t.Cleanup(func() { c.Close() }) })); err != nil {
		t.Errorf("one that lets this computer in: %v", err)
	}
	if err := lookAt(t.Context(), stand(func(c net.Conn) { c.Close() })); err != errTurnedAway {
		t.Errorf("one that does not know this computer: %v", err)
	}
	breaks := stand(func(c net.Conn) { c.(*net.TCPConn).SetLinger(0); c.Close() })
	for range 5 { // the end comes out of the dial or of the read, as it happens
		if err := lookAt(t.Context(), breaks); err != errTurnedAway {
			t.Fatalf("one that breaks it off: %v", err)
		}
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	if err := lookAt(t.Context(), l.Addr().(*net.TCPAddr).AddrPort()); err == nil || err == errTurnedAway {
		t.Errorf("nobody listens: %v", err)
	}
}

// Which end comes first is not in the hands of a test, so each error is built here.
func TestWhatAResetIs(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"a reset":                    {syscall.ECONNRESET, true},
		"the number of Windows":      {syscall.Errno(10054), runtime.GOOS == "windows"},
		"nobody listens":             {syscall.ECONNREFUSED, false},
		"nobody listens, on Windows": {syscall.Errno(10061), false},
		"nothing answers in time":    {os.ErrDeadlineExceeded, false},
	} {
		inner := c.err
		if no, ok := inner.(syscall.Errno); ok { // as package net wraps it
			inner = os.NewSyscallError("connect", no)
		}
		if got := wasReset(&net.OpError{Op: "dial", Net: "tcp4", Err: inner}); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestOwnAddresses(t *testing.T) {
	list := ownAddresses()
	if len(list) == 0 {
		t.Skip("this computer is in no network")
	}
	if _, err := wire.Comers(list); err != nil {
		t.Errorf("%q: %v", list, err)
	}
	for _, a := range list {
		if strings.HasPrefix(a, "127.") || strings.HasPrefix(a, "169.254.") {
			t.Errorf("%s leads to no other computer", a)
		}
	}
}

// The way that a job takes is the one of its runner, also when it is come back to.
func TestTheWayOfARunner(t *testing.T) {
	var got []string
	there := func(alias string, m *view.Machine) link.Dialer {
		got = append(got, fmt.Sprint(alias, " to ", m.Name, " ", m.Direct))
		return nil
	}
	drives := []view.Drive{{Name: "c"}}
	a := &view.Answer{Machines: []view.Machine{{Name: "win-2", Kind: view.KindWindows, Drives: drives, Direct: true}, {Name: "win-2/wsl", Kind: view.KindWSL, Parent: "win-2"}, {Name: "linux-1", Kind: "linux", Drives: drives}},
		Runners: []view.Runner{{Name: "big", Machine: "win-2", SSH: "win-2-jobs"}, {Name: "inside", Machine: "win-2/wsl", SSH: "win-2-jobs"}, {Name: "linux-1", Machine: "linux-1", SSH: "linux-1"}}}
	if _, _, err := wayTo(a, "big", there); err != nil {
		t.Error(err)
	}
	if _, _, err := wayBack(a, &view.Job{ID: "j1", Runner: "linux-1"}, there); err != nil {
		t.Error(err)
	}
	if _, _, err := wayBack(a, &view.Job{ID: "j2", Runner: "inside"}, there); err != nil {
		t.Error(err)
	}
	if strings.Join(got, ", ") != "win-2-jobs to win-2 true, linux-1 to linux-1 false, win-2-jobs to win-2 true" {
		t.Errorf("%q", got)
	}
}
