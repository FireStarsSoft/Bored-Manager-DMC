package controller

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

func TestTheNewestConnectionCounts(t *testing.T) {
	work(t, nil, func(d *desk) {
		first := d.agent("linux-1")
		if a := first.ask(wire.KindReport, round("linux-1")); a.Code != 0 {
			t.Fatal(a.Reason)
		}
		// One that is refused takes nobody's place.
		d.enter(wire.Gate{Role: wire.Agent, Machine: "linux-1"}, hello("win-1")).bye(false, "this key")
		if a := first.ask(wire.KindReport, round("linux-1")); a.Code != 0 {
			t.Fatal(a.Reason)
		}

		second := d.agent("linux-1")
		first.bye(false, "a newer connection")
		synctest.Wait() // the end of the first one does not take the second one away
		if m := d.owner().queue().Machines[2]; m.Agent != "0.1.0" {
			t.Error("the agent that is there counts as gone")
		}
		if a := second.ask(wire.KindReport, round("linux-1")); a.Code != 0 {
			t.Error(a.Reason)
		}
		d.agent("win-1") // another name
		if a := second.ask(wire.KindReport, round("linux-1")); a.Code != 0 {
			t.Error(a.Reason)
		}
	})
	work(t, nil, func(d *desk) {
		h := hello("win-1")
		h.Who = "5f1c"
		owner := wire.Gate{Role: wire.Owner}
		first := d.enter(owner, h)
		first.expect(wire.KindWelcome)
		// Who only looks has no name that counts, and commands without one do not disturb each other.
		d.enter(wire.Gate{Role: wire.View}, h).expect(wire.KindWelcome)
		d.owner()
		d.owner().queue()
		first.queue()
		d.enter(owner, h).expect(wire.KindWelcome)
		first.bye(false, "a newer connection")
	})
}

// A line can wait for the loop while a newer connection comes in.
func TestALateLineOfTheOlderConnectionIsNotUsed(t *testing.T) {
	work(t, nil, func(d *desk) {
		older := d.agent("linux-1")
		var k *conn
		d.on(d.deciding, func() { k = d.names["agent linux-1"] })
		d.agent("linux-1")
		d.on(d.deciding, func() {
			body, _ := json.Marshal(round("linux-1"))
			d.take(k, wire.Line{Kind: wire.KindReport, N: 1, Body: body}, time.Now())
		})
		older.bye(false, "a newer connection")
		if m := d.owner().queue().Machines[2]; !m.Read.IsZero() {
			t.Error("the report of the older connection was used")
		}
	})
}

