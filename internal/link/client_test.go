package link

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// All tests here run in a bubble with a time of its own. A bubble also fails when a goroutine is left at its end.

// play starts a Client against a desk, and closes it at the end.
func play(t *testing.T, f func(t *testing.T, d *desk, c *Client)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		d := newDesk()
		c := Start(t.Context(), d.dial, hello)
		defer c.Close()
		f(t, d, c)
	})
}

func TestAnswersFindTheirRequests(t *testing.T) {
	play(t, func(t *testing.T, d *desk, c *Client) {
		if s := c.State(); s.Up || !s.Since.Equal(time.Now()) || s.Err != nil {
			t.Errorf("at the start: %+v", s)
		}
		first := ask(c, t.Context(), wire.KindHold, wire.Hold{ID: "j1"}) // there is no connection yet
		time.Sleep(helloTime - time.Second)
		p := d.greet(t)
		if l := p.next(t); l.Kind != wire.KindHold || l.N != 1 || string(l.Body) != `{"id":"j1"}` {
			t.Errorf("the request is %s %d %s", l.Kind, l.N, l.Body)
		}
		if w := <-c.Up(); w.Beat != welcome.Beat {
			t.Errorf("the welcome is %+v", w)
		}
		if s := c.State(); !s.Up || s.Welcome.Answer != welcome.Answer {
			t.Errorf("with a connection: %+v", s)
		}
		second := ask(c, t.Context(), "read", nil)
		if l := p.next(t); l.N != 2 || l.Body != nil {
			t.Errorf("the second request is %d %s", l.N, l.Body)
		}
		p.say(t, wire.KindAnswer, 9, wire.Answer{Code: 9}) // of nobody
		p.say(t, wire.KindAnswer, 2, wire.Answer{Code: 4, Reason: "gone"})
		p.say(t, wire.KindAnswer, 1, wire.Answer{Code: 0})
		if r := <-second; r.Code != 4 || r.Reason != "gone" || r.err != nil {
			t.Errorf("the second answer is %+v", r)
		}
		if r := <-first; r.Code != 0 || r.err != nil {
			t.Errorf("the first answer is %+v", r)
		}
		// With nothing asked, silence is no fault.
		time.Sleep(time.Hour)
		if !c.State().Up {
			t.Errorf("cut without a reason: %v", c.State().Err)
		}
		p.Write([]byte("Welcome to lab-1!\n")) // a line that is no message
		third := ask(c, t.Context(), "read", nil)
		p.say(t, wire.KindAnswer, p.next(t).N, wire.Answer{})
		if r := <-third; r.err != nil {
			t.Error(r.err)
		}
		if _, err := c.Ask(t.Context(), "read", func() {}); err == nil {
			t.Error("a body that is no JSON was taken")
		}
	})
}

// pieces gives what the controller says up to one byte, then the end, and takes only so many bytes.
type pieces struct {
	io.Reader
	takes int
	stuck chan struct{} // closed by Close
}

func (p *pieces) Read(b []byte) (int, error) {
	n, err := p.Reader.Read(b)
	if err != nil && p.stuck != nil {
		<-p.stuck // it is cut on the way out only: nothing says so
	}
	return n, err
}

func (p *pieces) Write(b []byte) (int, error) {
	if len(b) > p.takes {
		n := p.takes
		p.takes = 0
		return n, io.ErrClosedPipe
	}
	p.takes -= len(b)
	return len(b), nil
}

