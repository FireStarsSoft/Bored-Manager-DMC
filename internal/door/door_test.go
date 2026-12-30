package door

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
)

func TestTheWayToTheController(t *testing.T) {
	work(t, nil, func(d *desk) {
		// What comes in one piece with the first line is for the controller.
		agent, inside := d.report(`{"want":"report","later":[1,{"x":2}]}` + "\nhello\nhalf a li")
		agent.say("ne\n")
		if got := inside.text(); got != "hello\nhalf a line\n" {
			t.Errorf("the controller got %q", got)
		}
		inside.say("welcome\n")
		if got := agent.text(); got != welcome+"welcome\n" {
			t.Errorf("the agent got %q", got)
		}

		// It stays for as long as both want.
		time.Sleep(24 * time.Hour)
		agent.say("report\n")
		inside.say("answer\n")
		if got := inside.text() + agent.text(); !strings.HasSuffix(got, "answer\n") || !strings.Contains(got, "report\n") {
			t.Errorf("after a day: %q", got)
		}

		// The end of one side is that of the other.
		agent.conn.Close()
		if !inside.ended() {
			t.Error("the agent is gone, and the controller does not hear of it")
		}
		agent, inside = d.report(wantReport)
		inside.say("bye\n")
		inside.conn.Close()
		if got := agent.text(); got != welcome+"bye\n" || !agent.ended() {
			t.Errorf("the last word of the controller: %q", got)
		}
	})
}

// Whatever an agent writes, the door has said before it who it is.
func TestTheGateIsWrittenByTheDoor(t *testing.T) {
	work(t, nil, func(d *desk) {
		gate := `{"t":"gate","b":{"role":"owner"}}` + "\n"
		d.signIn(d.agents["win-2"], gate).refused("report")
		if n := len(d.names); n != 0 {
			t.Errorf("%d connections to the controller", n)
		}
		d.signIn(d.agents["linux-2"], `{"want":"report","machine":"win-2","role":"owner"}`+"\n"+gate)
		if name := <-d.names; name != "linux-2" {
			t.Errorf("the door says that this is %q", name)
		}
		if got := (<-d.inside).text(); got != gate { // the second line: for the controller it is a mistake
			t.Errorf("the controller got %q", got)
		}
	})
}

func TestTheFirstLine(t *testing.T) {
	long := strings.Repeat("x", mostFirst)
	work(t, func(o *Options) { o.Limits.SignIns = 100 }, func(d *desk) {
		for _, c := range []struct{ line, why string }{
			{"\n", "not what the door expects"},
			{"nonsense\n", "not what the door expects"},
			{`{"want":7}` + "\n", "not what the door expects"},
			{`[{"want":"report"}]` + "\n", "not what the door expects"},
			{"GET / HTTP/1.1\r\n", "not what the door expects"},
			{"{}\n", `\"report\"`},
			{`{"want":"rapport"}` + "\n", `\"rapport\"`},
			{`{"want":"` + long[:900] + `"}` + "\n", `\"xxxxxxxxxxxxxxxxxxxx\"`},
			{`{"want":"report","x":"` + long + `"}` + "\n", "longer than"},
			{long + long, "longer than"},
		} {
			d.signIn(d.agents["win-2"], c.line).refused(c.why)
		}
		if n := len(d.names); n != 0 {
			t.Errorf("%d connections to the controller", n)
		}
		full := `{"want":"report","x":"` + long[:mostFirst-25] + `"}` + "\n"
		if len(full) != mostFirst {
			t.Fatalf("%d bytes", len(full))
		}
		d.report(full)
	})
}

// A key that was taken away between the handshake and the first line lets nobody in.
func TestAKeyThatIsGone(t *testing.T) {
	work(t, nil, func(d *desk) {
		p := d.signIn(d.agents["win-2"], "")
		must(t, d.pins.set("win-2", newKey(t).Fingerprint(), "anna", time.Now()))
		p.say(wantReport)
		p.refused("does not know this key")

		_, err := newKey(t).Connect(d.Context(), d.raw(), nil)
		if err == nil {
			t.Error("a door that nobody knows")
		}
		if p := d.signIn(newKey(t), ""); !p.ended() || p.text() != "" {
			t.Errorf("an unknown key gets %q", p.text())
		}
	})
}

