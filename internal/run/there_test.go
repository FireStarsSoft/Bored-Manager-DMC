package run

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/hold"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// side is the other computer. do is called for each connection, after the greeting and the request.
type side struct {
	mu       sync.Mutex
	requests []hold.Request
	cut      bool // nobody answers
	do       func(n int, s *session)
}

type session struct {
	r *bufio.Reader
	w ends
}

type ends struct {
	io.Reader
	io.WriteCloser
	in *io.PipeReader
}

func (n ends) Close() error { return errors.Join(n.in.Close(), n.WriteCloser.Close()) }

func (s *session) frame(kind byte, data string) {
	b := binary.BigEndian.AppendUint32([]byte{kind}, uint32(len(data)))
	s.w.Write(append(b, data...))
}

// hears waits for a frame of this kind, or for the end.
func (s *session) hears(kind byte) bool {
	for {
		var head [5]byte
		if _, err := io.ReadFull(s.r, head[:]); err != nil {
			return false
		}
		if _, err := s.r.Discard(int(binary.BigEndian.Uint32(head[1:]))); err != nil {
			return false
		}
		if head[0] == kind {
			return true
		}
	}
}

func (s *side) dial(context.Context) (io.ReadWriteCloser, error) {
	toR, toW := io.Pipe()
	fromR, fromW := io.Pipe()
	far := &session{r: bufio.NewReader(toR), w: ends{toR, fromW, toR}}
	go func() {
		defer far.w.Close()
		s.mu.Lock()
		cut := s.cut
		s.mu.Unlock()
		if cut {
			return
		}
		io.WriteString(fromW, "a word of the shell\n"+`{"hold":1,"version":"9.9.9"}`+"\n")
		text, err := far.r.ReadBytes('\n')
		if err != nil {
			return
		}
		var q hold.Request
		json.Unmarshal(text, &q)
		s.mu.Lock()
		s.requests = append(s.requests, q)
		n := len(s.requests)
		s.mu.Unlock()
		s.do(n, far)
	}()
	return ends{fromR, toW, fromR}, nil
}

func (s *side) hangsUp(yes bool) {
	s.mu.Lock()
	s.cut = yes
	s.mu.Unlock()
}

// far makes the command for it, whose output goes to out.
func (s *side) far(out io.Writer) *There {
	c, _ := NewThere([]string{"make", "a b"})
	c.Way = func(wire.Seat) (link.Dialer, error) { return s.dial, nil }
	c.In, c.Out, c.Err = strings.NewReader(""), out, out
	return c
}

func finished(state string) func(int, *session) {
	return func(_ int, s *session) {
		s.frame('s', `{"what":"running"}`)
		s.frame('o', "hello")
		s.frame('s', state)
		s.hears('a')
	}
}

