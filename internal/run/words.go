package run

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// notStarted is the exit code of dmc run when the work was not started. The last line has the reason.
const notStarted = 125

// longest is how much of one text from the controller is shown.
const longest = 500

// The words after state= in the last line.
const (
	released  = "released"  // the end was told: the seat is given back or closing
	lost      = "lost"      // the machine restarted under the work
	idle      = "idle"      // the seat had ended before the work
	dropped   = "dropped"   // likewise, by the owner
	unknown   = "unknown"   // the work has ended or was not started, but the controller could not be told
	queued    = "queued"    // not started, the ticket is still there: code 75 or 69
	refused   = "refused"   // not started; with an ID its ticket or seat may still be there, as with code 3 or 5
	cancelled = "cancelled" // not started, and the ticket is gone
	expired   = "expired"   // likewise
	working   = "running"   // the work goes on without dmc run, and keeps the seat; only with --there
)

// result is how a command ended.
type result struct {
	started bool
	state   string
	exit    int64 // of the work; not started: 126 or 127 when that was the fault of the command itself, otherwise 0
	code    int   // of dmc

	// Only of work on the machine of the seat.
	none  bool // it was started, and nobody knows its exit code
	leave int  // not 0: the exit code of dmc run, whatever that of the work is
	asked bool // somebody wanted its end
}

// Refuse is for dmc run when it ends before Run: a wrong flag, or an error of NewChild. It prints the reason and the last line, and
// returns the exit code. An error with a method ExitCode, such as for a controller that does not answer, sets the code in the last
// line; any other one is a wrong request.
func Refuse(out, errs io.Writer, err error) int { return refuse(out, errs, "none", err) }

func refuse(out, errs io.Writer, id string, err error) int {
	note(errs, err.Error())
	fmt.Fprintf(out, "DMC_RESULT id=%s started=no state=refused exit=none code=%d\n", word(id), codeOf(err))
	if code := cannotStart(err); code != 0 {
		return int(code)
	}
	return notStarted
}

// codeOf is the code of dmc for an error before the work.
func codeOf(err error) int {
	var known interface{ ExitCode() int }
	if errors.As(err, &known) {
		return known.ExitCode()
	}
	return 2
}

// cannotStart gives 126 or 127 when err is about the command itself.
func cannotStart(err error) int64 {
	var u *Unable
	if errors.As(err, &u) {
		return int64(u.Code)
	}
	return 0
}

// finish prints the last line and gives the exit code.
func (r *runner) finish(o result) int {
	if r.o.Child == nil {
		return o.code
	}
	switch {
	case !o.started:
	case r.job != nil && r.job.OOM > 0:
		r.note(fmt.Sprintf("%s: %d times something in its containers was killed because the memory was used up; it had %s", r.id, r.job.OOM, mem(r.given().Mem)))
	case o.exit == 137 && !o.asked: // 128 and SIGKILL, also from docker run. An agent sees the reason later than this, or never
		r.note(fmt.Sprintf("%s: exit code 137 means that something killed the work, often for lack of memory. dmc job %s shows that when it was seen", r.id, r.id))
	}
	id, started, exit := cmp.Or(word(r.id), "none"), "no", "none"
	if o.started {
		started = "yes"
		if !o.none {
			exit = strconv.FormatInt(o.exit, 10)
		}
	}
	line := fmt.Sprintf("DMC_RESULT id=%s started=%s state=%s exit=%s code=%d", id, started, o.state, exit, o.code)
	if r.job != nil && r.job.Asked != (view.Amount{}) {
		line += " asked=" + cpus(r.job.Asked.CPU) + "/" + mem(r.job.Asked.Mem)
	}
	if r.job != nil && r.job.Peak != nil {
		line += " peak=" + view.Threads(r.job.Peak.CPU) + "/" + view.GiB(r.job.Peak.Mem) + "g"
	}
	if o.started {
		line = "\n" + line // nobody knows whether the work has ended its own last line
	}
	r.errs.flush() // where both go to one place, this line is the last one
	fmt.Fprintln(r.o.Out, line)
	switch {
	case o.leave != 0:
		return o.leave
	case o.started, o.exit != 0:
		return int(o.exit)
	}
	return notStarted
}

func (r *runner) given() view.Amount {
	if r.seat != nil {
		return r.seat.Given
	}
	return view.Amount{}
}

// endState gives the word for a job that has ended. other: when the controller does not say how.
func endState(a wire.Answer, other string) string {
	if a.Code == 76 {
		return lost
	}
	if a.Job == nil {
		return other
	}
	switch a.Job.Result {
	case view.ResultLost, view.ResultIdle, view.ResultDropped, view.ResultCancelled, view.ResultExpired:
		return a.Job.Result
	case view.ResultNeverStarted:
		return idle // of a seat that nobody used
	case view.ResultFinished, view.ResultFailed, view.ResultReleased:
		return released
	}
	if a.Job.Phase == view.PhaseClosing {
		return released
	}
	return other
}

// enqueued takes in the job of a submit and prints its ID at once: a caller that is cut off can then go on with it.
func (r *runner) enqueued(j *view.Job) {
	r.id, r.job = j.ID, j
	fmt.Fprintln(r.o.Out, "JOB="+word(r.id))
	for _, n := range j.Notices {
		r.note(n)
	}
}

