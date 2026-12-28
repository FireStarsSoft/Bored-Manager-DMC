package hold

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/program"
)

// holder is one command with everything that is known of it. One that has ended, or was lost, is made again from the disk.
type holder struct {
	o    Options
	dir  string // of its record
	tree tree

	// These two are only replaced by tests.
	write func(*os.File, []byte) (int, error) // a part of the output to the disk
	grow  func(name string) (tree, error)

	begin   sync.Mutex // held while the command is started
	force   sync.Once
	all     sync.Once
	giveUp  chan struct{} // closed when nobody waits for room any more
	taken   chan struct{} // closed when somebody has everything
	written chan struct{} // closed when the end is on the disk
	cleared chan struct{} // closed when the temporary files have gone, or cannot go
	kick    chan struct{} // wakes the watch: somebody has left

	mu     sync.Mutex
	news   chan struct{} // closed and made anew with every change below
	told   int           // counts the changes that a caller is told
	rec    record
	st     State
	begun  bool // the command was started, or it is known that it cannot
	exited bool
	done   bool // st is the last one, and all of the output is there
	out    [2]stream
	in     stdin
	line   *line // of who is connected

	// For the suspension. Times are those of clock.
	heard  time.Duration // the last word of a caller
	since  time.Duration // suspended since then
	frozen bool
	next   time.Duration // not before this: something was in the way
	times  conf.JobTimes
	endAt  time.Duration // since then times.End is what it is
}

// stream is stdout or stderr.
type stream struct {
	f    *os.File // for writing
	size int64
	full bool
	busy bool // a write is under way
}

// stdin is what has come and what the command has not taken yet.
type stdin struct {
	got, used int64
	wait      []byte
	end       bool
	shut      bool // nobody reads it any more
}

func (o Options) holder(dir string, r record) *holder {
	return &holder{
		o: o, dir: dir, rec: r, st: State{What: running}, times: conf.DefaultJobTimes(),
		write: (*os.File).Write, grow: newTree,
		giveUp: make(chan struct{}), taken: make(chan struct{}), written: make(chan struct{}), cleared: make(chan struct{}),
		kick: make(chan struct{}, 1), news: make(chan struct{}),
	}
}

// changed wakes everybody who waits for news. It is called with mu held.
func (h *holder) changed() {
	close(h.news)
	h.news = make(chan struct{})
}

// tell is changed for something that the caller hears in words.
func (h *holder) tell() {
	h.told++
	h.changed()
}

// Hold keeps the command whose record is in dir. It returns when the command has ended and nobody is connected any more.
func Hold(o Options, dir string) error {
	o.base = filepath.Dir(filepath.Dir(dir)) // see record
	// A dmc-agent job looks for a moment whether there is a holder.
	free, err := lockSoon(dir)
	if err != nil {
		return err
	}
	defer free()
	r, err := readRecord(dir)
	if err != nil {
		return err
	}
	if r.State != claimed {
		return fmt.Errorf("the command of %s was started before", r.Name)
	}
	o.drive = r.Drive
	h := o.holder(dir, r)
	if o.test != nil {
		o.test(h)
	}
	// The address of a socket may have only about a hundred bytes: from its own folder one is enough.
	if err := os.Chdir(dir); err != nil {
		return err
	}
	os.Remove(fileSocket)
	door, err := net.ListenUnix("unix", &net.UnixAddr{Name: fileSocket, Net: "unix"})
	if err != nil {
		return err
	}
	door.SetUnlinkOnClose(false) // by then this is another folder
	defer door.Close()
	if err := os.Chdir(o.base); err != nil {
		return err
	}
	go func() {
		for {
			c, err := door.Accept()
			if err != nil {
				return
			}
			go h.meet(c)
		}
	}()

	first := time.NewTimer(o.Times.First)
	defer first.Stop()
	if !h.until(func() bool { return h.begun }, first.C) {
		h.begin.Lock() // nobody starts it from now on, and this holder goes. The next request starts another one
		if !h.begun {
			return nil
		}
		h.begin.Unlock()
	}
	h.until(func() bool { return h.done }, nil)
	select {
	case <-h.taken:
		h.hangUp() // who has everything does not wait for the temporary files to go
	case <-h.cleared:
	}
	<-h.cleared // until then this has the lock and the door, so whoever comes hears the end from here
	select {
	case <-h.taken:
	case <-h.written:
		h.until(func() bool { return h.line == nil || h.isTaken() }, nil)
	}
	if !h.isTaken() {
		return nil // what there is lies on the disk
	}
	door.Close()
	h.hangUp()
	<-h.written // nobody else writes the record from now on. With taken this does not wait for room any more
	h.mu.Lock()
	r = h.rec
	h.mu.Unlock()
	return o.retire(dir, r)
}

