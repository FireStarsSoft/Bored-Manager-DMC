package hold

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
)

// Job is dmc-agent job: it finds or starts the holder, and then only copies. What it says itself is said in the language of a holder.
func Job(o Options, in io.Reader, out io.Writer) error {
	if err := writeLine(out, Greeting{Hold: Language, Version: o.Version}); err != nil {
		return err
	}
	r := bufio.NewReaderSize(in, 64<<10)
	raw, err := readLine(r, mostLine)
	if err != nil {
		return err
	}
	l := newLine(&pipes{r, out}, o.Times.Silence)
	l.r = r // it has more than the line already
	q, err := readRequest(raw)
	if err != nil {
		return l.tell(toldKind, State{What: Refused, Never: true, Code: 2, Why: "the request cannot be read: " + err.Error()})
	}
	conn, end := o.reach(q, func() { l.put(sign, nil) })
	if conn != nil {
		defer conn.Close()
		go Sweep(o) // not where there is no holder: it could take the lock that is needed below, and keep it for long
		if err := errors.Join(writeLine(conn, environ{os.Environ(), umask()}), writeRaw(conn, raw)); err != nil {
			return err
		}
		over := make(chan error, 2)
		go func() { _, err := io.Copy(conn, r); over <- err }()
		go func() { _, err := io.Copy(out, conn); over <- err }()
		return <-over // when one direction has ended, so has the connection
	}
	if end.taken == nil { // nothing is known of it here
		return l.tell(toldKind, end.st)
	}
	// It has ended before, and there is no holder: this does what the holder would.
	over := make(chan struct{})
	go func() { end.serve(l, q); close(over) }()
	select {
	case <-over:
	case <-l.gone:
	case <-end.taken:
		l.close()
		return end.o.settle(end.dir, end.rec) // its options are those of the drive
	}
	return nil
}

// settle is retire for a command without a holder: r is what was read of it, with its end.
func (o Options) settle(dir string, r record) error {
	free, err := lockWithin(dir, o.Times.First) // a Sweep can be at its temporary files
	if err != nil {
		return err
	}
	defer free()
	if now, err := readRecord(dir); err != nil || now.Key != r.Key || now.State == wasTaken {
		return err
	}
	return o.retire(dir, r)
}

func writeRaw(w io.Writer, line []byte) error {
	_, err := w.Write(append(line[:len(line):len(line)], '\n'))
	return err
}

// pipes are the stdin and stdout of this program. They end with it.
type pipes struct {
	io.Reader
	io.Writer
}

func (*pipes) Close() error { return nil }

// spawnTime is how long a new holder may take before another one is started. One of two does nothing.
const spawnTime = 10 * time.Second

