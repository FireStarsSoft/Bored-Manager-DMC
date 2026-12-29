package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/hold"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/program"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// trialWork is the work of a test in its seat, in the place of a command: a run.Child.
type trialWork struct {
	t     *trial
	ctx   context.Context
	begin time.Time // of the waiting for the seat
	end   chan int64
}

func (w *trialWork) Start(env []string) error {
	t := w.t
	t.did("seat", w.begin, verdict{})
	t.Job = value(env, "DMC_JOB")
	t.q.say("%s: %s has a seat. If this dmc is killed, dmc release %s gives it back", t.r.Name, t.Job, t.Job)
	go func() { w.end <- t.part.work(t, w.ctx, env) }()
	return nil
}

// Pass does nothing: whoever sends a signal has ended the ctx before.
func (w *trialWork) Pass(os.Signal) {}

func (w *trialWork) Wait() int64 { return <-w.end }

func value(env []string, name string) string {
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, name+"="); ok {
			return v
		}
	}
	return ""
}

// work does the steps in the seat and returns the exit code of the job, by which dmc history shows how it went.
func (t *trial) work(ctx context.Context, env []string) int64 {
	step := func(name string, f func() verdict) string {
		since := time.Now()
		v := f()
		t.did(name, since, v)
		return v.result
	}
	result := ""
	if value(env, "DMC_MACHINE") != "local" {
		result = step("way", func() verdict { return t.way(ctx) })
	}
	if result == "" {
		result = step("command", func() verdict { return t.command(ctx, env) })
	}
	switch result {
	case "":
		return codeOK
	case testSkipped:
		return codeFull
	}
	return 1
}

// quickHands are how a test reaches a computer. Tests put others in their place.
type quickHands struct {
	// signIn is that of a job, with nobody to ask. Unlike probes.silent it takes an ssh that was ended for one that has failed.
	signIn func(ctx context.Context, alias string) error
	here   func(ctx context.Context, e errand) (outcome, error)
	there  func(ctx context.Context, e errand, t *trial) (outcome, error) // on the ways of dmc run --there
	over   func(ctx context.Context, e errand, alias string) (outcome, error)
}

var hand = quickHands{signInWithin, runHere, runThere, runOver}

// Tests may run in WSL themselves.
var inWSL = read.InWSL

// errand is a command of a test.
type errand struct {
	args []string
	line string // the same for a shell over ssh, with the values of env in it
	env  []string
	in   []byte
	step string // of hold.Name, for one that is not the first in its seat

	// These are for the parts of dmc test --full. All but open only runThere knows.
	open bool      // stdin has no end while the command runs, and then in is not used: it ends with this dmc
	from io.Reader // in place of in
	to   io.Writer // gets stdout in place of the outcome
	cut  int       // after so many lines of stdout its connection is cut, once
	stop string    // when this has come on stdout, the command is asked to end
}

// outcome is what came of a command.
type outcome struct {
	out, errs []byte
	exit      int64
	lines     int           // so many connections it took
	took      time.Duration // from the wish to end until the end; 0: nobody had it
}

// whyStopped stands where a person has stopped the test: that is no fault of the machine.
const whyStopped = "stopped"

func isStopped(ctx context.Context) bool { return errors.Is(ctx.Err(), context.Canceled) }

// cut is the verdict for a step that was cut off. more is what to say when its time was over: its own, or that of the whole test.
func (t *trial) cut(ctx context.Context, own time.Duration, more string) verdict {
	switch {
	case isStopped(ctx):
		return verdict{testSkipped, whyStopped, ""}
	case ctx.Err() != nil:
		return verdict{testFailed, "not over when the " + inSeconds(t.part.all) + " for the whole test were", more}
	}
	return verdict{testFailed, "not over within " + inSeconds(own), more}
}