// block prints the seat for a script.
func (r *runner) block() error {
	text := ""
	for _, v := range r.values() {
		text += v[0] + "=" + v[1] + "\n"
	}
	_, err := fmt.Fprintln(r.o.Out, text+"WHY="+view.Clean(r.seat.Why, longest))
	return err
}

// env is what the work gets to know.
func (r *runner) env() []string {
	var env []string
	for _, v := range r.values() {
		if v[0] != "NODE" { // a place in the tree of machines, only for people
			env = append(env, "DMC_"+v[0]+"="+v[1])
		}
	}
	return env
}

func (r *runner) values() [][2]string {
	s := r.seat
	return [][2]string{
		{"JOB", word(r.id)},
		{"RUNNER", word(s.Runner)},
		{"MACHINE", word(s.SSH)},
		{"NODE", word(s.Machine)},
		{"CPUS", cpus(s.Given.CPU)},
		{"MEM", mem(s.Given.Mem)},
		{"PREFIX", word(s.Project + "-" + r.id)},
		{"LABEL", "dmc.job=" + word(r.id)},
	}
}

// word is a name from the controller. It has no space, so that it cannot look like two fields of a line.
func word(name string) string {
	return strings.ReplaceAll(view.Clean(name, longest), " ", "_")
}

// cpus writes threads as docker takes them: 8, 1.5.
func cpus(milli int64) string { return strconv.FormatFloat(float64(milli)/1000, 'f', -1, 64) }

// mem writes bytes as docker takes them, without rounding: 6g, 1536m.
func mem(bytes int64) string {
	for _, u := range units {
		if bytes != 0 && bytes%u.size == 0 {
			return strconv.FormatInt(bytes/u.size, 10) + u.name
		}
	}
	return strconv.FormatInt(bytes, 10)
}

var units = []struct {
	name string
	size int64
}{{"g", 1 << 30}, {"m", 1 << 20}, {"k", 1 << 10}}

func note(w io.Writer, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	for line := range strings.Lines(strings.Trim(text, "\r\n")) { // the spaces at the beginning of a line are meant
		fmt.Fprintln(w, "dmc: "+view.Clean(strings.TrimRight(line, " \t\r\n"), longest))
	}
}

func (r *runner) note(text string) { note(r.errs, text) }

// once says something that every beat may bring again.
func (r *runner) once(text string) {
	if text != r.said {
		r.said = text
		r.note(text)
	}
}

// tell is for a trouble that passes: it is only worth a line for somebody who waits.
func (r *runner) tell(text string) {
	text = cmp.Or(text, "it gives no reason")
	if !r.quiet && text != r.trouble {
		r.note("the controller cannot do it now: " + text + ". Trying again")
	}
	r.trouble = text
}

// show says where the job stands, when the place or a reason is another one than before.
func (r *runner) show(length int) {
	if r.job == nil || r.quiet {
		return
	}
	j := inZone(*r.job, r.o.Link.State().Welcome.Offset)
	say := func(narrow bool) string {
		if j.Phase != view.PhaseQueued && j.Phase != view.PhaseParked {
			return r.id + " has a seat on " + cmp.Or(j.Runner, "a runner") + ". The controller looks at what runs there first"
		}
		place := fmt.Sprintf("%s waits, place %d of %d in the queue", r.id, j.Position, max(length, j.Position))
		return strings.Join(append([]string{place}, view.StartsAt(j, time.Now(), narrow)...), ". ")
	}
	if key := say(true); key != r.key {
		r.key, r.line, r.shown = key, say(false), time.Now()
		r.note(r.line)
	}
}

// inZone moves the times of a job that are told to the zone of the controller, as every other text has them. Without an offset they
// stay in UTC, which is then named: an older controller does not send one.
func inZone(j view.Job, offset int) view.Job {
	if offset == 0 {
		return j
	}
	at := time.FixedZone("", offset)
	j.Expires, j.Choices = j.Expires.In(at), slices.Clone(j.Choices)
	for i := range j.Choices {
		c := &j.Choices[i]
		c.Blocks = slices.Clone(c.Blocks)
		for k := range c.Blocks {
			c.Blocks[k].Ends = c.Blocks[k].Ends.In(at)
		}
	}
	return j
}

// watch is for the person who waits: a controller that is away, and a line now and then.
func (r *runner) watch() {
	if r.quiet {
		return
	}
	switch s := r.o.Link.State(); {
	case !s.Up && !r.away:
		r.away = true
		r.note(noController(s) + ". Trying again")
	case s.Up && r.away:
		r.away = false
		r.note("the controller answers again")
	case s.Up && r.line != "" && time.Since(r.shown) >= repeatTime:
		r.shown = time.Now()
		r.note(r.line)
	}
}

func noController(s link.State) string {
	text := "the controller does not answer"
	if s.Exit == 127 {
		text = "dmc was not found on the machine of the controller: tell the owner"
	}
	if s.Err != nil {
		text += " (" + strings.TrimSpace(s.Err.Error()) + ")"
	}
	return text
}