func TestThere(t *testing.T) {
	outside(t)
	const tail = " asked=8/6g"
	for name, c := range map[string]struct {
		state string
		exit  int
		last  string
		says  string
	}{
		"well":     {`{"what":"ended","exit":0}`, 0, "started=yes state=released exit=0 code=0", ""},
		"seven":    {`{"what":"ended","exit":7}`, 7, "started=yes state=released exit=7 code=0", ""},
		"windows":  {`{"what":"ended","exit":3221225477}`, 3221225477, "started=yes state=released exit=3221225477 code=0", ""},
		"killed":   {`{"what":"ended","exit":137}`, 137, "started=yes state=released exit=137 code=0", "often for lack of memory"},
		"unable":   {`{"what":"ended","exit":0,"unable":127,"why":"make is not there"}`, 127, "started=no state=released exit=none code=2", "make is not there"},
		"limit":    {`{"what":"ended","exit":0,"limit_s":86400}`, 76, "started=yes state=released exit=0 code=76", "j143 was ended after 24 h suspended, because nobody came back to it"},
		"lost":     {`{"what":"lost","why":"the holder is gone"}`, 76, "started=yes state=lost exit=none code=76", "j143 is lost: the holder is gone"},
		"refused":  {`{"what":"refused","never":true,"code":2,"why":"too long"}`, 125, "started=no state=released exit=none code=2", "too long"},
		"too full": {`{"what":"ended","exit":137,"stops":2,"short":true}`, 137, "started=yes state=released exit=137 code=0", "the end of the output of j143 is missing"},
	} {
		t.Run(name, func(t *testing.T) {
			d, s := &desk{turn: 1}, &side{do: finished(c.state)}
			var out bytes.Buffer
			got, _ := run(t, Options{Submit: submit, Child: s.far(&out), Most: -1}, d.on, nil)
			check(t, got, c.exit, "DMC_RESULT id=j143 "+c.last+tail)
			contains(t, got.errs, c.says)
			if out.String() != "hello" {
				t.Errorf("%q", out.String())
			}
			if !d.end {
				t.Error("the seat was not given back")
			}
			if name == "too full" && strings.Contains(got.errs, "lack of memory") {
				t.Error("who has ended it need not be told what else it could be")
			}
			q := s.requests[0]
			if q.Project != "shop" || q.Job != "j143" || q.Step != "" || q.Key == "" || q.Machine != seat.Machine || q.CPU != asked.CPU || q.Mem != asked.Mem ||
				strings.Join(q.Args, "|") != "make|a b" || !strings.Contains(strings.Join(q.Env, " "), "DMC_MACHINE=local DMC_CPUS=8") {
				t.Errorf("%+v", q)
			}
		})
	}
}

// Another command stands there under the name of the seat. It may run, so the seat is not given back under it. A step has a name of its own.
func TestThereAnother(t *testing.T) {
	outside(t)
	for _, code := range []string{"5", "69"} {
		state := `{"what":"refused","code":` + code + `,"why":"another one"}`
		d, s := &desk{turn: 1}, &side{do: func(_ int, x *session) { x.frame('s', state) }}
		got, _ := run(t, Options{Submit: submit, Child: s.far(io.Discard), Most: -1}, d.on, nil)
		check(t, got, 125, "DMC_RESULT id=j143 started=no state=running exit=none code="+code+" asked=8/6g")
		contains(t, got.errs, "dmc: another one\n")
		contains(t, got.errs, "j143 keeps its seat. To end it: dmc stop j143")
		if d.end || d.left {
			t.Error("the seat was given back under the command that is there")
		}

		d = &desk{turn: 1}
		d.on(1, wire.KindSubmit, submit)
		d.granted = true
		got, _ = run(t, Options{Lease: "j143", Child: s.far(io.Discard), Most: -1}, d.on, nil)
		check(t, got, 125, "DMC_RESULT id=j143 started=no state=released exit=none code="+code+" asked=8/6g")
		if d.steps != 1 || d.end {
			t.Error("the step was not given back alone")
		}
	}
}

// After a cut the other side has some trouble and refuses. The command may run all the same, so this is only one more try.
func TestThereRefusedAfterACut(t *testing.T) {
	outside(t)
	d := &desk{turn: 1}
	s := &side{do: func(n int, x *session) {
		switch n {
		case 1:
			x.frame('s', `{"what":"running"}`)
		case 2, 3:
			x.frame('s', `{"what":"refused","code":69,"why":"job.json cannot be read"}`)
		default:
			x.frame('s', `{"what":"running"}`)
			x.frame('s', `{"what":"ended","exit":7}`)
			x.hears('a')
		}
	}}
	got, _ := run(t, Options{Submit: submit, Child: s.far(io.Discard), Most: -1}, d.on, nil)
	check(t, got, 7, "DMC_RESULT id=j143 started=yes state=released exit=7 code=0 asked=8/6g")
	contains(t, got.errs, "job.json cannot be read")
}