func (t *trial) way(ctx context.Context) verdict {
	own, stop := context.WithTimeout(ctx, quickTimes.way)
	defer stop()
	err := hand.signIn(own, t.r.SSH)
	switch {
	case err == nil:
		return verdict{}
	case own.Err() != nil:
		return t.cut(ctx, quickTimes.way, "ssh "+t.r.SSH+" has not signed in. Try it by hand")
	}
	return verdict{testFailed, err.Error(), "The sign-in of ssh " + t.r.SSH + " has to work without a question, as for every job"}
}

func signInWithin(ctx context.Context, alias string) error {
	cmd, err := silently(ctx, alias)
	if err != nil {
		return err
	}
	var errs spoken
	cmd.Stderr, cmd.WaitDelay, cmd.SysProcAttr = &errs, time.Second, link.Apart()
	err = cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e := (*exec.ExitError)(nil); errors.As(err, &e) && e.ExitCode() >= 0 && e.ExitCode() != 255 || errors.Is(err, exec.ErrWaitDelay) {
		return nil // it was in: what whoami says is not the question
	}
	return errors.New(cmp.Or(reason(errs.String()), err.Error()))
}

// quickExit is a code that no shell and no ssh gives by itself.
const quickExit = 7

// quickBytes is how much goes there and comes back.
const quickBytes = 256 << 10

func (t *trial) command(ctx context.Context, env []string) verdict {
	within := t.within()
	own, stop := context.WithTimeout(ctx, within)
	defer stop()
	s, v := t.spot(env)
	if v.result != "" {
		return v
	}
	if v := s.find(ctx, own, within); v.result != "" {
		return v
	}
	id := t.Job
	want := []string{"DMC_JOB=" + id, "DMC_RUNNER=" + t.r.Name, "DMC_CPUS=0.5", "DMC_MEM=128m", "DMC_PREFIX=" + testProject + "-" + id, "DMC_LABEL=dmc.job=" + id, "DMC_MACHINE=" + value(s.env, "DMC_MACHINE")}
	mark, in := newMark(), quickText()
	got, err := s.do(own, order(mark, t.m.Kind, s.distro, s.env, in))
	if err != nil {
		return t.broken(ctx, own, within, err)
	}
	if v := judge(mark, want, s.held, in, got); v.result != "" {
		v.more = strings.TrimSpace(v.more + " See dmc job " + id)
		return v
	}
	return verdict{}
}

// within is how long the first command in a seat may take. A faster way that hangs is given up after greetWithin, and then the command still has
// its own time. Not when more of them hang than that: the end of the whole test stays where it is, and what it says then names them.
func (t *trial) within() time.Duration {
	return quickTimes.command + time.Duration(t.faster())*greetWithin
}

// faster counts the ways that a job to this computer tries before the usual one, see outward.
func (t *trial) faster() (n int) {
	c := t.q.conf
	if !t.far || withoutAgent(t.outer) || len(c.Command.Connect) > 0 || c.Command.Controller == "" || c.Command.Controller == "local" {
		return 0
	}
	if c.JobSSH != "" {
		n++
	}
	if t.outer.Direct {
		n++
	}
	return n
}

func newMark() string { return "dmc-test-" + strings.ToLower(rand.Text()[:12]) }

// broken is the verdict for a command of which there is no outcome.
func (t *trial) broken(ctx, own context.Context, within time.Duration, err error) verdict {
	v := verdict{testFailed, lastLine(err.Error()), "See dmc job " + t.Job}
	if own.Err() != nil {
		v = t.cut(ctx, within, "It was ended. See dmc job "+t.Job)
	}
	if e := (*staysError)(nil); errors.As(err, &e) {
		v.more = "It may still run there: dmc stop " + t.Job
	}
	return v
}

// spot is where the commands of a seat go.
type spot struct {
	t      *trial
	do     func(context.Context, errand) (outcome, error)
	env    []string // of the command
	held   bool     // dmc-agent over there starts it
	distro string   // of WSL; empty: no wsl.exe is needed
}