func (h *holder) hangUp() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.line != nil {
		h.line.close()
	}
}

func (h *holder) isTaken() bool {
	select {
	case <-h.taken:
		return true
	default:
		return false
	}
}

// until waits for something that is true under mu. false: the time was over before.
func (h *holder) until(is func() bool, over <-chan time.Time) bool {
	for {
		h.mu.Lock()
		yes, news := is(), h.news
		h.mu.Unlock()
		if yes {
			return true
		}
		select {
		case <-news:
		case <-over:
			return false
		}
	}
}

// meet serves one dmc-agent job.
func (h *holder) meet(c net.Conn) {
	l := newLine(c, h.o.Times.Silence)
	defer l.close()
	var e environ
	b, err := readLine(l.r, mostLine)
	if err != nil || json.Unmarshal(b, &e) != nil {
		return
	}
	if b, err = readLine(l.r, mostLine); err != nil {
		return
	}
	q, err := readRequest(b)
	if err != nil {
		return
	}
	switch {
	case q.Key != h.rec.Key:
		l.tell(toldKind, refuseKey(record{Name: h.rec.Name}))
		return
	case q.Want != wantRun && q.Want != wantBack: // of a dmc-agent job that is newer: it must not take the place of the caller
		l.tell(toldKind, State{What: Refused, Code: 69, Why: fmt.Sprintf("the program that holds %s is from dmc-agent %s and too old for %q", h.rec.Job, h.o.Version, q.Want)})
		return
	}
	h.begin.Lock()
	if !h.begun {
		if q.Want != wantRun || q.strange != "" {
			h.begin.Unlock()
			return
		}
		h.start(l, q, e)
	}
	h.begin.Unlock()
	h.serve(l, q)
}

// start runs the command, or finds out that it cannot.
func (h *holder) start(l *line, q Request, e environ) {
	err := h.launch(q, e)
	h.mu.Lock()
	h.begun = true
	h.line = l // already now: when it cannot be started the end comes at once, and Hold does not stay when nobody is connected
	h.heard = clock()
	h.changed()
	h.mu.Unlock()
	if err == nil {
		go h.watch()
		return
	}
	s := State{What: Refused, Never: true, Code: 2, Why: err.Error()}
	var unable *program.Unable
	var here *setupError
	switch {
	case errors.As(err, &unable):
		s = State{What: Ended, Unable: unable.Code, Why: err.Error()}
	case errors.As(err, &here):
		s.Code = 69
	}
	if h.tree != nil {
		h.tree.close()
	}
	h.finish(s)
}

// setupError is a trouble of this computer, not of the command. Nothing was started.
type setupError struct{ error }