func (p *pieces) Close() error {
	if p.stuck != nil {
		close(p.stuck)
	}
	if c, ok := p.Reader.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

func line(t *testing.T, kind string, n int64, body any) string {
	var b bytes.Buffer
	if err := wire.Write(&b, kind, n, body); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestCutAtEveryByte(t *testing.T) {
	greeting := line(t, wire.KindWelcome, 0, welcome)
	script := greeting + line(t, wire.KindQueue, 0, wire.Queue{QueueLength: 2}) + line(t, wire.KindAnswer, 1, wire.Answer{Code: 5})
	for _, way := range []string{"in", "out"} {
		most := len(script)
		if way == "out" {
			most = len(line(t, wire.KindHello, 0, hello)) + len(line(t, wire.KindRead, 1, wire.Read{What: "queue"}))
		}
		for k := range most {
			synctest.Test(t, func(t *testing.T) {
				d := newDesk()
				tries := 0
				dial := func(ctx context.Context) (io.ReadWriteCloser, error) {
					if tries++; tries > 1 {
						return d.dial(ctx)
					}
					p := &pieces{Reader: strings.NewReader(script[:k]), takes: 1 << 20}
					if way == "out" {
						p = &pieces{Reader: strings.NewReader(greeting), takes: k, stuck: make(chan struct{})}
					}
					return p, nil
				}
				start := time.Now()
				c := Start(t.Context(), dial, hello)
				defer c.Close()
				back := ask(c, t.Context(), wire.KindRead, wire.Read{What: "queue"})
				p := d.greet(t)
				synctest.Wait()
				if ready(back) { // it was sent before the cut
					back = ask(c, t.Context(), wire.KindRead, wire.Read{What: "queue"})
				}
				if l := p.next(t); l.Kind != wire.KindRead || l.N != 1 {
					t.Errorf("%s, cut at %d: the new connection has %s %d", way, k, l.Kind, l.N)
				}
				p.say(t, wire.KindAnswer, 1, wire.Answer{Code: 7})
				if r := <-back; r.Code != 7 || r.err != nil {
					t.Errorf("%s, cut at %d: %+v", way, k, r)
				}
				if s := c.State(); !s.Up || s.Err != nil || tries != 2 {
					t.Errorf("%s, cut at %d: %d tries, %+v", way, k, tries, s)
				}
				// Only a cut on the way out has to be found by the missing answer.
				if took := time.Since(start); way == "in" && took > 2*time.Second || took > 23*time.Second {
					t.Errorf("%s, cut at %d: took %s", way, k, took)
				}
			})
		}
	}
}

func TestWhatACutMeans(t *testing.T) {
	play(t, func(t *testing.T, d *desk, c *Client) {
		p := d.greet(t)
		sent := ask(c, t.Context(), wire.KindDone, wire.Done{ID: "j1"})
		p.next(t)
		time.Sleep(time.Second)
		p.Close()
		wants(t, "sent and cut", (<-sent).err, ErrCut)
		s := c.State()
		if s.Up || !s.Since.Equal(time.Now()) || s.Welcome.Beat != welcome.Beat {
			t.Errorf("after a cut: %+v", s)
		}
		synctest.Wait()
		if s = c.State(); !errors.Is(s.Err, errCut) || time.Until(s.Next) <= 0 {
			t.Errorf("before the next try: %+v", s)
		}

		// Without a connection nothing is sent, and the time of the caller counts.
		d.down = errors.New("no route")
		ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
		defer cancel()
		start := time.Now()
		_, err := c.Ask(ctx, wire.KindDone, wire.Done{ID: "j1"})
		wants(t, "never sent", err, ErrAway)
		if took := time.Since(start); took != 7*time.Second {
			t.Errorf("took %s", took)
		}
	})
}

func TestSilenceWithoutARequest(t *testing.T) {
	play(t, func(t *testing.T, d *desk, c *Client) {
		p := d.greet(t)
		time.Sleep(time.Hour)
		if s := c.State(); !s.Up {
			t.Errorf("cut without a reason: %v", s.Err)
		}
		// Who has given up before asking sends nothing, also when there is a connection.
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		for range 50 {
			_, err := c.Ask(ctx, wire.KindDone, nil)
			wants(t, "with a ctx that has ended", err, ErrAway)
		}
		go c.Ask(t.Context(), wire.KindRead, nil)
		if l := p.next(t); l.Kind != wire.KindRead {
			t.Errorf("sent: %s", l.Kind)
		}
	})
}

func TestNoAnswer(t *testing.T) {
	for _, gaveUp := range []bool{false, true} {
		play(t, func(t *testing.T, d *desk, c *Client) {
			p := d.greet(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			start := time.Now()
			back := ask(c, ctx, wire.KindHold, wire.Hold{ID: "j1"})
			p.next(t)
			time.Sleep(15 * time.Second)
			later := ask(c, t.Context(), wire.KindRead, nil) // it does not give the first one more time
			p.next(t)
			if gaveUp { // the connection is no better because nobody waits
				cancel()
				wants(t, "given up", (<-back).err, ErrCut)
				if !c.State().Up {
					t.Error("one that gives up must not cut the others")
				}
				back = later
			}
			wants(t, "no answer", (<-back).err, ErrCut)
			if took := time.Since(start); took != 20*time.Second {
				t.Errorf("cut after %s", took)
			}
			contains(t, c.State().Err, "did not answer within 20s")
		})
	}
	// An answer in time gives the next request its own time.
	play(t, func(t *testing.T, d *desk, c *Client) {
		p := d.greet(t)
		for range 5 {
			back := ask(c, t.Context(), wire.KindRead, nil)
			n := p.next(t).N
			time.Sleep(19 * time.Second)
			p.say(t, wire.KindAnswer, n, wire.Answer{})
			if r := <-back; r.err != nil {
				t.Fatal(r.err)
			}
		}
	})
	// A time that makes no sense is not used.
	play(t, func(t *testing.T, d *desk, c *Client) {
		p := <-d.conns
		p.next(t)
		p.say(t, wire.KindWelcome, 0, wire.Welcome{})
		back := ask(c, t.Context(), wire.KindRead, nil)
		start := time.Now()
		p.next(t)
		<-back
		if took := time.Since(start); took != answerTime {
			t.Errorf("cut after %s", took)
		}
	})
}

func TestNoWelcome(t *testing.T) {
	play(t, func(t *testing.T, d *desk, c *Client) {
		p := <-d.conns
		p.next(t)
		p.say(t, wire.KindSeats, 0, wire.Seats{}) // not before the welcome
		time.Sleep(helloTime - time.Second)
		synctest.Wait()
		if err := c.State().Err; err != nil {
			t.Errorf("too early: %v", err)
		}
		if ready(c.Lines()) || ready(c.Up()) {
			t.Error("something came before the welcome")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		contains(t, c.State().Err, "did not greet within 30s")
		if ready(c.Lines()) || ready(c.Up()) {
			t.Error("something came without a welcome")
		}
	})
}

// A login script may print something without an end of the line. The first line of the controller then stands behind it.
func TestTextBeforeTheWelcome(t *testing.T) {
	play(t, func(t *testing.T, d *desk, c *Client) {
		p := <-d.conns
		p.next(t)
		io.WriteString(p, "Last login: today\r\nWelcome to {lab-1}! ")
		p.say(t, wire.KindWelcome, 0, welcome)
		synctest.Wait()
		if s := c.State(); !s.Up || s.Welcome.Beat != welcome.Beat {
			t.Fatalf("%+v", s)
		}
		// Later that is only a broken line.
		io.WriteString(p, "x")
		p.say(t, wire.KindQueue, 0, wire.Queue{})
		synctest.Wait()
		if ready(c.Lines()) {
			t.Error("a broken line was taken")
		}
	})
	play(t, func(t *testing.T, d *desk, c *Client) {
		p := <-d.conns
		p.next(t)
		io.WriteString(p, "Welcome! ")
		p.say(t, wire.KindAnswer, 0, wire.Answer{Code: 69, Reason: "update dmc on win-1"})
		p.say(t, wire.KindBye, 0, wire.Bye{})
		synctest.Wait()
		wants(t, "refused", c.State().Err, ErrBye)
		contains(t, c.State().Err, "update dmc on win-1")
	})
}

func TestBye(t *testing.T) {
	t.Run("final", func(t *testing.T) {
		play(t, func(t *testing.T, d *desk, c *Client) {
			p := d.greet(t)
			sent := ask(c, t.Context(), wire.KindWait, wire.Wait{ID: "j1"})
			p.next(t)
			p.say(t, wire.KindBye, 0, wire.Bye{Reason: "a newer one is there"})
			wants(t, "sent before", (<-sent).err, ErrCut)
			_, err := c.Ask(t.Context(), wire.KindWait, wire.Wait{ID: "j1"})
			wants(t, "after", err, ErrBye)
			contains(t, err, "a newer one is there")
			time.Sleep(time.Hour)
			if s := c.State(); s.Up || !errors.Is(s.Err, ErrBye) || !s.Next.IsZero() || len(d.tries) != 1 {
				t.Errorf("%d tries, %+v", len(d.tries), s)
			}
			c.Close()
			wants(t, "after Close", c.State().Err, ErrBye)
		})
	})
	t.Run("too old", func(t *testing.T) {
		play(t, func(t *testing.T, d *desk, c *Client) {
			waits := ask(c, t.Context(), wire.KindWait, wire.Wait{ID: "j1"})
			p := <-d.conns
			p.next(t)
			p.say(t, wire.KindAnswer, 0, wire.Answer{Code: 69, Reason: "update dmc on win-1"})
			p.say(t, wire.KindBye, 0, wire.Bye{})
			err := (<-waits).err // it was never sent
			wants(t, "refused", err, ErrBye)
			contains(t, err, "update dmc on win-1")
		})
	})
	t.Run("refused and cut", func(t *testing.T) {
		play(t, func(t *testing.T, d *desk, c *Client) {
			p := <-d.conns
			p.next(t)
			p.say(t, wire.KindAnswer, 0, wire.Answer{Code: 69, Reason: "cannot store"})
			p.Close()
			synctest.Wait()
			contains(t, c.State().Err, "cannot store")
			d.greet(t) // only a Bye is final
		})
	})
	t.Run("again", func(t *testing.T) {
		play(t, func(t *testing.T, d *desk, c *Client) {
			p := d.greet(t)
			p.say(t, wire.KindBye, 0, wire.Bye{Again: true, Reason: "it restarts"})
			synctest.Wait()
			contains(t, c.State().Err, "it restarts")
			start := time.Now()
			d.greet(t)
			if took := time.Since(start); took > 1200*time.Millisecond {
				t.Errorf("took %s", took)
			}
		})
	})
	// The controller says it and closes. A beat that then cannot be written must not hide it: this Client would come back and throw
	// out the newer one.
	t.Run("while a write fails", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r, w := io.Pipe()
			tries := 0
			c := Start(t.Context(), func(context.Context) (io.ReadWriteCloser, error) {
				tries++
				return &pieces{Reader: r, takes: len(line(t, wire.KindHello, 0, hello))}, nil
			}, hello)
			defer c.Close()
			io.WriteString(w, line(t, wire.KindWelcome, 0, welcome))
			back := ask(c, t.Context(), wire.KindWait, nil)
			synctest.Wait()
			io.WriteString(w, line(t, wire.KindBye, 0, wire.Bye{Reason: "replaced"}))
			<-back
			time.Sleep(time.Hour)
			if tries != 1 {
				t.Errorf("%d tries", tries)
			}
			wants(t, "state", c.State().Err, ErrBye)
		})
	})
}

func TestWaitsBetweenTries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDesk()
		d.down = errors.New("no route")
		begun := time.Now()
		c := Start(t.Context(), d.dial, hello)
		defer c.Close()
		differ := false
		for i, want := range []int{1, 2, 5, 10, 20, 30, 30, 30} {
			synctest.Wait()
			s := c.State()
			d := time.Until(s.Next)
			w := time.Duration(want) * time.Second
			if d < w*8/10 || d > w*12/10 {
				t.Errorf("wait %d is %s, want about %s", i, d, w)
			}
			differ = differ || d != w
			if s.Err == nil || !s.Since.Equal(begun) || s.Up {
				t.Errorf("wait %d: %+v", i, s)
			}
			time.Sleep(d)
		}
		if synctest.Wait(); len(d.tries) != 9 {
			t.Errorf("%d tries", len(d.tries))
		}
		if !differ {
			t.Error("the waits do not differ by chance")
		}

		// One that ends soon goes on with the list; one that holds starts it again.
		d.down = nil
		for _, x := range []struct{ holds, most time.Duration }{{29 * time.Second, 36 * time.Second}, {30 * time.Second, 1200 * time.Millisecond}, {time.Second, 2400 * time.Millisecond}} {
			p := d.greet(t)
			time.Sleep(x.holds)
			p.Close()
			synctest.Wait()
			if w := time.Until(c.State().Next); w > x.most || w < x.most*2/3 {
				t.Errorf("after %s: waits %s, want at most %s", x.holds, w, x.most)
			}
		}
	})
}