func (t *trial) spot(env []string) (s *spot, v verdict) {
	s = &spot{t: t, env: env}
	switch far := value(env, "DMC_MACHINE") != "local"; {
	case far && !withoutAgent(t.outer):
		s.held, s.env = true, nil
		s.do = func(ctx context.Context, e errand) (outcome, error) { return hand.there(ctx, e, t) }
		for _, name := range quickNames[:6] {
			s.env = append(s.env, name+"="+value(env, name))
		}
		s.env = append(s.env, "DMC_MACHINE=local") // it is there already
	case far && t.m.Kind == view.KindWSL:
		return nil, verdict{testSkipped, "a command gets into WSL there only with dmc-agent on " + t.outer.Name, ""}
	case far:
		s.do = func(ctx context.Context, e errand) (outcome, error) { return hand.over(ctx, e, t.r.SSH) }
	default:
		s.do = func(ctx context.Context, e errand) (outcome, error) { return hand.here(ctx, e) }
	}
	return s, verdict{}
}

// find looks for a distribution that runs, on a machine that is WSL. own is what within is left of ctx.
func (s *spot) find(ctx, own context.Context, within time.Duration) verdict {
	t := s.t
	if t.m.Kind != view.KindWSL || inWSL() && !t.far {
		return verdict{}
	}
	got, err := s.do(own, errand{args: []string{"wsl.exe", "-l", "--running", "--quiet"}, env: append(s.env[:len(s.env):len(s.env)], "WSL_UTF8=1"), step: "slist"})
	if err != nil {
		v := t.broken(ctx, own, within, err)
		if own.Err() != nil && !isStopped(ctx) {
			v.why = "wsl.exe -l --running was " + v.why
		}
		return v
	}
	if s.distro = running(got.out); s.distro == "" {
		if said := view.Clean(strings.Join(strings.Fields(noZeros(got.out)+" "+noZeros(got.errs)), " "), 300); strings.Contains(said, "Wsl/") { // the code of an error, in every language
			return verdict{testFailed, "wsl.exe says: " + said, "See dmc job " + t.Job}
		}
		return verdict{testSkipped, "no distribution runs", "Only one that runs already is used, and not those of Docker Desktop. A job there would start one"}
	}
	return verdict{}
}

var distroWord = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// running takes a distribution from what wsl.exe lists. Those of Docker Desktop are not for jobs. In place of the names there can be a sentence,
// in the language of the user, and an old wsl.exe writes two bytes for each letter.
func running(list []byte) string {
	for line := range strings.Lines(noZeros(list)) {
		if line = strings.TrimSpace(line); distroWord.MatchString(line) && !strings.HasPrefix(line, "docker-desktop") {
			return line
		}
	}
	return ""
}

func noZeros(text []byte) string { return string(bytes.ReplaceAll(text, []byte{0}, nil)) }

// quickText is lines of letters: every shell and every console leaves them as they are.
func quickText() []byte {
	b := make([]byte, 0, quickBytes)
	for len(b) < quickBytes {
		b = append(b, (rand.Text() + rand.Text() + rand.Text())[:63]...)
		b = append(b, '\n')
	}
	return b
}

// quickNames are what the test command says of its environment, in this order. The last two are only set by dmc run --there.
var quickNames = []string{"DMC_JOB", "DMC_RUNNER", "DMC_CPUS", "DMC_MEM", "DMC_PREFIX", "DMC_LABEL", "DMC_MACHINE", "DMC_DIR", "DMC_DRIVE"}