// The first report of a connection says so, and one that was refused was not the first.
func TestTheFirstReport(t *testing.T) {
	k := &conn{gate: wire.Gate{Role: wire.Agent, Machine: "linux-1"}, hello: hello("linux-1")}
	c, err := New(Options{Conf: office(), Store: &folder{}, Version: "0.2.0", Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	for i, step := range []struct {
		body  any
		first bool // before it
	}{{round("win-1"), true}, {round("linux-1"), true}, {round("linux-1"), false}, {round("win-1"), false}, {round("linux-1"), false}} {
		if ev := c.event(k, round("linux-1"), time.Now()); ev.NewConnection != step.first {
			t.Errorf("before report %d: %v", i, ev.NewConnection)
		}
		body, _ := json.Marshal(step.body)
		c.report(k, wire.Line{Kind: wire.KindReport, Body: body})
	}
}

func TestHowLongALineMayBe(t *testing.T) {
	// long makes a line of so many bytes that is a message.
	long := func(size int) []byte {
		const frame = `{"t":"nonsense","n":1,"b":""}`
		return []byte(strings.Replace(frame, `""`, `"`+strings.Repeat("x", size-len(frame))+`"`, 1) + "\n")
	}
	work(t, nil, func(d *desk) {
		for name, c := range map[string]struct {
			enter func() *peer
			most  int
		}{
			"command": {d.owner, wire.MostCommand},
			"agent":   {func() *peer { return d.agent("linux-1") }, wire.MostReport},
			"view": {func() *peer {
				p := d.enter(wire.Gate{Role: wire.View}, hello("win-1"))
				p.expect(wire.KindWelcome)
				return p
			}, wire.MostCommand},
		} {
			p := c.enter()
			p.Write(long(c.most))
			if a := decode[wire.Answer](t, p.expect(wire.KindAnswer)); a.Code != 2 || !strings.Contains(a.Reason, "may not send") {
				t.Errorf("%s, the longest line: %+v", name, a)
			}
			go p.Write(long(c.most + 1)) // it may be cut
			if a := decode[wire.Answer](t, p.expect(wire.KindAnswer)); a.Code != 2 || a.Reason != "the line is too long" {
				t.Errorf("%s, one byte more: %+v", name, a)
			}
			p.ends()
		}
	})
}

func TestWhatIsNoMessage(t *testing.T) {
	work(t, nil, func(d *desk) {
		p := d.owner()
		p.Write([]byte("hello\n" + `{"n":7}` + "\n"))
		for _, n := range []int64{0, 7} {
			l := p.expect(wire.KindAnswer)
			if a := decode[wire.Answer](t, l); l.N != n || a.Code != 2 || a.Reason != "this line is not a message" {
				t.Errorf("line %d: %d %+v", n, l.N, a)
			}
		}
		p.refused(wire.KindRead, "nonsense", 2, `the body of "read" cannot be read`)
		p.refused(wire.KindRead, nil, 2, `the body of "read" cannot be read`)
		p.refused(wire.KindRead, wire.Read{What: "job", ID: "j9"}, 4, "no job")
		p.refused(wire.KindRead, wire.Read{What: "nonsense"}, 2, "nothing to read")
		p.queue()
	})
}

func TestASilentConnectionEnds(t *testing.T) {
	work(t, nil, func(d *desk) {
		at := time.Now()
		quiet, never, busy := d.owner(), d.dial(), d.owner()
		for range 4 {
			time.Sleep(30 * time.Second)
			busy.queue()
		}
		quiet.bye(true, "nothing was heard for 1m30s")
		never.bye(true, "nothing was heard for 1m30s")
		if waited := time.Since(at); waited != 2*time.Minute {
			t.Errorf("it took %s", waited)
		}
		busy.queue()
	})
}

// A program that does not read must not hold up anybody else.
func TestAConnectionThatTakesNothing(t *testing.T) {
	work(t, nil, func(d *desk) {
		here, slow := d.pipe()
		d.door.conns <- here
		slow.say(wire.KindGate, 0, wire.Gate{Role: wire.Owner})
		slow.say(wire.KindHello, 0, hello("win-1"))
		sent := 0
		for ; sent < 3*mostFrames; sent++ {
			if err := wire.Write(slow, wire.KindRead, int64(sent+1), wire.Read{What: "queue"}); err != nil {
				break
			}
			synctest.Wait()
		}
		// One line is on its way, the queue is full, and the next answer ends it.
		if sent < mostFrames || sent > mostFrames+2 {
			t.Errorf("it ended after %d lines", sent)
		}
		d.owner().queue()
	})
}

func TestTheDoorStaysOpenAfterAnError(t *testing.T) {
	work(t, nil, func(d *desk) {
		d.door.errs <- errors.New("too many open files")
		d.owner().queue()
		contains(t, strings.Join(d.logs, "\n"), "too many open files")
	})
}

// Over a socket the other side hears the last line also while it is writing, and closes first.
func TestTheLastLineOverASocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "dmc-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	there, err := net.Dial("unix", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer there.Close()
	here, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	k := &conn{rw: here, out: make(chan frame, mostFrames), over: make(chan struct{})}
	go k.write(nil)
	k.bye(false, "enough")
	k.say(wire.KindSeats, 0, nil) // nothing can follow it
	// Now and then Windows does not tell a Read that waits that the other side has ended, also without any code of ours. There the
	// line alone has to come. A controller for others runs on Linux.
	there.SetDeadline(time.Now().Add(farewell / 2))
	b, err := io.ReadAll(there)
	if string(b) != `{"t":"bye","b":{"again":false,"reason":"enough"}}`+"\n" || err != nil && runtime.GOOS != "windows" {
		t.Errorf("it hears %q, %v", b, err)
	}
	select {
	case <-k.over:
		t.Error("the connection was closed under the other side")
	default:
	}
	select {
	case <-k.over:
	case <-time.After(20 * time.Second): // far more than farewell
		t.Error("a side that does not close is never closed")
	}
}

func TestAnAnswerThatIsTooLong(t *testing.T) {
	k := &conn{out: make(chan frame, 2)}
	frame := len(`{"t":"answer","n":3,"b":{"code":0,"view":""}}`)
	k.answer(3, wire.Answer{View: json.RawMessage(`"` + strings.Repeat("x", wire.MostAnswer-frame) + `"`)})
	if f := <-k.out; len(f.line) != wire.MostAnswer+1 {
		t.Errorf("the longest answer has %d bytes", len(f.line))
	}
	k.answer(3, wire.Answer{View: json.RawMessage(`"` + strings.Repeat("x", wire.MostAnswer-frame+1) + `"`)})
	f := <-k.out
	contains(t, string(f.line), `{"t":"answer","n":3,"b":{"code":2,"reason":"the answer is too long: ask for less`)
}

// Every screen asks for the overview, so it is made once for each state. Any other question is not kept.
func TestTheOverviewIsMadeOnce(t *testing.T) {
	work(t, nil, func(d *desk) {
		p := d.owner()
		p.queue()
		d.on(d.reading, func() { d.queue.text = json.RawMessage(`{"format":77}`) })
		if q := p.queue(); q.Format != 77 {
			t.Error("the second one was made again")
		}
		if a := p.ask(wire.KindRead, wire.Read{What: "queue", Project: "shop"}); strings.Contains(string(a.View), "77") || !strings.Contains(string(a.View), `"use":`) {
			t.Error("a question about a project got the overview of all")
		}
		if q := p.queue(); q.Format != 77 {
			t.Error("another question has replaced it")
		}
		d.on(d.deciding, func() { d.tick(false) })
		if q := p.queue(); q.Format == 77 {
			t.Error("the old one is given for a new state")
		}
	})
}

func TestTheLoopGoesOnWhileAReadIsSlow(t *testing.T) {
	work(t, nil, func(d *desk) {
		a := d.agent("linux-1")
		slow := make(chan struct{})
		go d.on(d.reading, func() { <-slow })
		synctest.Wait()
		if answer := a.ask(wire.KindReport, round("linux-1")); answer.Code != 0 {
			t.Error(answer.Reason)
		}
		close(slow)
	})
}

// The controller ends in time also when somebody does not take its lines, whether that one is silent or goes on asking. Nothing here
// closes the other side: that would hide what this is about.
func TestTheStopWaitsForNobody(t *testing.T) {
	for _, asks := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			d := start(t, &folder{}, nil)
			here, slow := d.pipe()
			d.door.conns <- here
			slow.say(wire.KindGate, 0, wire.Gate{Role: wire.View})
			slow.say(wire.KindHello, 0, hello("win-1"))
			if asks {
				go func() {
					for wire.Write(slow, wire.KindRead, 1, wire.Read{What: "queue"}) == nil {
						time.Sleep(time.Second)
					}
				}()
			}
			fresh := d.dial() // it has not said who it is
			synctest.Wait()
			at := time.Now()
			d.stop()
			select {
			case err := <-d.ended:
				if took := time.Since(at); err != nil || took > 2*farewell {
					t.Errorf("asks %v: it ended after %s with %v", asks, took, err)
				}
			case <-time.After(time.Hour):
				t.Errorf("asks %v: it has not ended after an hour", asks)
			}
			fresh.bye(true, "the controller stops")
			d.close()
		})
	}
}

