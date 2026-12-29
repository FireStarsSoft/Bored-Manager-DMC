package setup

import (
	"cmp"
	"context"
	"fmt"
)

// question is what is asked before a part is installed: what was found, what a yes does, what that changes, and what a no leaves.
type question struct {
	title   string // empty: the name of the part
	found   string
	does    string // Installs, Runs, Adds or Repairs
	what    string
	changes []string
	without string
	ask     string
}

func (q *question) lines() (lines []string) {
	line := func(name, text string) { lines = append(lines, fmt.Sprintf("  %-9s %s", name, text)) }
	line("Found", q.found)
	line(q.does, q.what)
	for i, text := range q.changes {
		line(map[bool]string{true: "Changes"}[i == 0], text)
	}
	line("Without", q.without)
	return lines
}

// questions asks for each part that is missing and can be installed, one after the other, and installs what somebody has said yes to at once.
// unasked: there are some, and nobody can be asked here.
func (s *setup) questions(ctx context.Context, parts []part) (unasked bool) {
	open := missing(parts)
	if len(open) == 0 || ctx.Err() != nil {
		return false
	}
	what, are := "part", "is"
	if all(open, func(p part) bool { return p.jobs }) {
		what = "part for jobs"
	}
	if len(open) > 1 {
		are = "are"
		what = "parts" + what[len("part"):]
	}
	s.say("")
	s.say("%d %s %s missing. Each part is installed only if you say yes. Enter means no.", len(open), what, are)
	if !s.Terminal {
		for _, p := range open {
			s.say("")
			s.say("%s", cmp.Or(p.ask.title, p.Name))
			for _, line := range p.ask.lines() {
				s.say("%s", line)
			}
		}
		s.say("")
		s.say("Nobody can be asked here, so nothing more is installed. Type the same line in a terminal of this computer.")
		return true
	}
	asked := map[string]bool{}
	for len(open) > 0 && ctx.Err() == nil {
		p := open[0]
		asked[p.Name] = true
		s.say("")
		s.say("%s", cmp.Or(p.ask.title, p.Name))
		for _, line := range p.ask.lines() {
			s.say("%s", line)
		}
		if s.yes(ctx, p.ask.ask) {
			if err := p.do(ctx); err != nil {
				s.say("That did not work: %v", err)
				s.failed = true
			}
			parts = s.parts(ctx) // one part can be what another one was missing
		}
		open = nil
		for _, p := range missing(parts) {
			if !asked[p.Name] {
				open = append(open, p)
			}
		}
	}
	s.say("")
	return false
}

// missing are the parts to ask for, in the order of the questions.
func missing(parts []part) (list []part) {
	for _, first := range []bool{true, false} {
		for _, p := range parts {
			if p.ask != nil && p.first == first {
				list = append(list, p)
			}
		}
	}
	return list
}

func all(parts []part, is func(part) bool) bool {
	for _, p := range parts {
		if !is(p) {
			return false
		}
	}
	return true
}