// Nobody greets for a minute. The seat is held in the meantime, and then it goes back.
func TestThereNobodyGreets(t *testing.T) {
	outside(t)
	d, s := &desk{turn: 1}, &side{cut: true}
	c := s.far(io.Discard)
	got, _ := run(t, Options{Submit: submit, Child: c, Most: -1}, d.on, nil)
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=released exit=none code=69 asked=8/6g")
	contains(t, got.errs, "nothing was started there: the connection was cut")
	if !d.end || d.exit != nil || got.took != 90*time.Second { // 30 seconds in the queue, and the whole minute
		t.Errorf("after %v: %+v", got.took, d)
	}
}

func TestThereWithoutAWay(t *testing.T) {
	outside(t)
	d, s := &desk{turn: 1}, &side{}
	c := s.far(io.Discard)
	c.Way = func(wire.Seat) (link.Dialer, error) { return nil, never{} }
	got, _ := run(t, Options{Submit: submit, Child: c, Most: -1}, d.on, nil)
	check(t, got, 125, "DMC_RESULT id=j143 started=no state=released exit=none code=3 asked=8/6g")
}

type never struct{}

func (never) Error() string { return "no way" }
func (never) ExitCode() int { return 3 }

// The line is cut for good after the start. A Ctrl-C cannot reach the command then, and SIGTERM is not meant for it.
func TestThereLeft(t *testing.T) {
	outside(t)
	for sig, c := range map[os.Signal]struct {
		exit int
		says string
	}{
		os.Interrupt:    {130, "the line is down: j143 goes on and keeps its seat. To end it: dmc stop j143"},
		syscall.SIGTERM: {143, "dmc: j143 goes on and keeps its seat"},
	} {
		d := &desk{turn: 1}
		s := &side{}
		s.do = func(_ int, x *session) {
			x.frame('s', `{"what":"running"}`)
			s.hangsUp(true)
		}
		got, _ := run(t, Options{Submit: submit, Child: s.far(io.Discard), Most: -1}, d.on, func(f *fake) {
			time.Sleep(10 * time.Minute)
			f.stop <- sig
		})
		check(t, got, c.exit, "DMC_RESULT id=j143 started=yes state=running exit=none code=69 asked=8/6g")
		contains(t, got.errs, c.says)
		if d.end {
			t.Error("the seat was given back under the command")
		}
	}
}

// The line is there again, and the drive of the command does not answer. That is said, and not that the line is down.
func TestThereLeftWithADriveThatHangs(t *testing.T) {
	outside(t)
	d, s := &desk{turn: 1}, &side{}
	s.do = func(n int, x *session) {
		if n == 1 {
			x.frame('s', `{"what":"running"}`)
			return
		}
		x.frame('s', `{"what":"refused","code":69,"why":"j143 has its place on the drive e, and that does not answer"}`)
	}
	got, _ := run(t, Options{Submit: submit, Child: s.far(io.Discard), Most: -1}, d.on, func(f *fake) {
		time.Sleep(10*time.Minute + time.Second)
		f.stop <- os.Interrupt
	})
	check(t, got, 130, "DMC_RESULT id=j143 started=yes state=running exit=none code=69 asked=8/6g")
	contains(t, got.errs, "dmc: j143 has its place on the drive e, and that does not answer: j143 goes on and keeps its seat. To end it: dmc stop j143")
	if strings.Count(got.errs, "the line is down") != 1 || d.end {
		t.Errorf("%s\nthe seat was given back: %v", got.errs, d.end)
	}
}

// The controller has ended the seat, then the line is cut, and then comes the Ctrl-C. Nobody promises a seat that is gone.
func TestThereLeftWithoutASeat(t *testing.T) {
	outside(t)
	d, s, holds := &desk{turn: 1}, &side{}, 0
	s.do = func(_ int, x *session) {
		x.frame('s', `{"what":"running"}`)
		go x.hears(0) // it reads, and nothing of it is meant
		time.Sleep(5 * time.Minute)
		s.hangsUp(true)
	}
	got, _ := run(t, Options{Submit: submit, Child: s.far(io.Discard), Most: -1}, func(n int, kind string, body any) (wire.Answer, error) {
		if kind == wire.KindHold {
			if holds++; holds > 1 {
				return wire.Answer{Code: 4, Reason: "gone"}, nil
			}
		}
		return d.on(n, kind, body)
	}, func(f *fake) {
		time.Sleep(10 * time.Minute)
		f.stop <- os.Interrupt
	})
	check(t, got, 130, "DMC_RESULT id=j143 started=yes state=idle exit=none code=69 asked=8/6g")
	contains(t, got.errs, "the line is down: j143 goes on. To end it: dmc stop j143")
}