// Each connection has its time from the moment it opens, however slowly something comes.
func TestTheTimeBeforeTheSignIn(t *testing.T) {
	drip := func(p *peer, text string) {
		for i := range text {
			if _, err := io.WriteString(p.conn, text[i:i+1]); err != nil {
				return
			}
			time.Sleep(time.Second)
		}
	}
	for _, c := range []struct {
		name string
		open func(d *desk) *peer
		text string
		ends time.Duration
	}{
		{"silent", (*desk).dial, "", 5 * time.Second},
		{"a slow handshake", (*desk).dial, "\x16\x03\x01\x02\x00\x01\x00\x01\xfc\x03\x03" + strings.Repeat("x", 20), 5 * time.Second},
		{"silent after one byte", (*desk).dial, "\x16", 5 * time.Second},
		{"slow HTTP", (*desk).dial, "GET /" + strings.Repeat("x", 20), 10 * time.Second},
		{"silent after the handshake", func(d *desk) *peer { return d.signIn(d.agents["win-2"], "") }, "", 10 * time.Second},
		{"silent after a handshake that came late", func(d *desk) *peer {
			c := d.raw()
			time.Sleep(4 * time.Second)
			conn, err := d.agents["win-2"].Connect(d.Context(), c, []pin.Fingerprint{d.Fingerprint()})
			must(d.T, err)
			return d.peer(conn)
		}, "", 10 * time.Second},
		{"a slow first line", func(d *desk) *peer { return d.signIn(d.agents["win-2"], "") }, wantReport, 10 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			work(t, nil, func(d *desk) {
				at := time.Now()
				p := c.open(d)
				drip(p, c.text)
				<-p.over
				if took := p.at.Sub(at); took != c.ends {
					t.Errorf("it ends after %s, want %s", took, c.ends)
				}
				if got := p.text(); got != "" {
					t.Errorf("it got %q", got)
				}
			})
		})
	}
}

func TestOnlySoManyWait(t *testing.T) {
	work(t, nil, func(d *desk) {
		agent, inside := d.report(wantReport)
		var waiting []*peer
		for range 200 {
			waiting = append(waiting, d.dial())
		}
		for i, p := range waiting {
			if gone := p.ended(); gone != (i < 200-32) {
				t.Fatalf("connection %d of 200: ended %v", i+1, gone)
			}
		}
		agent.say("report\n") // who has signed in does not wait any more
		if got := inside.text(); got != "report\n" {
			t.Errorf("the controller got %q", got)
		}
		d.signIn(d.agents["linux-2"], wantReport)
		if name := <-d.names; name != "linux-2" {
			t.Errorf("among the others comes %q", name)
		}
	})
}

func TestTheConnectionsOfAMachine(t *testing.T) {
	const yields = `{"want":"report","yield":true}` + "\n"
	win := func(d *desk, first string) *peer { return d.signIn(d.agents["win-2"], first) }

	t.Run("two", func(t *testing.T) {
		work(t, nil, func(d *desk) {
			first, _ := d.report(wantReport)
			d.report(wantReport)
			win(d, wantReport).refused("2 connections")
			d.signIn(d.agents["linux-2"], wantReport)
			if name := <-d.names; name != "linux-2" {
				t.Errorf("another machine: %q", name)
			}
			first.conn.Close()
			synctest.Wait()
			d.report(wantReport)
		})
	})
	t.Run("one that yields", func(t *testing.T) {
		work(t, nil, func(d *desk) {
			first, _ := d.report(yields)
			for range 20 { // these do not count as sign-ins: an agent that waits for its turn asks for hours
				win(d, yields).refused("another agent")
			}
			first.conn.Close()
			synctest.Wait()
			d.report(yields)
		})
	})
	t.Run("six in a minute", func(t *testing.T) {
		work(t, nil, func(d *desk) {
			for range 6 {
				agent, _ := d.report(wantReport)
				agent.conn.Close()
				time.Sleep(5 * time.Second)
			}
			win(d, wantReport).refused("6 times")
			time.Sleep(29 * time.Second)
			win(d, wantReport).refused("6 times")
			time.Sleep(time.Second)
			d.report(wantReport)
		})
	})
}

