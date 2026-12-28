package host

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/agent"
	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// greeter is an ssh server as far as its first words. It says them to everybody and goes on listening until it is stopped.
type greeter struct {
	port int
	stop func()
}

func greet(t *testing.T, address, words string) greeter {
	t.Helper()
	l, err := net.Listen("tcp", address)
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
			go func() {
				defer c.Close()
				io.WriteString(c, words)
				io.Copy(io.Discard, c)
			}()
		}
	}()
	return greeter{l.Addr().(*net.TCPAddr).Port, func() { l.Close() }}
}

func TestGreets(t *testing.T) {
	const here = "127.0.0.1:0"
	if err := greets(t.Context(), greet(t, here, "SSH-2.0-OpenSSH_9.9\r\n").port); err != nil {
		t.Error(err)
	}
	gone := greet(t, here, "")
	gone.stop()
	for port, want := range map[int]string{greet(t, here, "HTTP/1.1 400 Bad Request\r\n").port: `something else than SSH`, gone.port: ""} {
		if err := greets(t.Context(), port); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %q", err, want)
		}
	}
	ctx, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	if err := greets(ctx, greet(t, here, "").port); err == nil || !strings.Contains(err.Error(), "says nothing") {
		t.Errorf("a silent one: %v", err)
	}
}

// eventually waits until it is so.
func eventually(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !is(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not within 20 s: %s", what)
		}
	}
}

func TestTheSSHServerIsWatched(t *testing.T) {
	var mu sync.Mutex
	var said []string
	starts := 0
	l := &line{ask: make(chan struct{}, 1), poke: make(chan struct{}, 1)}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	defer func() { stop(); <-ended }()
	go func() {
		defer close(ended)
		l.watch(ctx, 20*time.Millisecond, func(context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			if starts++; starts > 2 {
				return errors.New("there is no such task")
			}
			return nil
		}, func(text string) {
			mu.Lock()
			defer mu.Unlock()
			said = append(said, text)
		})
	}()
	count := func() int { mu.Lock(); defer mu.Unlock(); return starts }

	time.Sleep(100 * time.Millisecond) // without a port nobody is missed
	if l.trouble() != "" || count() != 0 {
		t.Errorf("without a port: %q, %d starts", l.trouble(), count())
	}
	s := greet(t, "127.0.0.1:0", "SSH-2.0-x\r\n")
	l.setConf(conf.Agent{}, s.port)
	time.Sleep(100 * time.Millisecond)
	if l.trouble() != "" || count() != 0 {
		t.Errorf("with a server: %q, %d starts", l.trouble(), count())
	}
	s.stop()
	eventually(t, "it is missed and started again", func() bool { return l.trouble() == sshSilent && count() > 3 })
	l.setConf(conf.Agent{}, 0)
	if l.trouble() != "" {
		t.Errorf("without a port again: %q", l.trouble())
	}
	l.setConf(conf.Agent{}, greet(t, "127.0.0.1:0", "SSH-2.0-x\r\n").port)
	if l.trouble() != "" {
		t.Errorf("what the old port has not said counts for the new one: %q", l.trouble())
	}
	eventually(t, "it is there again", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.HasSuffix(strings.Join(said, "\n"), "answers again")
	})
	mu.Lock()
	defer mu.Unlock()
	if len(said) == 4 && strings.Contains(said[0], "ends them at once") { // a look came just while it stopped
		said = said[1:]
	}
	if len(said) != 3 || !strings.HasPrefix(said[0], sshSilent+" at port ") || !strings.HasSuffix(said[0], ". Its task was asked to start") || !strings.HasSuffix(said[1], ". there is no such task") {
		t.Errorf("%q", said)
	}
}

// What lasts is said once, although each connection to it has another port on this side.
func TestAServerThatResetsIsSaidOnce(t *testing.T) {
	s, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	go func() {
		for {
			c, err := s.Accept()
			if err != nil {
				return
			}
			go func() {
				time.Sleep(5 * time.Millisecond) // the other side waits for words by now
				c.(*net.TCPConn).SetLinger(0)
				c.Close()
			}()
		}
	}()
	starts := make(chan struct{}, 100)
	var said []string
	l := &line{ask: make(chan struct{}, 1), ssh: s.Addr().(*net.TCPAddr).Port}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		l.watch(ctx, 10*time.Millisecond, func(context.Context) error { starts <- struct{}{}; return nil }, func(text string) { said = append(said, text) })
	}()
	for range 10 {
		<-starts
	}
	stop()
	<-ended
	if len(said) != 1 || !strings.Contains(said[0], "ends them at once: ") || !strings.Contains(said[0], "reset") && !strings.Contains(said[0], "forcibly closed") {
		t.Errorf("%d lines: %q", len(said), said)
	}
}

// A new port is asked at once, and not only when the next look is due.
func TestANewPortIsAskedAtOnce(t *testing.T) {
	l := &line{ask: make(chan struct{}, 1)}
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	defer func() { stop(); <-ended }()
	go func() { defer close(ended); l.watch(ctx, time.Hour, nil, func(string) {}) }()
	s := greet(t, "127.0.0.1:0", "SSH-2.0-x\r\n")
	s.stop()
	time.Sleep(50 * time.Millisecond)
	l.setConf(conf.Agent{}, s.port)
	eventually(t, "the trouble", func() bool { return l.trouble() == sshSilent })
}

