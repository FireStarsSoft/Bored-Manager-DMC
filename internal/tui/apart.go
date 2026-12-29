package tui

import (
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// isApart: nobody is connected to this job, and it goes on, or stands still, on its machine.
func isApart(j *view.Job) bool { return !j.Cut.IsZero() || !j.Suspended.IsZero() }

// apart is what the list says of it, in at most n characters when that is possible.
func (m Model) apart(j *view.Job, n int) Span {
	clock := func(t time.Time) string { return view.Clock(t, m.now(), zone(m.Data)) }
	switch {
	case !j.Suspended.IsZero() && !j.Ends.IsZero():
		return say(Warn, "Suspended, ends "+clock(j.Ends))
	case !j.Suspended.IsZero():
		return say(Warn, "Suspended since "+clock(j.Suspended))
	case j.Suspends.IsZero():
		return say(Text, "Cut off at "+clock(j.Cut)+", runs on")
	}
	text := "Cut off at " + clock(j.Cut) + ", suspends " + clock(j.Suspends)
	if view.Cells(text) > n { // what comes says more than what was, and half of a time would be another one
		text = "Cut off, suspends " + clock(j.Suspends)
	}
	return say(Text, text)
}

// closing is what the narrow list says of it when its seat is given back already.
func (m Model) closing(j *view.Job, n int) Span {
	long := m.apart(j, n-9)
	long.Text = "Closing, " + strings.ToLower(long.Text[:1]) + long.Text[1:]
	short := "Closing, cut off"
	if !j.Suspended.IsZero() {
		short = "Closing, suspended"
	}
	switch {
	case view.Cells(long.Text) <= n:
		return long
	case view.Cells(short) <= n:
		return say(long.Tone, short)
	}
	return say(Text, "Closing")
}

// brief is alone in the one row that a small window has for it.
func (m Model) brief(j *view.Job, width int) [][]Span {
	return indent(2, [][]Span{cut(row(m.apart(j, width-4), say(Text, ". "), strong(Text, "dmc attach "+j.ID), say(Text, " connects again.")), width-4)})
}

// alone says what becomes of it, and what somebody can do.
func (m Model) alone(a *view.Answer, j *view.Job, width int) [][]Span {
	clock := func(t time.Time) string { return view.Clock(t, m.now(), zone(a)) }
	attach, stop := strong(Text, "dmc attach "+j.ID), strong(Text, "dmc stop "+j.ID)
	if j.Suspended.IsZero() {
		then := "It runs on to its end."
		if !j.Suspends.IsZero() {
			then = "It is suspended at " + clock(j.Suspends) + " if nobody comes back."
		}
		return append(flow(width, say(Text, "Cut off at "+clock(j.Cut)+": nobody is connected to it. "+then)),
			flow(width, attach, say(Text, " connects again. "), stop, say(Text, " ends it now."))...)
	}
	since := ": nobody is connected to it."
	if !j.Cut.IsZero() {
		since = ": nobody has been connected to it since " + clock(j.Cut) + "."
	}
	then := " ends it now. Otherwise it waits without an end."
	if !j.Ends.IsZero() {
		then = " ends it now. Otherwise it ends at " + clock(j.Ends) + "."
	}
	return append(flow(width, say(Text, "Suspended since "+clock(j.Suspended)+since+" It keeps its seat, its RAM and its work.")),
		flow(width, attach, say(Text, " connects again and it goes on. "), stop, say(Text, then))...)
}

// stays says why a job runs on to its end without its caller, when it is known to be because of its work.
func stays(a *view.Answer, j *view.Job) string {
	m := machine(a, j.Machine)
	switch {
	case j.Held != nil && !j.Held.Stays: // it is so in the settings of its computer
	case slices.ContainsFunc(j.Parts, func(p view.Part) bool { return p.Kind == "container" }):
		return ", because it uses containers"
	case m != nil && m.Kind == view.KindWSL:
		return ", because it works in WSL"
	}
	return ""
}

// without says what would become of a job of dmc run --there without its caller, who is still connected.
func without(a *view.Answer, j *view.Job) string {
	h := j.Held
	if h.Suspend == nil {
		m := machine(a, j.Machine)
		switch {
		case !h.Stays: // it is so in the settings of its computer, or its agent does not say why
		case slices.ContainsFunc(j.Parts, func(p view.Part) bool { return p.Kind == "container" }):
			return "It runs on to its end. It uses containers, so it is not suspended"
		case m != nil && m.Kind == view.KindWSL:
			return "It runs on to its end. It works in WSL, so it is not suspended"
		}
		return "It runs on to its end"
	}
	text := "It runs on for " + span(time.Duration(*h.Suspend)*time.Second) + ", then it is suspended"
	if *h.Suspend == 0 {
		text = "It is suspended at once"
	}
	if h.End == nil {
		return text + ", and waits until somebody comes back"
	}
	return text + ". It ends " + span(time.Duration(*h.End)*time.Second) + " after that if nobody comes back"
}