func TestTheControllerIsAway(t *testing.T) {
	work(t, nil, func(d *desk) {
		d.gone(errors.New("open /run/user/1000/dmc/control.sock"))
		p := d.signIn(d.agents["win-2"], wantReport)
		p.refused("the controller does not answer")
		if strings.Contains(p.text(), "control.sock") {
			t.Errorf("the agent learns %q", p.text())
		}
		d.gone(nil)
		d.report(wantReport)
	})
}

// A controller that takes the connection and never answers holds up an agent only for a moment.
func TestTheControllerDoesNotAnswer(t *testing.T) {
	work(t, nil, func(d *desk) {
		d.enter = func(ctx context.Context, _ string) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() }
		at := time.Now()
		p := d.signIn(d.agents["win-2"], wantReport)
		<-p.over
		p.refused("the controller does not answer")
		if took := p.at.Sub(at); took < 5*time.Second || took > 6*time.Second {
			t.Errorf("the agent waits %s", took)
		}
	})
}

// closing is a controller that has said its last word and has closed. The word is still on its way to the door when the agent says more.
type closing struct {
	net.Conn               // for the rest
	wrote    chan struct{} // closed when the agent has said more
	closed   atomic.Bool   // by the door
	word     io.Reader
}

func (c *closing) Write([]byte) (int, error) { close(c.wrote); return 0, io.ErrClosedPipe }
func (c *closing) Close() error              { c.closed.Store(true); return nil }

func (c *closing) Read(p []byte) (int, error) {
	<-c.wrote
	time.Sleep(time.Millisecond)
	if c.closed.Load() { // what the system still has for a socket goes with it
		return 0, net.ErrClosed
	}
	return c.word.Read(p)
}

func TestTheLastWordWhileTheAgentSends(t *testing.T) {
	work(t, nil, func(d *desk) {
		here, _ := net.Pipe()
		d.enter = func(context.Context, string) (net.Conn, error) {
			return &closing{Conn: here, wrote: make(chan struct{}), word: strings.NewReader("bye\n")}, nil
		}
		p := d.signIn(d.agents["win-2"], wantReport+"report\n")
		time.Sleep(lastWords)
		if got := p.text(); got != welcome+"bye\n" || !p.ended() {
			t.Errorf("the agent has got %q", got)
		}
	})
}

// What comes faster than an agent ever reports is held back, and nothing of it is lost.
func TestThePaceOfAnAgent(t *testing.T) {
	for _, c := range []struct {
		name, piece string
		n           int
		least, most time.Duration
	}{
		{"usual reports", strings.Repeat("r", 850) + "\n", 25, 0, 0},
		{"the longest report", strings.Repeat("r", 256<<10) + "\n", 1, 0, 0},
		{"ten thousand lines", "x\n", 10_000, 332 * time.Second, 334 * time.Second},
		{"four megabytes in one line", strings.Repeat("x", 32<<10), 128, 7 * time.Second, 7100 * time.Millisecond},
		{"four megabytes in many", strings.Repeat("x", 32<<10-1) + "\n", 128, 7 * time.Second, 7500 * time.Millisecond},
	} {
		t.Run(c.name, func(t *testing.T) {
			work(t, nil, func(d *desk) {
				agent, inside := d.report(wantReport)
				at := time.Now()
				for range c.n {
					agent.say(c.piece)
				}
				synctest.Wait()
				for len(inside.text()) < c.n*len(c.piece) && time.Since(at) < time.Hour {
					time.Sleep(10 * time.Millisecond)
				}
				if took := time.Since(at); took < c.least || took > c.most {
					t.Errorf("it took %s, want %s to %s", took, c.least, c.most)
				}
				if inside.text() != strings.Repeat(c.piece, c.n) {
					t.Error("something is missing or was changed")
				}
			})
		})
	}
}

// Neither side can hold a connection by not reading.
func TestASideThatDoesNotRead(t *testing.T) {
	t.Run("agent", func(t *testing.T) {
		work(t, nil, func(d *desk) {
			conn := d.tls(d.agents["win-2"])
			io.WriteString(conn, wantReport)
			if _, err := io.ReadFull(conn, make([]byte, len(welcome))); err != nil {
				t.Fatal(err)
			}
			inside := <-d.inside
			at := time.Now()
			inside.say("answer\n")
			<-inside.over
			if took := inside.at.Sub(at); took < 20*time.Second || took > 30*time.Second {
				t.Errorf("the door gives it up after %s", took)
			}
			conn.Close()
		})
	})
	t.Run("controller", func(t *testing.T) {
		work(t, nil, func(d *desk) {
			deaf, there := net.Pipe()
			d.enter = func(context.Context, string) (net.Conn, error) { return there, nil }
			agent := d.signIn(d.agents["win-2"], wantReport)
			at := time.Now()
			agent.say("report\n")
			<-agent.over
			if took := agent.at.Sub(at); took < 20*time.Second || took > 30*time.Second {
				t.Errorf("the door gives it up after %s", took)
			}
			deaf.Close()
		})
	})
}