func (h *holder) launch(q Request, e environ) (err error) {
	ours := func(err error) error { return &setupError{err} }
	work, err := h.o.folderFor(h.rec.Name)
	if err != nil {
		return ours(fmt.Errorf("cannot use the folder for %s: %w", h.rec.Project, err))
	}
	temp, err := makeTemp(h.dir, h.rec.Key)
	if err != nil {
		return ours(fmt.Errorf("cannot make the folder for temporary files: %w", err))
	}
	if h.tree, err = h.grow(h.rec.unit()); err != nil {
		return ours(err)
	}
	// From here on this process has the environment and the place of the command: its program is looked for with them.
	if err := os.Chdir(work); err != nil {
		return ours(err)
	}
	os.Clearenv()
	for _, v := range e.Environ {
		if name, value, ok := strings.Cut(v, "="); ok && name != "" { // Windows has some that begin with =
			os.Setenv(name, value)
		}
	}
	cmd, err := program.Command(q.Args)
	if err != nil {
		return err
	}
	// The temporary folder is not for WSL: many programs there do not work with one on a drive of Windows.
	cmd.Env = append(append(os.Environ(), "TEMP="+temp, "TMP="+temp, "TMPDIR="+temp),
		program.Shared(append(slices.Clone(q.Env), "DMC_DIR="+work, "DMC_DRIVE="+h.o.drive))...)

	var theirs [3]*os.File // the ends of the pipes for the command
	var mine [3]*os.File
	defer func() {
		for i := range theirs {
			theirs[i].Close()
			if err != nil {
				mine[i].Close()
			}
		}
		for i := range h.out {
			if err != nil {
				h.out[i].f.Close()
			}
		}
	}()
	for i := range theirs {
		r, w, err := os.Pipe()
		if err != nil {
			return ours(err)
		}
		if theirs[i], mine[i] = w, r; i == 0 {
			theirs[i], mine[i] = r, w
		}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = theirs[0], theirs[1], theirs[2]
	for i, name := range []string{fileOut, fileErr} {
		if h.out[i].f, err = os.OpenFile(filepath.Join(h.dir, name), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600); err != nil {
			return ours(err)
		}
	}
	// This has to be on the disk first: whoever finds it without a holder knows that the command may have run.
	if err := h.note(running); err != nil {
		return ours(fmt.Errorf("cannot write down that the command starts: %w", err))
	}
	// Behind that: of two that start at the same time at least one finds the other.
	among := h.o.among(h.rec.Name)
	h.mu.Lock()
	h.st.Among = among
	h.mu.Unlock()
	if err := withUmask(e.Umask, func() error { return h.tree.start(cmd) }); err != nil {
		return program.Failed(cmd, err)
	}
	var copies sync.WaitGroup
	for i := range h.out {
		copies.Go(func() { h.keep(mine[i+1], i) })
	}
	go h.feed(mine[0])
	go h.wait(cmd, &copies)
	return nil
}

// note writes down how the command stands. It is called by the one goroutine that starts it, or with mu held.
func (h *holder) note(state string) error {
	h.rec.State, h.rec.Since = state, time.Now().UTC().Round(time.Second)
	return h.rec.write(h.dir)
}

// wait sees the command end, and ends what it has left behind.
func (h *holder) wait(cmd *exec.Cmd, copies *sync.WaitGroup) {
	cmd.Wait() // its error only repeats the exit code
	h.mu.Lock()
	h.exited = true
	h.in.shut = true
	h.changed()
	h.mu.Unlock()
	h.tree.kill()

	all := make(chan struct{})
	go func() { copies.Wait(); close(all) }()
	h.last(all)
	h.tree.close()

	h.mu.Lock()
	s := h.st
	s.What, s.Exit, s.Full = Ended, program.ExitCode(cmd.ProcessState), ""
	h.mu.Unlock()
	h.finish(s)
}

// last waits for the end of the output. A process outside of the tree can keep a pipe open for ever, so there is an end to this when
// nothing comes any more. A disk that is slow or full has all the time, until somebody wants the end by force.
func (h *holder) last(all <-chan struct{}) {
	busy, had := false, int64(-1)
	for quiet := time.Duration(0); quiet < h.o.Times.Grace; {
		const step = 100 * time.Millisecond
		select {
		case <-all:
			return
		case <-time.After(step):
		}
		force := false
		select {
		case <-h.giveUp:
			force = true
		default:
		}
		h.mu.Lock()
		a, b := &h.out[0], &h.out[1]
		busy = a.busy || b.busy
		if quiet += step; a.full || b.full || busy && !force || a.size+b.size != had {
			quiet = 0
		}
		had = a.size + b.size
		h.mu.Unlock()
	}
	if busy { // otherwise the pipes are empty, and nothing of the command is missing
		h.mu.Lock()
		h.st.Short = true
		h.mu.Unlock()
	}
}

// finish makes s the last word. It tries to write it down for as long as there is no room. The temporary files go behind that: there can be
// many, and when this program is ended in the meantime, the end of the command has to be known.
func (h *holder) finish(s State) {
	h.mu.Lock()
	h.st, h.done = s, true
	end := s
	if s.What == Refused && s.Code == 2 { // it can quote an argument, and there can be a secret in that
		end.Why = "the command could not be started. Only who was connected at that time was told why"
	}
	h.rec.End = &end
	h.tell()
	h.mu.Unlock()
	go func() {
		defer close(h.written)
		note := func() bool {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.note(Ended) == nil
		}
		clear := func() {
			clearTemp(h.dir, h.rec.Key) // what cannot go now goes with Sweep
			close(h.cleared)
		}
		if note() {
			go clear()
			return
		}
		clear() // it can make the room that is missing
		for !note() {
			select {
			case <-time.After(h.o.Times.Room):
			case <-h.taken:
				return
			}
		}
	}()
}

// keep copies one stream of the command to the disk. While there is no room it does not read on, so the command waits with its next print.
func (h *holder) keep(r *os.File, i int) {
	defer r.Close()
	s := &h.out[i]
	defer s.f.Close()
	b := make([]byte, oneFrame)
	for {
		n, err := r.Read(b)
		for part := b[:n]; len(part) > 0; {
			h.mu.Lock()
			s.busy = true
			h.mu.Unlock()
			m, bad := h.write(s.f, part)
			part = part[m:]
			h.mu.Lock()
			s.busy = false
			s.size += int64(m)
			if s.full != (bad != nil) {
				s.full = bad != nil
				if h.st.Full = ""; h.out[0].full || h.out[1].full {
					h.st.Full = h.noRoom(cmp.Or(bad, errNoRoom))
				}
				h.told++
			}
			h.changed()
			h.mu.Unlock()
			if bad == nil {
				continue
			}
			select {
			case <-time.After(h.o.Times.Room):
			case <-h.giveUp:
				h.mu.Lock()
				h.st.Short, s.full = true, false
				h.mu.Unlock()
				return
			}
		}
		if err != nil {
			return
		}
	}
}

var errNoRoom = errors.New("no space")

func (h *holder) noRoom(err error) string {
	if errors.Is(err, errNoRoom) || isFull(err) {
		return fmt.Sprintf("no space on %s for the output of %s", cmp.Or(filepath.VolumeName(h.dir), "the disk of "+h.o.root()), h.rec.Job)
	}
	return fmt.Sprintf("cannot write the output of %s: %v", h.rec.Job, err)
}

// feed gives stdin to the command in small parts, so that the caller hears early that there is room for more.
func (h *holder) feed(w *os.File) {
	defer w.Close()
	for {
		h.mu.Lock()
		b, end, shut, news := h.in.wait, h.in.end, h.in.shut, h.news
		h.mu.Unlock()
		switch {
		case shut:
			h.drop()
			return
		case len(b) > 0:
			b = b[:min(len(b), oneFrame)]
			_, err := w.Write(b)
			h.mu.Lock()
			h.in.wait = h.in.wait[len(b):]
			h.in.used += int64(len(b))
			h.in.shut = h.in.shut || err != nil
			h.changed()
			h.mu.Unlock()
		case end:
			return
		default:
			<-news
		}
	}
}

// drop takes what nobody reads, as a closed pipe does: the caller must not wait for it.
func (h *holder) drop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.in.used += int64(len(h.in.wait))
	h.in.wait = nil
	h.changed()
}