// The line was cut behind the request, so nobody knows whether the command runs. The words do not claim it, and the seat stays.
func TestThereMayRun(t *testing.T) {
	outside(t)
	d, s := &desk{turn: 1}, &side{}
	s.do = func(int, *session) { s.hangsUp(true) }
	got, _ := run(t, Options{Submit: submit, Child: s.far(io.Discard), Most: -1}, d.on, func(f *fake) {
		time.Sleep(10 * time.Minute)
		f.stop <- os.Interrupt
	})
	check(t, got, 130, "DMC_RESULT id=j143 started=yes state=running exit=none code=69 asked=8/6g")
	contains(t, got.errs, "j143 may run there. Trying again")
	contains(t, got.errs, "the line is down: j143 may run there and keeps its seat. To end it: dmc stop j143")
	if strings.Contains(got.errs, "j143 goes on") || d.end {
		t.Errorf("%s\nthe seat was given back: %v", got.errs, d.end)
	}
}

// SIGTERM is for this program alone, also when the command could be told.
func TestThereTerminated(t *testing.T) {
	outside(t)
	d, asked := &desk{turn: 1}, false
	s := &side{do: func(_ int, x *session) {
		x.frame('s', `{"what":"running"}`)
		asked = x.hears('k')
	}}
	got, _ := run(t, Options{Submit: submit, Child: s.far(io.Discard), Most: -1}, d.on, func(f *fake) {
		time.Sleep(45 * time.Second)
		f.stop <- syscall.SIGTERM
	})
	check(t, got, 143, "DMC_RESULT id=j143 started=yes state=running exit=none code=69 asked=8/6g")
	if d.end || asked {
		t.Errorf("the seat was given back: %v; the command was asked to end: %v", d.end, asked)
	}
}

// With a line a Ctrl-C asks the command to end, and its own exit code counts.
func TestThereStop(t *testing.T) {
	outside(t)
	d := &desk{turn: 1}
	s := &side{do: func(_ int, x *session) {
		x.frame('s', `{"what":"running"}`)
		if x.hears('k') {
			x.frame('s', `{"what":"ended","exit":3,"stops":1}`)
			x.hears('a')
		}
	}}
	got, _ := run(t, Options{Submit: submit, Child: s.far(io.Discard), Most: -1}, d.on, func(f *fake) {
		time.Sleep(time.Minute)
		f.stop <- os.Interrupt
	})
	check(t, got, 3, "DMC_RESULT id=j143 started=yes state=released exit=3 code=0 asked=8/6g")
	if !d.end || d.exit == nil || *d.exit != 3 {
		t.Errorf("%+v", d)
	}
}

// A step has a name of its own, which never looks like the ID of a job.
func TestThereStep(t *testing.T) {
	outside(t)
	var names []string
	for range 20 {
		d, s := &desk{turn: 1}, &side{do: finished(`{"what":"ended","exit":0}`)}
		d.on(1, wire.KindSubmit, submit)
		d.granted = true
		run(t, Options{Lease: "j143", Child: s.far(io.Discard), Most: -1}, d.on, nil)
		if len(s.requests) != 1 {
			t.Fatal("no request")
		}
		names = append(names, s.requests[0].Step)
	}
	for i, n := range names {
		if len(n) != 21 || n[0] != 's' || strings.Contains(n, "j") || i > 0 && n == names[i-1] {
			t.Errorf("%q", n)
		}
	}
}
