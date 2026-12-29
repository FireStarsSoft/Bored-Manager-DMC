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
	"slices"
	"sync"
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
	if q.Want == wantList {
		return o.list(l, q)
	}
	conn, end := o.answer(q, func() { l.put(sign, nil) })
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
	if end.taken == nil || q.Want == wantStop { // nothing is known of it here, or nothing is left to do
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

// answer is reach with signs of life, and with an end to the waiting for a drive that hangs: a look at that can last for ever.
//
// A first request to run has no such end. Who has sent it would take that for the last word, so it hears nothing and comes again.
func (o Options) answer(q Request, sign func()) (net.Conn, *holder) {
	type answer struct {
		conn net.Conn
		end  *holder
	}
	came, moves, off := make(chan answer), make(chan struct{}), make(chan struct{})
	defer close(off)
	go func() {
		conn, end := o.reach(q, func() {
			select {
			case moves <- struct{}{}:
			case <-off:
			}
		})
		select {
		case came <- answer{conn, end}:
		case <-off:
			if conn != nil {
				conn.Close()
			}
		}
	}()
	most := time.NewTimer(o.Times.Drive)
	defer most.Stop()
	if q.Want == wantRun && !q.Again {
		most.Stop()
	}
	said := time.Now()
	for {
		select {
		case a := <-came:
			return a.conn, a.end
		case <-moves:
			if time.Since(said) >= o.Times.Beat {
				said = time.Now()
				sign()
			}
			if q.Want != wantRun || q.Again {
				most.Reset(o.Times.Drive)
			}
		case <-most.C:
			return nil, &holder{st: o.silent(q.Name)}
		}
	}
}

// silent is what is said about a command whose drive hangs. That is not its end.
func (o Options) silent(n Name) State {
	why := "a drive of this computer does not answer"
	if w, err := readWhere(filepath.Join(o.seat(n), whereFile(n.Step))); err == nil && w.Drive != nil {
		why = fmt.Sprintf("%s has its place on the drive %s, and that does not answer", n.Job, w.Drive.Name)
	}
	return State{What: Refused, Code: 69, Why: why}
}

// spawnTime is how long a new holder may take before another one is started. One of two does nothing.
const spawnTime = 10 * time.Second

// reach returns a connection to the holder, which it starts when the command was never started. Without one it returns what is to be said.
// alive is called again and again in the meantime, and not while a drive keeps it waiting. See record for what a request meets.
func (o Options) reach(q Request, alive func()) (net.Conn, *holder) {
	say := func(code int, never bool, format string, args ...any) *holder {
		return &holder{st: State{What: Refused, Never: never, Code: code, Why: fmt.Sprintf(format, args...)}}
	}
	if !slices.Contains([]string{wantRun, wantBack, wantAttach, wantStop}, q.Want) {
		return nil, say(69, false, "dmc-agent %s on this computer is too old for %q", o.Version, q.Want)
	}
	if err := q.Name.check(); err != nil {
		return nil, say(2, true, "%v", err)
	}
	var spawned time.Time
	var failed error                       // why no holder comes
	var bare time.Time                     // since when the folder is there without its record
	alone := q.Want == wantRun && !q.Again // the one who sent it has only this connection, so nobody else starts it
	end := time.Now().Add(o.Times.First)
	if q.Want != wantRun { // it starts no holder, so there is none that needs its time to come up
		end = time.Now().Add(o.Times.Drive)
	}
	at, fresh, known, err := o.place(q)
	for ; err != nil; at, fresh, known, err = o.place(q) {
		foreign := errors.Is(err, errLanguage)
		if busy := errors.Is(err, errBusy); foreign || !busy || time.Now().After(end) {
			return nil, say(69, alone && !foreign && !busy, "the command has no place on this computer: %v", err)
		}
		alive()
		time.Sleep(20 * time.Millisecond)
	}
	if known != nil {
		return nil, &holder{st: *known}
	}
	o = o.on(conf.Drive(*at.Drive))
	dir := o.record(q.Name)
	var unfit State // the drive is not right any more
	unread := say(69, false, "what %s has printed cannot be read in %s", q.Job, dir)
	looked := fresh
	for ; ; time.Sleep(20 * time.Millisecond) {
		alive()
		r, err := readRecord(dir)
		if _, there := os.Lstat(dir); isGone(err) && there == nil {
			// A record comes and goes together with its folder, so this can only be the moment between two looks, or somebody has removed it.
			if bare.IsZero() {
				bare = time.Now()
			}
			if time.Since(bare) > 2*o.Times.Room {
				return nil, say(69, false, "%s is there without its %s, so nobody knows whether %s runs. When nothing of it runs here any more, remove that folder", dir, fileJob, q.Job)
			}
			continue
		}
		bare = time.Time{}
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
				st = o.loses(at, st)
			}
			return nil, &holder{st: st}
		case err != nil:
			// Windows does not let two programs at a file while one of them writes it or wants it for itself. That passes.
			if errors.Is(err, errLanguage) || time.Now().After(end) {
				return nil, say(69, false, "%s: %v", filepath.Join(dir, fileJob), err)
			}
			continue
		case r.Key != at.Key: // for a dmc run that is its own
			if q.Want == wantRun || q.Want == wantBack {
				return nil, &holder{st: refuseKey(r)}
			}
			return nil, say(69, false, "%s has its place on the drive %s, and what stands there under its name is another command. So it is another drive than before. Nothing of that was touched", q.Job, at.Drive.Name)
		case r.State == wasTaken:
			return nil, &holder{st: r.last()}
		}
		// Also when it has ended: a holder that is still there has the folder open, and only it can remove that.
		if c, err := dial(o.Home, dir); err == nil {
			if _, err := os.Lstat(o.works(q.Name)); isGone(err) && r.State != claimed && (q.Want == wantAttach || q.Want == wantStop) {
				c.Close() // it would take the other key for that of another dmc run, and say so
				return nil, say(69, false, "%s was started by an older dmc-agent, and the program that holds it does not know %q. Only its own dmc run gets to it", q.Job, q.Want)
			}
			return c, nil
		}
		if r.State == Ended {
			if r.End != nil && !held(dir) { // else its holder is about to go, and to write that somebody has fetched it
				if h := o.fromDisk(dir, r); h != nil {
					return nil, h
				}
			}
			if time.Now().After(end) {
				return nil, unread
			}
			continue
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
		case r.State != claimed && o.doubt(q.Name, "") != nil: // the system has not ended yet what the holder has left
			free()
			if no := o.doubt(q.Name, "the program that holds it cannot be reached. When that stays so, end its processes on the computer where it works"); late && no != nil {
				return nil, &holder{st: *no}
			}
			continue
		case r.State != claimed:
			o.during(alive, func() { clearTemp(dir, r.Key) })
			free()
			r.End = &State{What: Lost, Why: "the program that held it is gone: the computer was restarted, somebody signed out there, or it was killed" + killedFor}
			if h := o.fromDisk(dir, r); h != nil {
				return nil, h
			} else if late {
				return nil, unread
			}
			continue
		case o.ended(at) != nil: // the drive was away when it was said, so its record does not have it
			last = *o.ended(at)
		case q.Want == wantBack:
			last = State{What: Lost, Why: "it was never started"}
		case q.Want != wantRun:
			last = State{What: Refused, Never: true, Code: 4, Why: q.Job + " was never started, and will not be"}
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

// fromDisk makes the holder of a command that has ended. nil: its output cannot be read, or somebody has fetched it just now, or the drive has
// gone. An end without its output must not be said then: whoever hears it lets the output be removed.
func (o Options) fromDisk(dir string, r record) *holder {
	h := o.holder(dir, r)
	h.st, h.begun, h.exited, h.done = *r.End, true, true, true
	for i, name := range []string{fileOut, fileErr} {
		f, err := os.Stat(filepath.Join(dir, name))
		if err == nil {
			h.out[i].size = f.Size()
		} else if !isGone(err) {
			return nil
		}
	}
	if now, err := readRecord(dir); err != nil || now.Key != r.Key || now.State != r.State {
		return nil
	}
	return h
}

// inFolder is for a program that connects to several holders: it has only one folder in which it is. When the drive of one of them hangs in
// just that moment, the others wait as well, and are told that their drive does not answer. Nothing false is said about an end by that.
var inFolder sync.Mutex

// dial connects to the holder. See Hold for the change of the folder.
func dial(home, dir string) (net.Conn, error) {
	inFolder.Lock()
	defer inFolder.Unlock()
	if err := os.Chdir(dir); err != nil {
		return nil, err
	}
	defer os.Chdir(home) // Windows does not rename a folder in which somebody is
	return net.DialTimeout("unix", fileSocket, time.Second)
}