// serve talks with a caller until the connection is over.
func (h *holder) serve(l *line, q Request) {
	h.mu.Lock()
	if h.line != nil && h.line != l {
		h.line.close() // of the same caller, who has given it up
	}
	h.line = l
	h.heard = clock()
	s := h.state()
	s.Slept = int64(h.wake() / time.Second)
	told := h.told
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if h.line == l {
			h.line = nil
			h.changed()
		}
		h.mu.Unlock()
		select {
		case h.kick <- struct{}{}:
		default:
		}
	}()
	if s.What == running {
		if l.tell(toldKind, s) != nil {
			return
		}
	} else {
		told--
	}
	go l.beat(h.o.Times.Beat)
	go h.send(l, [2]int64{q.Out, q.Err}, told)
	for {
		kind, data, err := l.get()
		if err != nil {
			return
		}
		h.mu.Lock()
		if h.line != l { // what this one has read goes with it: the next one was told what is here, and sends all behind that again
			h.mu.Unlock()
			return
		}
		h.heard = clock()
		var then func()
		switch kind {
		case input:
			if len(h.in.wait)+len(data) > 2*window {
				l.close()
				break
			}
			h.in.got += int64(len(data))
			if h.in.shut {
				h.in.used += int64(len(data))
			} else {
				h.in.wait = append(h.in.wait, data...)
			}
			h.changed()
		case inputZ:
			h.in.end = true
			h.changed()
		case stop:
			then = h.asked()
		case taken:
			if h.done {
				h.all.Do(func() { close(h.taken) })
				h.changed()
				h.mu.Unlock()
				<-l.gone // Hold closes it
				return
			}
		}
		h.mu.Unlock()
		if then != nil {
			then()
		}
	}
}