// One that says hello just when the controller stops still hears why the connection ends.
func TestAHelloDuringTheStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := start(t, &folder{}, nil)
		here, p := d.pipe()
		d.door.conns <- here
		p.say(wire.KindGate, 0, wire.Gate{Role: wire.Owner})
		synctest.Wait()
		d.stop()
		synctest.Wait() // the Bye is on its way, and p has not read it yet
		p.say(wire.KindHello, 0, hello("win-1"))
		synctest.Wait()
		go p.listen()
		p.bye(true, "the controller stops")
		d.close()
	})
}

// The lines that wait for a slow connection are limited in bytes too: one long answer may wait behind another one, no more.
func TestHowMuchWaitsForAConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		here, there := net.Pipe()
		defer there.Close()
		k := &conn{rw: here, out: make(chan frame, mostFrames), over: make(chan struct{})}
		go k.write(nil)
		long := strings.Repeat("x", wire.MostAnswer-100)
		open := func() bool {
			synctest.Wait()
			select {
			case <-k.over:
				return false
			default:
				return true
			}
		}
		r := bufio.NewReader(there)
		for i := range 5 { // whoever takes them can have any number
			k.say(wire.KindAnswer, 1, long)
			k.say(wire.KindAnswer, 2, long)
			if !open() {
				t.Fatalf("round %d: two long answers are too many", i)
			}
			for range 2 {
				if _, err := r.ReadBytes('\n'); err != nil {
					t.Fatal(err)
				}
			}
			synctest.Wait()
		}
		for range 3 {
			k.say(wire.KindAnswer, 1, long)
		}
		if open() {
			t.Error("three long answers wait for one who takes none")
		}
	})
}

// A line for an agent that is too long is not lost without a word.
func TestSeatsThatDoNotFitOnALine(t *testing.T) {
	work(t, yesterday(t), func(d *desk) {
		d.agent("win-1")
		d.on(d.deciding, func() {
			n := *d.now.Load()
			side := edited(&n)
			x := side.Jobs["j3"]
			x.Old = []string{strings.Repeat("c", wire.MostAnswer)}
			side.Jobs["j3"] = x
			d.now.Store(&n)
			d.show(d.names["agent win-1"])
		})
		contains(t, strings.Join(d.logs, "\n"), "do not fit")
	})
}