// What an agent has sent faster than it may pass does not outlive its connection.
func TestABacklogEndsWithTheConnection(t *testing.T) {
	const (
		remove = `{"want":"remove","machine":"win-2"}` + "\n"
		most   = 2 * lastWords
	)
	// begin is an agent that sends much more than may pass, and reads only the answer.
	begin := func(d *desk, want string) (conn net.Conn, inside *peer) {
		d.Helper()
		conn = d.tls(d.agents["win-2"])
		io.WriteString(conn, want)
		if _, err := io.ReadFull(conn, make([]byte, len(welcome))); err != nil {
			d.Fatal(err)
		}
		if want == wantReport {
			inside = <-d.inside
		}
		go io.WriteString(conn, strings.Repeat("\n", 16<<10))
		time.Sleep(3 * time.Second)
		return conn, inside
	}
	// gone waits until the door has no connection any more.
	gone := func(d *desk) time.Duration {
		at := time.Now()
		for open(d.Door) > 0 && time.Since(at) < time.Hour {
			time.Sleep(10 * time.Millisecond)
		}
		return time.Since(at)
	}
	for _, want := range []string{wantReport, wantStand} {
		for _, how := range []string{"stop", "remove"} {
			t.Run(strings.TrimSpace(want)+" "+how, func(t *testing.T) {
				work(t, nil, func(d *desk) {
					conn, inside := begin(d, want)
					defer conn.Close()
					if how == "stop" {
						d.stop()
						synctest.Wait()
					} else {
						var a Answer
						if d.one(d.ask(remove), &a); !a.OK {
							t.Errorf("%+v", a)
						}
					}
					passed := 0
					if inside != nil {
						passed = len(inside.text())
					}
					if took := gone(d); took > most {
						t.Errorf("it takes %s", took)
					}
					if inside != nil && len(inside.text()) != passed {
						t.Errorf("%d lines come to the controller afterwards", len(inside.text())-passed)
					}
				})
			})
		}
	}
	t.Run("the agent takes nothing", func(t *testing.T) {
		work(t, nil, func(d *desk) {
			conn, inside := begin(d, wantReport)
			defer conn.Close()
			at := time.Now()
			inside.say("answer\n")
			<-inside.over
			if took := inside.at.Sub(at); took < 20*time.Second || took > 20*time.Second+most {
				t.Errorf("the door gives it up after %s", took)
			}
		})
	})
	t.Run("the controller has closed", func(t *testing.T) {
		work(t, nil, func(d *desk) {
			conn, inside := begin(d, wantReport)
			defer conn.Close()
			inside.conn.Close()
			if took := gone(d); took > most {
				t.Errorf("it takes %s", took)
			}
		})
	})
	t.Run("removed on the way to the controller", func(t *testing.T) {
		work(t, nil, func(d *desk) {
			d.enter = func(ctx context.Context, machine string) (net.Conn, error) {
				conn, err := d.controller(ctx, machine)
				must(t, d.Door.remove(machine))
				return conn, err
			}
			d.signIn(d.agents["win-2"], wantReport+strings.Repeat("\n", 500))
			if inside := <-d.inside; !inside.ended() || inside.text() != "" {
				t.Errorf("the controller gets %q", inside.text())
			}
		})
	})
}