// slow is a connection that takes a second to end, as ssh does.
type slow struct {
	io.ReadWriteCloser
	left *int // of its Reads that still go on
}

func (s slow) Read(b []byte) (int, error) {
	*s.left++
	n, err := s.ReadWriteCloser.Read(b)
	if err != nil {
		time.Sleep(time.Second)
	}
	*s.left--
	return n, err
}

func TestWhileItTriesAndEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDesk()
		left := 0
		c := Start(t.Context(), func(ctx context.Context) (io.ReadWriteCloser, error) {
			conn, err := d.dial(ctx)
			return slow{conn, &left}, err
		}, hello)
		p := d.greet(t)
		p.Close()
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if s := c.State(); len(d.tries) != 2 || !s.Next.IsZero() || !errors.Is(s.Err, errCut) {
			t.Errorf("during try %d: %+v", len(d.tries), s)
		}
		c.Close()
		if left != 0 {
			t.Error("Close came back while a Read went on")
		}
	})
}

func TestTooLong(t *testing.T) {
	// text makes a line of exactly so many bytes, without its end.
	text := func(kind string, n int64, size int) string {
		return strings.Repeat("x", size-(len(line(t, kind, n, "x"))-2))
	}
	for _, x := range []struct {
		kind string
		most int
	}{{wire.KindSubmit, wire.MostCommand}, {wire.KindReport, wire.MostReport}} {
		play(t, func(t *testing.T, d *desk, c *Client) {
			p := d.greet(t)
			_, err := c.Ask(t.Context(), x.kind, text(x.kind, 1, x.most+1))
			wants(t, x.kind+" too long", err, ErrLong)
			back := ask(c, t.Context(), x.kind, text(x.kind, 2, x.most))
			l := p.next(t) // the first one was not sent
			if l.N != 2 {
				t.Errorf("%s: request %d", x.kind, l.N)
			}
			p.say(t, wire.KindAnswer, 2, wire.Answer{})
			if r := <-back; r.err != nil {
				t.Errorf("%s at the limit: %v", x.kind, r.err)
			}
		})
	}
	play(t, func(t *testing.T, d *desk, c *Client) {
		p := d.greet(t)
		for _, over := range []int{0, 1} {
			back := ask(c, t.Context(), wire.KindRead, nil)
			n := p.next(t).N
			b := line(t, wire.KindAnswer, n, map[string]string{"reason": ""})
			b = strings.Replace(b, `""`, `"`+strings.Repeat("x", wire.MostAnswer-len(b)+1+over)+`"`, 1)
			go io.WriteString(p, b)
			r := <-back
			if over == 0 && (r.err != nil || len(r.Reason) < wire.MostAnswer-100) {
				t.Errorf("an answer at the limit: %d bytes, %v", len(r.Reason), r.err)
			}
			if over == 1 {
				wants(t, "an answer over the limit", r.err, ErrLong)
			}
		}
		d.greet(t) // nothing more could be read there
	})
}