// state is called with mu held.
func (h *holder) state() State {
	s := h.st
	s.In = h.in.got
	return s
}

// send brings the output from where the caller has it, and at the end the last state.
func (h *holder) send(l *line, at [2]int64, told int) {
	defer l.close()
	used := int64(-1) // said in any case: the connection before may have been cut with it on its way
	var files [2]*os.File
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	b := make([]byte, oneFrame)
	for {
		h.mu.Lock()
		s, count, taken, done, news := h.state(), h.told, h.in.used, h.done, h.news
		size := [2]int64{h.out[0].size, h.out[1].size}
		h.mu.Unlock()
		if count != told && !done {
			if told = count; l.tell(toldKind, s) != nil {
				return
			}
		}
		if taken > used {
			if used = taken; l.tell(usedKind, used) != nil {
				return
			}
		}
		more := false
		for i, name := range []string{fileOut, fileErr} {
			n := min(size[i]-at[i], int64(len(b)))
			if n <= 0 {
				continue
			}
			if files[i] == nil {
				f, err := os.Open(filepath.Join(h.dir, name))
				if err != nil {
					return
				}
				files[i] = f
			}
			m, err := files[i].ReadAt(b[:n], at[i])
			if err != nil && !errors.Is(err, io.EOF) || m == 0 {
				return
			}
			if l.put([]byte{output, errput}[i], b[:m]) != nil {
				return
			}
			at[i] += int64(m)
			more = true
		}
		if more {
			continue
		}
		if done {
			if l.tell(toldKind, s) == nil {
				for i := range files { // the caller says when it has all, and then they have to go
					files[i].Close()
					files[i] = nil
				}
				<-l.gone
			}
			return
		}
		select {
		case <-news:
		case <-l.gone:
			return
		}
	}
}

// beat says something now and then: the other side takes a long silence for a cut.
func (l *line) beat(every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			if l.put(sign, nil) != nil {
				l.close()
				return
			}
		case <-l.gone:
			return
		}
	}
}

// stop asks the command to end. The second time, or after Times.Grace, it is ended.
func (h *holder) stop() {
	h.mu.Lock()
	then := h.asked()
	h.mu.Unlock()
	then()
}

// asked is stop with mu held: whoever connects next is told of it. What it returns is to be called without mu.
func (h *holder) asked() (then func()) {
	h.st.Stops++
	first := h.st.Stops == 1
	h.wake()
	if first && h.begun && !h.exited && !h.done { // done without exited: it could not be started
		h.tree.ask() // it fails when the command has just ended
	}
	h.tell()
	if !first {
		return h.end
	}
	return func() { time.AfterFunc(h.o.Times.Grace, h.end) }
}

func (h *holder) end() {
	h.force.Do(func() {
		close(h.giveUp)
		h.mu.Lock()
		over := h.exited || h.done || h.tree == nil // then its end does the same
		h.mu.Unlock()
		if !over {
			h.tree.kill()
		}
	})
}

func refuseKey(r record) State {
	s := State{What: Refused, Code: 5, Why: fmt.Sprintf("another dmc run has sent a command for %s to this computer already", r.Job)}
	if r.State == wasTaken {
		s.Never = true
		s.Why += ", and that one is over"
	}
	return s
}

// isGone also when a file stands where the folder should be.
func isGone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