// After a power cut this computer can be up before it has its address.
func TestItListensLater(t *testing.T) {
	n := 0
	var listens atomic.Bool
	work(t, func(o *Options) {
		listen := o.Listen
		o.Listen = func() (net.Listener, error) {
			if n++; n <= 100 {
				return nil, errors.New("listen tcp 192.0.2.10:7443: cannot assign requested address")
			}
			listens.Store(true)
			return listen()
		}
	}, func(d *desk) {
		time.Sleep(499 * time.Second)
		if logs := d.said(); listens.Load() || len(logs) != 2 || !strings.Contains(logs[1], "tries again every 5 s: listen tcp 192.0.2.10:7443: cannot assign requested address") {
			t.Errorf("listens %v, and has said %q", listens.Load(), logs)
		}
		time.Sleep(time.Second)
		d.report(wantReport)
		if logs := d.said(); len(logs) != 3 || !strings.Contains(logs[2], "192.0.2.10:7443") {
			t.Errorf("it has said %q", logs)
		}
	})

	// It can be told to stop while it still tries.
	work(t, func(o *Options) { o.Listen = func() (net.Listener, error) { return nil, errors.New("no address") } }, func(d *desk) {
		at := time.Now()
		d.stop()
		<-d.ended
		if took := time.Since(at); took != 0 {
			t.Errorf("it stops after %s", took)
		}
	})
}

func TestHTTP(t *testing.T) {
	work(t, nil, func(d *desk) {
		for _, text := range []string{
			"GET / HTTP/1.1\r\nHost: 192.0.2.10:7443\r\n\r\n",
			"GET /l HTTP/1.1\r\n",
			"GET /../door-key HTTP/1.0\r\n",
			"POST /w HTTP/1.1\n",
			"\n",
			"\x15\x03\x01\n",
			"GET /" + strings.Repeat("x", 5000) + " HTTP/1.1\r\n",
			`{"t":"gate","b":{"role":"owner"}}` + "\n" + `{"t":"hello","b":{"proto":1,"machine":"pc"}}` + "\n",
			wantReport,
		} {
			p := d.dial()
			p.say(text)
			if got := p.text(); !strings.HasPrefix(got, "HTTP/1.1 404 Not Found\r\n") || !strings.HasSuffix(got, "\r\n\r\n") {
				t.Errorf("%.40q: %q", text, got)
			}
			time.Sleep(lastWords)
			if !p.ended() {
				t.Errorf("%.40q: the connection stays open", text)
			}
		}
		if len(d.names) != 0 {
			t.Error("somebody has come to the controller")
		}
	})
}

// However many come, the door writes one line in a minute, and nothing in it is from them.
func TestTheLog(t *testing.T) {
	work(t, nil, func(d *desk) {
		time.Sleep(time.Hour)
		if logs := d.said(); len(logs) != 2 { // which machines there are, and where it listens
			t.Errorf("a quiet hour: %q", logs)
		}
		agent, _ := d.report(wantReport)
		for range 40 {
			d.dial()
		}
		for range 3 {
			d.signIn(d.agents["win-2"], "secret nonsense\n")
		}
		d.gone(errors.New("away"))
		d.signIn(d.agents["linux-2"], wantReport)
		time.Sleep(time.Minute)
		logs := d.said()
		if len(logs) != 3 {
			t.Fatalf("it has said %q", logs)
		}
		for _, part := range []string{"1 let in", "3 refused", "1 without a controller", "40 without a sign-in, 9 of them"} {
			if !strings.Contains(logs[2], part) {
				t.Errorf("%q is missing in %q", part, logs[2])
			}
		}
		agent.conn.Close()
		time.Sleep(time.Hour)
		if logs := d.said(); len(logs) != 3 {
			t.Errorf("it goes on: %q", logs)
		}
		// What it has counted is not lost when it stops.
		d.dial().conn.Close()
		synctest.Wait()
		d.stop()
		<-d.ended
		if logs := d.said(); len(logs) != 4 {
			t.Errorf("at the end: %q", logs)
		}
	})
}

func TestStop(t *testing.T) {
	work(t, nil, func(d *desk) {
		agent, inside := d.report(wantReport)
		silent, late := d.dial(), d.signIn(d.agents["linux-2"], "")
		at := time.Now()
		d.stop()
		<-d.ended
		if took := time.Since(at); took > 2*lastWords {
			t.Errorf("it took %s", took)
		}
		for i, p := range []*peer{agent, inside, silent, late} {
			if !p.ended() {
				t.Errorf("connection %d is still open", i)
			}
		}
		if s := fmt.Sprint(d.said()); strings.Contains(s, "sign-in") && strings.Contains(s, " 2 without") {
			t.Errorf("those that the stop has ended are counted: %s", s)
		}
	})
}