// Three bytes on the line are a whole view.Job in memory. A captured controller must not fill the machine of the command with them.
func TestAnAnswerThatGrows(t *testing.T) {
	d := newDesk()
	c := Start(t.Context(), d.dial, hello)
	defer c.Close()
	p := d.greet(t)
	back := ask(c, t.Context(), wire.KindRead, nil)
	text := fmt.Sprintf(`{"t":"answer","n":%d,"b":{"left":[{}%s]}}`+"\n", p.next(t).N, strings.Repeat(",{}", 1_390_000))
	if len(text) > wire.MostAnswer {
		t.Fatal("the test sends a line that is too long anyway")
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	go io.WriteString(p, text)
	r := <-back
	runtime.ReadMemStats(&after)
	wants(t, "the answer", r.err, ErrLong)
	if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; mb > 50 {
		t.Errorf("it took %d MB", mb)
	}
}

func TestLines(t *testing.T) {
	play(t, func(t *testing.T, d *desk, c *Client) {
		p := d.greet(t)
		for i := range mostLines {
			p.say(t, wire.KindQueue, 0, wire.Queue{QueueLength: i})
		}
		// An answer passes the lines that nobody takes: the one who should take them may wait for it.
		back := ask(c, t.Context(), wire.KindRead, nil)
		p.say(t, wire.KindAnswer, p.next(t).N, wire.Answer{})
		if r := <-back; r.err != nil {
			t.Fatal(r.err)
		}
		if !ready(c.Up()) {
			t.Fatal("the lines are there before the welcome")
		}
		for i := range mostLines {
			var q wire.Queue
			if l := <-c.Lines(); l.Kind != wire.KindQueue || json.Unmarshal(l.Body, &q) != nil || q.QueueLength != i {
				t.Errorf("line %d is %s %s", i, l.Kind, l.Body)
			}
		}
		// Nobody takes them.
		for range mostLines {
			p.say(t, wire.KindQueue, 0, wire.Queue{})
		}
		synctest.Wait()
		if !c.State().Up {
			t.Error("cut too early")
		}
		p.say(t, wire.KindQueue, 0, wire.Queue{})
		synctest.Wait()
		contains(t, c.State().Err, "nobody here takes")
		d.greet(t)
		synctest.Wait()
		if ready(c.Lines()) {
			t.Error("a line of the old connection came after the new one")
		}
	})
}

func TestUpIsTheNewest(t *testing.T) {
	play(t, func(t *testing.T, d *desk, c *Client) {
		for i := range 3 {
			p := <-d.conns
			p.next(t)
			p.say(t, wire.KindWelcome, 0, wire.Welcome{Round: int64(i)})
			synctest.Wait()
			if i < 2 {
				p.Close()
			}
		}
		if w := <-c.Up(); w.Round != 2 {
			t.Errorf("the welcome is of connection %d", w.Round)
		}
		if ready(c.Up()) {
			t.Error("there is an older one too")
		}
	})
}

func TestUnreadable(t *testing.T) {
	for _, bad := range []string{`{"t":"answer","n":1,"b":{"code":"x"}}`, `{"t":"bye","b":[]}`} {
		play(t, func(t *testing.T, d *desk, c *Client) {
			p := d.greet(t)
			back := ask(c, t.Context(), wire.KindRead, nil)
			p.next(t)
			fmt.Fprintln(p, bad)
			wants(t, bad, (<-back).err, ErrCut)
			synctest.Wait()
			contains(t, c.State().Err, "cannot be read")
			d.greet(t) // after a wait, not at once and not never
		})
	}
}

// The moments of a life: a dialer that waits, a greeting that does not come, a request on its way, a wait between tries. Close ends
// each of them at once, and so does the ctx.
func TestCloseAtAnyMoment(t *testing.T) {
	for _, byCtx := range []bool{false, true} {
		for at := time.Duration(0); at < 12*time.Second; at += 250 * time.Millisecond {
			synctest.Test(t, func(t *testing.T) {
				d := newDesk()
				dial := func(ctx context.Context) (io.ReadWriteCloser, error) {
					select {
					case <-time.After(time.Second):
						return d.dial(ctx)
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}
				ctx, cancel := context.WithCancel(t.Context())
				c := Start(ctx, dial, hello)
				controller := make(chan struct{})
				go func() { // it is slow, answers nothing and cuts
					defer close(controller)
					for {
						select {
						case p := <-d.conns:
							time.Sleep(time.Second)
							p.r.ReadString('\n')
							wire.Write(p, wire.KindWelcome, 0, welcome)
							wire.Write(p, wire.KindQueue, 0, wire.Queue{})
							go io.Copy(io.Discard, p.r)
							time.Sleep(time.Second)
							p.Close()
						case <-ctx.Done():
							return
						}
					}
				}()
				back := ask(c, context.WithoutCancel(ctx), wire.KindRead, nil)
				time.Sleep(at)
				synctest.Wait()
				start := time.Now()
				if byCtx {
					cancel()
					<-c.over
				}
				for range 2 {
					if err := c.Close(); err != nil {
						t.Error(err)
					}
				}
				if took := time.Since(start); took != 0 {
					t.Errorf("at %s: Close took %s", at, took)
				}
				if s := c.State(); s.Up || !errors.Is(s.Err, errClosed) || !s.Next.IsZero() {
					t.Errorf("at %s: %+v", at, s)
				}
				if err := (<-back).err; !errors.Is(err, ErrAway) && !errors.Is(err, ErrCut) {
					t.Errorf("at %s: %v", at, err)
				}
				_, err := c.Ask(t.Context(), wire.KindRead, nil)
				wants(t, "after Close", err, ErrAway)
				cancel()
				<-controller
			})
		}
	}
}