// reach returns a connection to the holder, which it starts when the command was never started. Without one it returns what is to be said.
// alive is called now and then in the meantime: the other side takes a long silence for a cut. See record for what a request meets.
func (o Options) reach(q Request, alive func()) (net.Conn, *holder) {
	say := func(code int, never bool, format string, args ...any) *holder {
		return &holder{st: State{What: Refused, Never: never, Code: code, Why: fmt.Sprintf(format, args...)}}
	}
	if q.Want != wantRun && q.Want != wantBack {
		return nil, say(69, false, "dmc-agent %s on this computer is too old for %q", o.Version, q.Want)
	}
	if err := q.Name.check(); err != nil {
		return nil, say(2, true, "%v", err)
	}
	var spawned time.Time
	var failed error  // why no holder comes
	alone := !q.Again // the one who sent it has only this connection, so nobody else starts it
	said := time.Now()
	beat := func() {
		if time.Since(said) >= o.Times.Beat {
			said = time.Now()
			alive()
		}
	}
	end := time.Now().Add(o.Times.First)
	at, fresh, known, err := o.place(q)
	for ; err != nil; at, fresh, known, err = o.place(q) {
		foreign := errors.Is(err, errLanguage)
		if busy := errors.Is(err, errBusy); foreign || !busy || time.Now().After(end) {
			return nil, say(69, alone && !foreign && !busy, "the command has no place on this computer: %v", err)
		}
		beat()
		time.Sleep(20 * time.Millisecond)
	}
	if known != nil {
		return nil, &holder{st: *known}
	}
	o = o.on(conf.Drive(*at.Drive))
	dir := o.record(q.Name)
	var unfit State // the drive is not right any more
	looked := fresh
	for ; ; time.Sleep(20 * time.Millisecond) {
		beat()
		r, err := readRecord(dir)
		switch {
		case isGone(err):
			st, final := o.missing(at)
			if final { // the drive is there: also just now, or has it come back since the record was looked for?
				if _, err := readRecord(dir); !isGone(err) {
					continue
				}
			}
			if !final && fresh && alone && spawned.IsZero() { // so nobody has started it, or will
				st.Never, final = true, true
			}
			if final {
				o.over(q.Name, q.Key, st)
			}
			return nil, &holder{st: st}
		case err != nil:
			// Windows does not let two programs at a file while one of them writes it or wants it for itself. That passes.
			if errors.Is(err, errLanguage) || time.Now().After(end) {
				return nil, say(69, false, "%s: %v", filepath.Join(dir, fileJob), err)
			}
			continue
		case r.Key != q.Key:
			return nil, &holder{st: refuseKey(r)}
		case r.State == wasTaken:
			return nil, &holder{st: r.last()}
		}
		// Also when it has ended: a holder that is still there has the folder open, and only it can remove that.
		if c, err := dial(o.Home, dir); err == nil {
			return c, nil
		}
		if r.State == Ended && r.End != nil {
			return nil, o.fromDisk(dir, r)
		}
		if r.State == claimed && q.Want == wantRun && !looked {
			looked = true
			unfit = o.still(at, q)
		}
		free, err := lock(dir)
		if err != nil { // a holder has it, which comes to its door in a moment or is about to go
			if time.Now().After(end) {
				return nil, say(69, alone, "the program that holds the job does not answer on this computer")
			}
			continue
		}
		// Without a holder the record alone says what has been. It is read again under the lock: nobody changes it now.
		r, err = readRecord(dir)
		late := time.Now().After(end)
		var last State
		switch {
		case err != nil || r.State == Ended || r.State == wasTaken:
			free()
			continue
		case r.State != claimed:
			o.during(alive, func() { clearTemp(dir, r.Key) })
			free()
			r.End = &State{What: Lost, Why: "the program that held it is gone: the computer was restarted, somebody signed out there, or it was killed" + killedFor}
			return nil, o.fromDisk(dir, r)
		case q.Want == wantBack:
			last = State{What: Lost, Why: "it was never started"}
		case q.strange != "":
			last = State{What: Refused, Never: true, Code: 69, Why: o.tooOld(q).Error()}
		case unfit.What != "":
			last = unfit
		case failed != nil && (alone && !errors.Is(failed, errTwice) || late): // else a holder can be on its way for another connection
			last = State{What: Refused, Never: true, Code: 69, Why: failed.Error()}
		case late:
			last = State{What: Refused, Never: true, Code: 69, Why: "the program that holds the job does not come up on this computer"}
		}
		if last.What != "" { // this is for good, also for a holder or a request that is still on its way
			r.End = &last
			err := o.retire(dir, r)
			free()
			if err != nil && !alone {
				return nil, say(69, false, "%s, and this cannot be written down: %v", last.Why, err)
			}
			return nil, &holder{st: last}
		}
		free()
		if time.Since(spawned) > spawnTime {
			spawned = time.Now()
			if err := o.start(q, dir, end, alive); err != nil {
				// Another connection can have started one just now, and then that one comes.
				time.Sleep(o.Times.Room)
				failed = err
			}
		}
	}
}

// errTwice is an error of spawn: there is something with the name of the holder already.
var errTwice = errors.New("another one is there")

func (o Options) tooOld(q Request) error {
	return fmt.Errorf("dmc-agent %s on this computer is too old for this command: %s", o.Version, q.strange)
}

// start is spawn with signs of life while it waits for the system, and with an end to that. A holder that comes later than that finds a
// record that was taken.
func (o Options) start(q Request, dir string, end time.Time, alive func()) error {
	ctx, cancel := context.WithDeadline(context.Background(), end)
	defer cancel()
	over := make(chan error, 1)
	go func() { over <- o.spawn(ctx, q, dir) }()
	t := time.NewTicker(o.Times.Beat)
	defer t.Stop()
	for {
		select {
		case err := <-over:
			return err
		case <-ctx.Done():
			return errors.New("the system does not start the program that holds the job in time")
		case <-t.C:
			alive()
		}
	}
}

// during gives signs of life while something is done that can take long.
func (o Options) during(alive func(), do func()) {
	over := make(chan struct{})
	go func() { do(); close(over) }()
	t := time.NewTicker(o.Times.Beat)
	defer t.Stop()
	for {
		select {
		case <-over:
			return
		case <-t.C:
			alive()
		}
	}
}

// fromDisk makes the holder of a command that has ended.
func (o Options) fromDisk(dir string, r record) *holder {
	h := o.holder(dir, r)
	h.st, h.begun, h.exited, h.done = *r.End, true, true, true
	for i, name := range []string{fileOut, fileErr} {
		if f, err := os.Stat(filepath.Join(dir, name)); err == nil {
			h.out[i].size = f.Size()
		}
	}
	return h
}

// dial connects to the holder. See Hold for the change of the folder.
func dial(home, dir string) (net.Conn, error) {
	if err := os.Chdir(dir); err != nil {
		return nil, err
	}
	defer os.Chdir(home) // Windows does not rename a folder in which somebody is
	return net.DialTimeout("unix", fileSocket, time.Second)
}
