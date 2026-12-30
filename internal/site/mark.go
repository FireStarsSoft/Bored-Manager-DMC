package site

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// note is what a mark says beside being there, see conf.MarkName. A machine without a mark is settled: nobody has a key of it at the door, or the
// one who has is accepted, and no join code of it is good. That holds as long as only this package makes and removes marks, and all else here rests on
// it, also for a machine that takes no jobs: somebody can write a runner for it at any time. So
//
//   - a mark comes before a join code. Whoever has the line can use it for another computer, also after the dmc agent add that has printed it is over.
//   - a mark goes only when nobody has joined since it was made, or when the one who has is accepted: the test has passed for that computer, or, where
//     nothing can be tested, a person was told of it and takes it. Or when the door has forgotten the key and the code.
//   - a mark that is written anew keeps who was there before.
//
// With a mark and a runner the machine is closed. To open it needs more than an accepted computer: when a runner has an ssh, the test, or that it was
// well before with the same runners; else that somebody has said that its jobs are only typed there, and that its agent has connected.
//
// A pause is not a part of that. It belongs to the owner alone: he sets and ends it whenever he likes, and nothing here follows from it.
type note struct {
	Since time.Time `json:"since,omitzero"` // when the computer had joined that was accepted last; zero: none was, or nobody knows
	Line  time.Time `json:"line,omitzero"`  // when the newest join code was made: a join belongs to that one, and not to another dmc agent add that still waits
	Jobs  bool      `json:"jobs,omitempty"` // the files or the controller had a runner for it, or the controller did not say: there can be jobs on it
	// Ways are those of [Ways] when the machine was open by right: it took jobs, and had no mark before. They are what the controller had then, and
	// not what the files said: in a way that only those have it was never open.
	Ways []string `json:"ways,omitempty"`
}

// joined says when a computer has joined; zero: none has.
func joined(d *door.Machine) time.Time {
	if d == nil {
		return time.Time{}
	}
	return d.Since
}

// unused tells whether the mark only stands for a line that nobody has used: then the machine is the one that was well. ways are those of now: with
// others it would be open for jobs in a way that it never was.
func (n *note) unused(since time.Time, ways []string) bool {
	return n != nil && len(n.Ways) > 0 && n.Since.Equal(since) && slices.Equal(n.Ways, ways)
}

// came tells whether the computer that joined then has done so after the mark was made. A mark that does not say who was there before counts as that too.
func (n *note) came(since time.Time) bool {
	return n != nil && !since.IsZero() && !since.Equal(n.Since)
}

// Quoted is a name that another computer has given itself, fit for a sentence: nobody shall take a part of it for words of dmc.
func Quoted(text string) string {
	return `"` + strings.ReplaceAll(view.Clean(text, 40), `"`, "'") + `"`
}

// Account goes on after "joined": what the computer has said of itself.
func Account(d *door.Machine) string {
	if d.User == "" {
		return "and does not name its account"
	}
	return "and calls its account " + Quoted(d.User)
}

// newcomer refuses to open a machine as which this computer has joined, because nobody has said that it is the right one. more can add to that.
func newcomer(name string, d *door.Machine, more string) error {
	return &unsure{fmt.Errorf("%s is not tested, so it stays closed. A computer joined as %[1]s on %s by the clock of the controller, %s. Nobody has said yet that it is the right one.%s Type dmc agent add %[1]s again",
		name, d.Since.Local().Format("2006-01-02 at 15:04"), Account(d), more)}
}

// marked returns nil when there is no mark. One that cannot be read is there, and says nothing.
func (s *Site) marked(machine string) *note {
	// Its name alone closes the machine at the controller, so that is what counts here too: it can be a link to nothing.
	if _, err := os.Lstat(s.path(conf.MarkName(machine))); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	n := &note{}
	b, err := s.read(conf.MarkName(machine))
	if err != nil || json.Unmarshal(b, n) != nil {
		return &note{}
	}
	return n
}