// order is the test command: it says its environment on stdout, one line on stderr, gives its stdin back and ends with a code of its own. It ends
// by itself after a minute, because nobody ends it when this dmc is killed.
func order(mark, kind, distro string, env []string, in []byte) errand {
	if kind == view.KindWindows {
		var b strings.Builder
		fmt.Fprintf(&b, "[Console]::Out.Write(\"%s`n", mark)
		for _, n := range quickNames {
			fmt.Fprintf(&b, "%s=$env:%s`n", n, n)
		}
		fmt.Fprintf(&b, "\"); [Console]::Out.Flush(); [Console]::Error.Write(\"%s-stderr`n\"); $o = [Console]::OpenStandardOutput(); ", mark)
		fmt.Fprintf(&b, "if (-not [Console]::OpenStandardInput().CopyToAsync($o).Wait(60000)) { exit 9 }; $o.Flush(); exit %d", quickExit)
		return inShell(kind, distro, env, b.String(), in)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "echo %s; ", mark)
	for _, n := range quickNames {
		fmt.Fprintf(&b, `echo "%s=$%s"; `, n, n)
	}
	fmt.Fprintf(&b, "echo %s-stderr >&2; if command -v timeout >/dev/null; then timeout 60 cat; else cat; fi; exit %d", mark, quickExit)
	return inShell(kind, distro, env, b.String(), in)
}

// inShell is a script for the shell of a machine: PowerShell, or sh.
func inShell(kind, distro string, env []string, script string, in []byte) errand {
	e := errand{env: env, in: in}
	if kind == view.KindWindows {
		set := ""
		for _, v := range env {
			name, value, _ := strings.Cut(v, "=")
			set += "$env:" + name + " = '" + strings.ReplaceAll(value, "'", "''") + "'; "
		}
		shell := []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-InputFormat", "None"} // None: it leaves stdin to the script
		e.args = append(shell[:len(shell):len(shell)], "-Command", script)
		e.line = strings.Join(append(shell, "-EncodedCommand", encoded(set+script)), " ")
		return e
	}
	e.args = []string{"sh", "-c", script}
	words := []string{"env"}
	for _, v := range env {
		words = append(words, inQuotes(v))
	}
	e.line = strings.Join(append(words, "sh", "-c", inQuotes(script)), " ")
	if distro != "" {
		e.args = append([]string{"wsl.exe", "-d", distro, "--exec"}, e.args...)
	}
	return e
}

