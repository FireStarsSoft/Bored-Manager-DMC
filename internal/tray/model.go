package tray

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// Options are what the program gives to its icon.
type Options struct {
	Files host.Files
	Self  []string // how dmc-agent is started
	Typed string   // what somebody types here for it; empty: its name
	// Page opens the page that connects this computer. nil: there is none, and the menu says what to type.
	Page func() error
	// JobTimes are those of agent.toml, see [Question].
	JobTimes func() (suspend, end time.Duration, err error)
	Say      func(text string)
}

// hands are what the icon does outside of itself. A test has its own: it must not open anything on the screen of somebody.
type hands struct {
	agent     func(words ...string) error // runs dmc-agent; the error is what it has said
	signIn    func() *bool                // see Seen
	setSignIn func(on bool) error
	offers    func(s *Seen) // finds out what can be opened. On Windows that looks into many folders
	open      func(Action) error
}

// looks is how often status.json is read.
const looks = 2 * time.Second

// commandTime is how long a command of the menu may take. They all only change a file or ask the system.
const commandTime = 20 * time.Second

// keepFailed is how long the menu shows what went wrong.
const keepFailed = 10 * time.Minute

// model is what the icon knows. The goroutine that reads and the one that shows both use it.
type model struct {
	o     Options
	hands hands

	mu     sync.Mutex // guards what follows
	seen   Seen
	failed time.Time // when Seen.Failed was new
	noPage time.Time // when the page could not be opened; zero: it could
	asked  time.Time // for the sign-in and what can be opened
}

func newModel(o Options, h hands) *model {
	m := &model{o: o, hands: h}
	m.seen.Self = o.Typed
	m.seen.Page = o.Page != nil
	return m
}

// look reads the status anew.
func (m *model) look() {
	m.mu.Lock()
	s := m.seen
	m.mu.Unlock()
	s.look(m.o.Files)
	m.mu.Lock()
	defer m.mu.Unlock()
	s.SignIn, s.Failed, s.Log, s.Overview = m.seen.SignIn, m.seen.Failed, m.seen.Log, m.seen.Overview // they may have changed meanwhile
	if time.Since(m.failed) > keepFailed {
		s.Failed = ""
	}
	s.PageGone = !m.noPage.IsZero() && time.Since(m.noPage) <= keepFailed
	m.seen = s
}

// ask finds out whether the icon comes at sign-in and what can be opened, but not more often than each so many seconds: on Windows the first
// starts a program, and the second takes longer than all the rest of a look.
func (m *model) ask(each time.Duration) {
	m.mu.Lock()
	due := m.asked.IsZero() || time.Since(m.asked) >= each
	if due {
		m.asked = time.Now()
	}
	m.mu.Unlock()
	if !due {
		return
	}
	var s Seen
	m.hands.offers(&s)
	m.mu.Lock()
	m.seen.Log, m.seen.Overview = s.Log, s.Overview
	m.mu.Unlock()
	on := m.hands.signIn()
	m.mu.Lock()
	m.seen.SignIn = on
	m.mu.Unlock()
}

func (m *model) now() Seen {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seen
}

// do is what a line is for, but not Quit. It may take some seconds. version is that of the line, for Update: the door may have another program by
// now, and a click is a yes only to what the menu has shown.
func (m *model) do(a Action, version ...string) {
	var err error
	switch a {
	case PauseHour:
		err = m.hands.agent("pause", "1h")
	case PauseDay:
		err = m.hands.agent("pause", "8h")
	case PauseOpen:
		err = m.hands.agent("pause", "until-resumed")
	case Resume:
		err = m.hands.agent("resume")
	case Update:
		err = m.hands.agent(append([]string{"update"}, version...)...)
	case Overview, Log:
		err = m.hands.open(a)
	case Page:
		if m.o.Page != nil {
			err = m.o.Page()
			m.mu.Lock()
			if m.noPage = (time.Time{}); err != nil {
				m.noPage = time.Now()
			}
			m.mu.Unlock()
		}
	case SignIn:
		if on := m.now().SignIn; on != nil {
			err = m.hands.setSignIn(!*on)
			m.ask(0)
		}
	default:
		return
	}
	text := ""
	if err != nil {
		text = "That did not work: " + view.Clean(err.Error(), 200)
		m.o.Say(text)
	}
	m.mu.Lock()
	m.seen.Failed, m.failed = text, time.Now()
	m.mu.Unlock()
	m.look()
}

// command runs a program to its end. What it has said is the error, when it fails. It goes on when this process ends meanwhile.
func command(program string, words ...string) (string, error) {
	ctx, stop := context.WithTimeout(context.Background(), commandTime)
	defer stop()
	c := exec.CommandContext(ctx, program, words...)
	apart(c)
	var out, errs bytes.Buffer
	c.Stdout, c.Stderr, c.WaitDelay = &out, &errs, time.Second
	err := c.Run()
	if ctx.Err() != nil {
		return out.String(), errors.New(program + " does not answer")
	}
	if said := strings.TrimSpace(errs.String()); err != nil && said != "" {
		err = errors.New(strings.TrimPrefix(said, "dmc-agent: "))
	}
	return out.String(), err
}

// agent gives a function that runs dmc-agent. Some of its commands say on stdout why they have not done it, and then it is the last line.
func agent(self []string) func(words ...string) error {
	return func(words ...string) error {
		if len(self) == 0 {
			return errors.New("cannot tell where dmc-agent is")
		}
		out, err := command(self[0], append(self[1:len(self):len(self)], words...)...)
		var silent *exec.ExitError // it has said nothing on stderr, see command
		if out = strings.TrimSpace(out); errors.As(err, &silent) && out != "" {
			err = errors.New(strings.TrimSpace(out[strings.LastIndex(out, "\n")+1:]))
		}
		return err
	}
}