// A seat here, one inside WSL too, and a connection keep the computer awake. When the last one has gone, it may sleep.
func TestWhatKeepsTheComputerAwake(t *testing.T) {
	s, said := looks(t)
	held, times := 0, 0
	var fail error
	s.o.Awake = func() (func(), error) {
		if fail != nil {
			return nil, fail
		}
		held, times = held+1, times+1
		return func() { held-- }, nil
	}
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	s.sees(t, conf.OwnAgent{Machine: "win-2", Address: "127.0.0.1:1", Door: []pin.Fingerprint{k.Fingerprint()}})
	is := func(what string, want int, seats ...wire.Watch) {
		t.Helper()
		s.line.show(agent.Shown{Seats: seats})
		s.tell(t.Context())
		if held != want {
			t.Errorf("%s: held %d times, want %d", what, held, want)
		}
	}
	is("nothing", 0)
	is("a seat inside WSL", 1, wire.Watch{ID: "j1", Machine: "win-2/wsl"})
	is("two", 1, wire.Watch{ID: "j1", Machine: "win-2/wsl"}, wire.Watch{ID: "j2", Machine: "win-2"})
	is("none", 0)
	fail = errors.New("not now")
	for range 3 {
		is("Windows says no", 0, wire.Watch{ID: "j1", Machine: "win-2"})
	}
	fail = nil
	is("and then yes", 1, wire.Watch{ID: "j1", Machine: "win-2"})
	if s.end(); held != 0 || times != 2 {
		t.Errorf("at the end: held %d times, asked %d times", held, times)
	}
	count := 0
	for _, text := range *said {
		if strings.Contains(text, "may go to sleep while a job runs here: not now") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("%q", *said)
	}
}

// doorway is a door with a controller behind it, as far as an agent with one seat sees them. It comes and goes, and forgets keys.
type doorway struct {
	key   pin.Key
	agent pin.Fingerprint
	l     net.Listener

	mu     sync.Mutex
	known  bool              // the key of the agent. Guarded by mu, as below
	report *tls.Conn         // the connection that reports
	open   map[net.Conn]bool // all of them
}

func (w *doorway) serve() {
	for {
		c, err := w.l.Accept()
		if err != nil {
			return
		}
		go w.hear(c)
	}
}

func (w *doorway) hear(c net.Conn) {
	w.mu.Lock()
	var known []pin.Fingerprint
	if w.known {
		known = append(known, w.agent)
	}
	w.open[c] = true
	w.mu.Unlock()
	t, _, err := w.key.Accept(context.Background(), c, known, false)
	if err != nil {
		c.SetDeadline(time.Now().Add(time.Second))
		io.Copy(io.Discard, c) // closed with something unread in it, the no would not arrive
		c.Close()
		return
	}
	r := bufio.NewReader(t)
	ask, _ := r.ReadString('\n')
	io.WriteString(t, `{"ok":true,"machine":"win-2"}`+"\n")
	if strings.Contains(ask, wire.WantReport) {
		r.ReadString('\n') // the hello
		wire.Write(t, wire.KindWelcome, 0, wire.Welcome{Proto: wire.Proto, Version: "9.9.9", Beat: 5000, Answer: 20000, Round: 5000})
		wire.Write(t, wire.KindSeats, 0, wire.Seats{Seats: []wire.Watch{{ID: "j1", Project: "demo", Machine: "win-2"}}})
		w.mu.Lock()
		w.report = t
		w.mu.Unlock()
	}
	io.Copy(io.Discard, r)
}

// change does something, and then cuts all connections.
func (w *doorway) change(f func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f()
	for c := range w.open {
		c.Close()
	}
	clear(w.open)
}

// A seat of which nobody will say that it has ended does not keep the computer awake for ever.
func TestSeatsThatNobodyEnds(t *testing.T) {
	for name, c := range map[string]struct {
		alone time.Duration
		lost  func(*doorway)
		while bool // it is kept awake for a while
	}{
		"the controller refuses the agent": {time.Hour, func(w *doorway) {
			w.mu.Lock()
			defer w.mu.Unlock()
			wire.Write(w.report, wire.KindBye, 0, wire.Bye{Reason: "removed"})
		}, false},
		"the door does not know the key any more": {time.Hour, func(w *doorway) { w.change(func() { w.known = false }) }, false},
		"nobody answers for long":                 {2 * time.Second, func(w *doorway) { w.change(func() { w.l.Close() }) }, true},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := looks(t)
			s.o.Say = func(string) {} // several goroutines speak here
			s.o.Times.Alone = c.alone
			held := 0
			s.o.Awake = func() (func(), error) { held++; return func() { held-- }, nil }
			k, err := pin.OpenKey(s.o.Files.Key)
			if err != nil {
				t.Fatal(err)
			}
			ofDoor, err := pin.NewKey()
			if err != nil {
				t.Fatal(err)
			}
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			w := &doorway{key: ofDoor, agent: k.Fingerprint(), l: l, known: true, open: map[net.Conn]bool{}}
			go w.serve()
			defer func() { l.Close(); w.change(func() {}) }()
			s.sees(t, conf.OwnAgent{Machine: "win-2", Address: l.Addr().String(), Door: []pin.Fingerprint{ofDoor.Fingerprint()}})
			awake := func(want int) func() bool {
				return func() bool { s.tell(t.Context()); return held == want }
			}
			eventually(t, "the seat keeps it awake", awake(1))
			if c.while {
				time.Sleep(2 * c.alone) // the controller is there, so its word counts however old it is
				if !awake(1)() {
					t.Error("it may sleep although the controller is there")
				}
			}
			c.lost(w)
			if c.while {
				time.Sleep(c.alone / 4)
				if !awake(1)() {
					t.Error("it may sleep at once")
				}
			}
			eventually(t, "it may sleep", awake(0))
		})
	}
}
