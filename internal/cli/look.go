package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"strconv"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/tui"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// shown is how a command that only looks gives its answer.
type shown struct {
	raw   bool
	every time.Duration // 0: once
}

func (o *shown) flags(f *flag.FlagSet) {
	f.BoolVar(&o.raw, "json", false, "print the answer for programs, one object on one line")
	f.Func("watch", "print it again every so many `seconds`; also with a unit, from 100ms on", func(text string) error {
		every, err := time.ParseDuration(text)
		if n, wrong := strconv.Atoi(text); wrong == nil && strconv.Itoa(n) == text && n >= 1 && n <= 24*60*60 {
			every, err = time.Duration(n)*time.Second, nil
		} else if wrong == nil {
			err = strconv.ErrRange // 0 is a time without a unit too
		}
		if err != nil || every < tui.Fastest || every > 24*time.Hour {
			return errors.New("write whole seconds, from 1 to 86400, or a time with its unit, such as 500ms, from 100ms on")
		}
		o.every = every
		return nil
	})
}

// question is one that show puts.
type question struct {
	get  func() (json.RawMessage, error)
	rest func()                                 // before a long pause
	text func(a *view.Answer, width int) string // width 0: there is no limit
	over func(a *view.Answer) (code int, end bool)
}

// show asks and prints, once or again and again.
func (o *shown) show(s streams, q question) int {
	told := false
	for first := true; ; first = false {
		raw, err := q.get()
		var a *view.Answer
		if err == nil && (!o.raw || q.over != nil) {
			if a, err = decode(raw); o.raw {
				err = nil // whoever reads the JSON may know more than this program
			}
		}
		if err != nil {
			if first || !passes(err) {
				return s.fail(err)
			}
			if !told {
				s.say("%v. Trying again", err)
			}
			told = true
		} else {
			told = false
			if err := o.print(s, raw, a, q.text); err != nil {
				s.say("%v", err)
				return codeWrite
			}
			code, end := codeOK, false
			if q.over != nil && a != nil {
				code, end = q.over(a)
			}
			if end || o.every == 0 {
				return code
			}
		}
		pause := o.every
		if err != nil {
			pause = max(pause, time.Second)
		}
		if pause > time.Minute {
			q.rest() // the controller ends a connection that says nothing for longer
		}
		time.Sleep(pause)
	}
}

func (o *shown) print(s streams, raw json.RawMessage, a *view.Answer, text func(*view.Answer, int) string) error {
	if o.raw {
		_, err := fmt.Fprintf(s.out, "%s\n", view.Escape(raw))
		return err
	}
	head := ""
	if o.every > 0 {
		head = a.Made.In(zone(a)).Format("--- 02/01 15:04:05 ---\n")
	}
	_, err := fmt.Fprint(s.out, head+text(a, columns(s.out)))
	return err
}

// passes tells whether asking again can help.
func passes(err error) bool {
	var f *failure
	if !errors.As(err, &f) || errors.Is(err, link.ErrBye) {
		return false
	}
	return f.code == codeAway || f.code == 127 || f.code == 255
}

// showRead shows the answer to a read command.
func (o *shown) showRead(s streams, r wire.Read, text func(*view.Answer, int) string, over func(*view.Answer) (int, bool)) int {
	d, err := newDesk()
	if err != nil {
		return s.fail(err)
	}
	defer d.close()
	return o.show(s, question{get: func() (json.RawMessage, error) { return d.read(r) }, rest: d.close, text: text, over: over})
}

func queue(c command, args []string, s streams) int {
	var o shown
	f := newFlags(c.name)
	o.flags(f)
	project := f.String("project", "", "also say which runners the project with this `name` can use")
	if _, code, ok := c.parse(f, args, s); !ok {
		return code
	}
	return o.showRead(s, wire.Read{What: "queue", Project: *project}, overview, nil)
}

func machines(c command, args []string, s streams) int {
	var o shown
	f := newFlags(c.name)
	o.flags(f)
	project := f.String("project", "", "also say which runners the project with this `name` can use")
	if _, code, ok := c.parse(f, args, s); !ok {
		return code
	}
	return o.showRead(s, wire.Read{What: "machines", Project: *project}, machinesText, nil)
}

func job(c command, args []string, s streams) int {
	var o shown
	f := newFlags(c.name)
	o.flags(f)
	load := f.Bool("load", false, "with --json: also its use over time")
	id, code, ok := c.parse(f, args, s)
	switch {
	case !ok:
		return code
	case *load && !o.raw:
		s.say("job: --load needs --json")
		return codeWrong
	}
	return o.showRead(s, wire.Read{What: "job", ID: id, Load: *load}, jobText, func(a *view.Answer) (int, bool) {
		if a.Job == nil {
			return codeOK, false
		}
		code := codeOK
		if a.Job.Result == view.ResultLost {
			code = codeLost
		}
		return code, a.Job.Phase == view.PhaseEnded // nothing about it changes any more
	})
}

func mine(c command, args []string, s streams) int {
	var o shown
	f := newFlags(c.name)
	o.flags(f)
	r := wire.Read{What: "mine"}
	f.StringVar(&r.Project, "project", "", "the `name` of the project; needed")
	pages(f, &r)
	if _, code, ok := c.parse(f, args, s); !ok {
		return code
	}
	if r.Project == "" {
		s.say("mine: say whose jobs: --project <name>")
		return codeWrong
	}
	return o.showRead(s, r, mineText, nil)
}

func history(c command, args []string, s streams) int {
	var o shown
	f := newFlags(c.name)
	o.flags(f)
	r := wire.Read{What: "history"}
	f.StringVar(&r.Project, "project", "", "only the project with this `name`")
	f.StringVar(&r.Name, "name", "", "only the work with this `name`")
	pages(f, &r)
	moment(f, "from", "only what ended after this `time`, such as 2026-12-20T08:00:00+07:00; at most 90 days ago", &r.From)
	moment(f, "to", "only what ended before this `time`", &r.To)
	f.BoolVar(&r.Load, "load", false, "with --json: also the load of the machines, of the last 24 hours or since --from")
	if _, code, ok := c.parse(f, args, s); !ok {
		return code
	}
	if r.Load && !o.raw {
		s.say("history: --load needs --json")
		return codeWrong
	}
	return o.showRead(s, r, historyText, nil)
}

// pages adds the flags of a list of jobs that have ended.
func pages(f *flag.FlagSet, r *wire.Read) {
	f.IntVar(&r.Limit, "limit", 0, "so many jobs that have ended, at most 200; 50 when not given, as a `number`")
	f.StringVar(&r.Before, "before", "", "the page before the job with this `id`: the last list names it")
}

func moment(f *flag.FlagSet, name, about string, to *time.Time) {
	f.Func(name, about, func(text string) (err error) {
		if *to, err = time.Parse(time.RFC3339, text); err != nil {
			return errors.New("write a time as 2026-12-20T08:00:00+07:00")
		}
		return nil
	})
}