// canMark: somebody may have given a machine a name that dmc agent add would not take. One that takes no jobs can be removed all the same.
func canMark(machine string) bool {
	return filepath.IsLocal(conf.MarkName(machine)) && !strings.ContainsAny(machine, `/\`)
}

func (s *Site) mark(machine string, n note) error {
	if !canMark(machine) {
		return fmt.Errorf("%q cannot be a part of the name of a file", machine)
	}
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return s.write(conf.MarkName(machine), append(b, '\n'))
}

func (s *Site) unmark(machine string) error {
	if !canMark(machine) {
		return nil // it can have none
	}
	err := os.Remove(s.path(conf.MarkName(machine)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// close gives a machine its mark, also one that is only measured: somebody can write a runner for it at any time. A mark that is there stays as
// it is. made tells whether it is new: then no line for the machine can be good, because each comes with a mark. a is what the controller says
// now; nil: nobody knows.
func (s *Site) close(ctx context.Context, m *conf.Machines, a *view.Answer, name string) (made bool, err error) {
	var n note
	if n.Jobs = a == nil || m.Sched.TakesJobs(name) || len(Ways(a, name)) > 0; s.marked(name) != nil || !canMark(name) && !n.Jobs {
		return false, nil
	}
	d, err := s.who(ctx, name)
	if err != nil {
		return false, err
	}
	n.Since = joined(d)
	if a != nil {
		n.Ways = Ways(a, name)
	}
	if err := s.mark(name, n); err != nil {
		s.unmark(name) // it can stand there all the same
		return false, fmt.Errorf("%s cannot be closed: %w", name, err)
	}
	return true, nil
}

// closed waits until the controller itself says that it has read the mark, which it does with its next tick. One that is older than the marks
// never says it. When the controller has no runner for the machine, it says nothing about the mark, and no job goes there.
func (s *Site) closed(ctx context.Context, name string) error {
	ctx, stop := context.WithTimeout(ctx, s.Back)
	defer stop()
	var said error
	for {
		a, err := s.Service.Look(ctx)
		if err == nil {
			m := machine(a, name)
			switch {
			case m == nil:
				err = errOther
			case !m.Untested && len(Ways(a, name)) > 0:
				err = errOlder
			default:
				return nil
			}
		} else {
			err = reason(ctx, said, err)
		}
		said = err
		select {
		case <-ctx.Done():
			return fmt.Errorf("the controller did not close %s within %s: %w", name, s.Back, err)
		case <-time.After(lookEvery):
		}
	}
}

// invite makes a join code. First the machine is closed, then the controller has said so, and only then there is a code. The one before ends before
// this looks who is there: whoever joins after that look has used the new one.
func (s *Site) invite(ctx context.Context, name, kind string, a *Answer) (err error) {
	// The file before everything else: a new code ends the one before.
	if a.Address, a.Hash, err = s.file(kind); err != nil {
		return err
	}
	m, v, err := s.agree(ctx, name)
	if err != nil {
		return err
	}
	if !canMark(name) {
		return fmt.Errorf("%q cannot be a part of the name of a file, so dmc cannot close it while it has a line. Give it another name in %s, then type dmc agent add with that name: it says when to restart the controller", name, file(m.Homes, name))
	}
	made, err := s.close(ctx, m, v, name)
	if err != nil {
		return err
	}
	if err = s.closed(ctx, name); err == nil {
		_, err = s.door(ctx, door.Ask{Want: door.AskEnd, Machine: name})
	}
	if err == nil {
		a.Door, err = s.who(ctx, name)
	}
	if err == nil {
		n := cmp.Or(s.marked(name), &note{})
		n.Line = time.Now().UTC().Round(0)
		a.Line, err = n.Line, s.mark(name, *n)
	}
	if err == nil {
		a.Code, a.LeftS, err = s.code(ctx, name)
	}
	if errors.Is(err, errOlder) {
		if now, silent := s.Service.Look(ctx); silent == nil { // v is from before the wait
			v = now
		}
		err = older(err, seated(m, v))
	}
	if err != nil && made {
		// There is no code that anybody knows, so it is the machine that was well.
		if again := s.unmark(name); again != nil {
			return fmt.Errorf("%w. And %s stays closed, because its mark cannot be removed: %w", err, name, again)
		}
	}
	return err
}

// open removes the mark, and nothing else opens an untested machine. It ends the code first, and the door waits with that for a join that is at
// work: who is there afterwards is there to stay. since is when the computer had joined that was tested, and tried are the ways that the test has
// found good. Without a test only a machine loses its mark that was well, and whose line nobody has used, or one
// for which neither the files nor the running controller have a runner. typed: its jobs are only typed there, which counts when no runner of it has an ssh.
// Then since is when the computer had joined whose agent has connected, and told says that a person takes that one for the machine. Whether that is needed
// is decided here, from the mark and the door, and not by the one who asks: that can be another run than the one that has printed the line. A machine
// without a runner has nothing that could be closed, so that is no refusal: it only keeps its mark.
func (s *Site) open(ctx context.Context, name string, since time.Time, tested, typed, told bool, tried []string, a *Answer) (err error) {
	m, err := conf.LoadMachines(s.Config)
	if err != nil {
		return err
	}
	if m.Tree(name) == nil {
		return meanwhile(name + " is not there any more")
	}
	_, err = s.door(ctx, door.Ask{Want: door.AskEnd, Machine: name})
	if err == nil {
		a.Door, err = s.who(ctx, name)
	}
	n := s.marked(name)
	if err != nil {
		if n != nil && (n.Jobs || m.Sched.TakesJobs(name)) { // else it is open by right, or has nothing that could be closed
			err = fmt.Errorf("%s stays closed: %w", name, err)
		}
		return err
	}
	// As late as it can be: the controller may have started with other files since the test began.
	_, v, err := s.agree(ctx, name)
	if err != nil {
		return err
	}
	ways, now := Ways(v, name), joined(a.Door)
	came := n.came(now)
	switch {
	case tested && !slices.Equal(ways, tried):
		return &unsure{fmt.Errorf("the runners of %s, or the ssh of one, have changed since the test began, so nobody has tested how jobs get there now", name)}
	case n == nil:
		return nil // it is open by right
	case len(ways) == 0 && came && !(told && now.Equal(since)):
		return nil
	case tested && now.Equal(since), n.unused(now, ways), len(ways) == 0:
	case tested:
		return &unsure{fmt.Errorf("the key of %s has changed since the test began: another computer may have used the line. %s stays closed", name, name)}
	case Afar(v, name), !typed && !came:
		return &unsure{fmt.Errorf("%s is not tested, so it stays closed", name)}
	case typed && (told || !came) && !now.Equal(since):
		return &unsure{fmt.Errorf("the key of %s has changed since its agent has connected: another computer may have used the line. %s stays closed", name, name)}
	case came && a.Door.Reports == 0:
		return newcomer(name, a.Door, " It is not connected now, and an agent that comes another way says nothing about it.")
	case came && !(typed && told):
		return newcomer(name, a.Door, "")
	}
	if err := s.unmark(name); err != nil {
		return fmt.Errorf("%s stays closed, because its mark cannot be removed: %w", name, err)
	}
	return nil
}