func inQuotes(word string) string { return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'" }

// encoded is the form in which PowerShell takes a script through any shell.
func encoded(script string) string {
	var b []byte
	for _, u := range utf16.Encode([]rune(script)) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// judge compares what the test command has said with what it had to say. held: dmc-agent has started it, and has given it a folder.
func judge(mark string, want []string, held bool, in []byte, got outcome) verdict {
	bad := func(why, more string) verdict { return verdict{testFailed, why, more} }
	words := ""
	if last := lastLine(string(got.errs)); last != "" && !strings.Contains(last, mark) {
		words = "It has said: " + strings.TrimRight(last, ".") + "."
	}
	if got.exit != quickExit {
		return bad(fmt.Sprintf("exit code %d, not %d", got.exit, quickExit), words)
	}
	_, text, ok := bytes.Cut(got.out, []byte(mark+"\n")) // before it a shell over there may greet
	if !ok {
		return bad("nothing of it came on stdout", words)
	}
	if bytes.Contains(got.out, []byte(mark+"-stderr")) {
		return bad("its stderr came on stdout", "")
	}
	has := map[string]string{}
	for range quickNames {
		var line []byte
		line, text, _ = bytes.Cut(text, []byte("\n"))
		name, value, _ := strings.Cut(string(line), "=")
		has[name] = value
	}
	for _, w := range want {
		name, value, _ := strings.Cut(w, "=")
		if has[name] == "" {
			return bad(name+" is not there", "It has to be "+value+".")
		}
		if has[name] != value {
			return bad(name+" is wrong", fmt.Sprintf("It is %q, and has to be %q.", has[name], value))
		}
	}
	for _, name := range []string{"DMC_DIR", "DMC_DRIVE"} {
		if held && has[name] == "" {
			return bad(name+" is not there", "")
		}
	}
	switch {
	case len(text) != len(in):
		return bad(fmt.Sprintf("%d of %d bytes came back", len(text), len(in)), words)
	case !bytes.Equal(text, in):
		return bad("its data came back changed", "")
	case !bytes.Contains(got.errs, []byte(mark+"-stderr")):
		return bad("its stderr did not come", words)
	}
	return verdict{}
}

// ---- the three ways ----

// finish runs a program until its end or that of ctx.
func finish(ctx context.Context, cmd *exec.Cmd, e errand) (outcome, error) {
	var out, errs spoken
	cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.WaitDelay = bytes.NewReader(e.in), &out, &errs, 2*time.Second
	if e.open {
		theirs, ours, err := os.Pipe() // the system closes ours when this dmc is killed
		if err != nil {
			return outcome{}, err
		}
		defer ours.Close()
		defer theirs.Close()
		cmd.Stdin = theirs
	}
	if err := cmd.Start(); err != nil {
		return outcome{}, err
	}
	defer context.AfterFunc(ctx, func() { cmd.Process.Kill() })()
	cmd.Wait() // how it ended is in ProcessState; an error of the copying shows in what came back
	if ctx.Err() != nil {
		return outcome{}, ctx.Err()
	}
	return outcome{out: []byte(out.String()), errs: []byte(errs.String()), exit: program.ExitCode(cmd.ProcessState)}, nil
}

// runHere starts it as dmc run does, but away from the terminal: a Ctrl-C is for this dmc, which then ends it.
func runHere(ctx context.Context, e errand) (outcome, error) {
	cmd, err := program.Command(e.args)
	if err != nil {
		return outcome{}, err
	}
	cmd.Env = append(os.Environ(), program.Shared(e.env)...)
	setApart(cmd)
	return finish(ctx, cmd, e)
}

// runOver sends it to a shell over there, as a script of a job does. What dmc sets here does not get there by itself, so the line has the values.
func runOver(ctx context.Context, e errand, alias string) (outcome, error) {
	ssh, err := link.SSH()
	if err != nil {
		return outcome{}, err
	}
	cmd := exec.Command(ssh, append(link.Options(), "--", alias, e.line)...)
	cmd.SysProcAttr = link.Apart()
	got, err := finish(ctx, cmd, e)
	if err == nil && got.exit == 255 {
		err = errors.New(cmp.Or(reason(string(got.errs)), "ssh has ended with code 255"))
	}
	return got, err
}

// staysError is for a command that may go on over there.
type staysError struct{ error }

// A command over there gets the wish to end twice: the second one ends it by force. After endLeave more nobody waits for that. Tests have less.
var endAgain, endLeave = 3 * time.Second, 8 * time.Second

// jobWays are the ways of dmc run --there. Tests put others in their place.
var jobWays = func(c *conf.Client, s streams) onto { return (&desk{conf: c}).onward(s, true) }

// dial connects as a job does. What was found out about a way counts for the whole test: one that has failed is not tried again.
func (t *trial) dial() link.Dialer {
	if t.there == nil {
		t.there = jobWays(t.q.conf, streams{errs: &t.said})
	}
	return t.there(t.r.SSH, t.outer)
}

// noted keeps what streams.say writes to it, as sentences. Several goroutines use it.
type noted struct {
	mu   sync.Mutex
	text string
}

func (n *noted) Write(b []byte) (int, error) {
	one := strings.Join(strings.Fields(strings.TrimPrefix(string(b), "dmc: ")), " ")
	n.mu.Lock()
	defer n.mu.Unlock()
	if one != "" {
		n.text = sentences(n.text, strings.ToUpper(one[:1])+one[1:])
	}
	return len(b), nil
}

// take gives what has come since the last time.
func (n *noted) take() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	text := n.text
	n.text = ""
	return text
}

// sentences puts one text behind another. Each may be empty.
func sentences(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return strings.TrimRight(a, ".") + ". " + b
}

// runThere has it done by dmc-agent over there, under the name that dmc run --there would give it.
func runThere(ctx context.Context, e errand, t *trial) (outcome, error) {
	var out, errs spoken
	var mu sync.Mutex
	note := ""
	over := make(chan struct{})
	var in io.Reader = bytes.NewReader(e.in)
	switch {
	case e.open:
		in = endless(over)
	case e.from != nil:
		in = e.from
	}
	var to io.Writer = &out
	if e.to != nil {
		to = e.to
	}
	w := &wiretap{to: to, cut: e.cut, word: e.stop, stop: make(chan struct{})}
	call := hold.Start(hold.Asked{
		Request: hold.Request{Name: hold.Name{Project: testProject, Job: t.Job, Step: e.step}, Key: rand.Text(), Machine: t.m.Name, Args: e.args, Env: e.env,
			CPU: t.part.size.CPU, Mem: t.part.size.Mem, Spare: t.outer.MinDisk},
		Dial: w.dial(t.dial()), Said: link.Said, Times: hold.DefaultTimes(), In: in, Out: w, Err: &errs,
		Note: func(text string) {
			mu.Lock()
			defer mu.Unlock()
			note = text
		},
	})
	var asked time.Time
	told := make(chan struct{})
	go func() {
		defer close(told)
		select {
		case <-over:
		case <-w.stop:
			asked = time.Now()
			call.Stop()
		}
	}()
	go func() {
		select {
		case <-over:
			return
		case <-ctx.Done():
		}
		for i, pause := range []time.Duration{endAgain, endLeave} {
			call.Stop()
			select {
			case <-over:
				return
			case <-time.After(pause):
			}
			if i == 1 {
				call.Leave()
			}
		}
	}()
	end := call.Wait()
	ended := time.Now()
	close(over)
	<-told
	mu.Lock()
	defer mu.Unlock()
	switch {
	case end.What == hold.Left:
		return outcome{}, &staysError{errors.New(cmp.Or(end.Why, "the connection was given up"))}
	case ctx.Err() != nil:
		if w.lines() == 0 && t.faster() > 0 && !isStopped(ctx) {
			fmt.Fprint(&t.said, "until then no way there had answered. When a faster one hangs, a job tries the next one after "+inSeconds(greetWithin))
		}
		return outcome{}, ctx.Err()
	case end.What == hold.Ended && end.Unable == 0:
		got := outcome{out: []byte(out.String()), errs: []byte(errs.String()), exit: end.Exit, lines: w.lines()}
		if !asked.IsZero() {
			got.took = max(ended.Sub(asked), time.Nanosecond)
		}
		return got, nil
	}
	return outcome{}, errors.New(cmp.Or(end.Why, note, "no answer has come"))
}

// endless is a stdin on which nothing comes until its command is over.
type endless <-chan struct{}

func (e endless) Read([]byte) (int, error) {
	<-e
	return 0, io.EOF
}

// wiretap is between the connections to a command over there and its stdout: it sees how far that has come, and does there what a test wants.
type wiretap struct {
	to   io.Writer
	cut  int           // see errand
	word string        // likewise
	stop chan struct{} // closed when word has come

	mu   sync.Mutex
	many int       // connections
	now  io.Closer // the last one
	seen int       // lines
	tail string    // the end of what has come, for a word that comes in two parts
	done bool      // it has done what it is for
}

func (w *wiretap) dial(d link.Dialer) link.Dialer {
	return func(ctx context.Context) (io.ReadWriteCloser, error) {
		c, err := d(ctx)
		if err != nil {
			return nil, err
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		w.many, w.now = w.many+1, c
		return c, nil
	}
}

func (w *wiretap) lines() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.many
}

func (w *wiretap) Write(b []byte) (int, error) {
	w.mu.Lock()
	w.seen += bytes.Count(b, []byte("\n"))
	switch {
	case w.done:
	case w.cut > 0 && w.seen >= w.cut:
		w.done = true
		go w.now.Close() // it waits for the end of ssh
	case w.word != "":
		if w.tail += string(b); strings.Contains(w.tail, w.word) {
			w.done = true
			close(w.stop)
		}
		w.tail = w.tail[max(0, len(w.tail)-len(w.word)):]
	}
	w.mu.Unlock()
	return w.to.Write(b)
}
