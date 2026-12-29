package controller

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/board"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// look answers a read command. It runs in the goroutine for these and sees one moment, whatever the loop does meanwhile.
func (c *Controller) look(k *conn, l wire.Line) {
	q, problem := body[wire.Read](l)
	if problem != "" {
		k.answer(l.N, wire.Answer{Code: codeInvalid, Reason: problem})
		return
	}
	n := c.now.Load()
	// Every screen asks for the same overview, so one is made for all of them.
	overview := q == wire.Read{What: "queue"}
	if overview && c.queue.of != nil && (c.queue.of == n || c.hot(n) && c.o.Now().Sub(c.queue.of.Made) < coolTime) {
		k.answer(l.N, wire.Answer{View: c.queue.text})
		return
	}
	// The curves change once a minute, or once a quarter of an hour, and are read from files.
	var key chart
	var course board.Course
	if q.What == "curves" {
		var err error
		if course, err = board.CourseOf(n, q); err == nil { // else Build says what is wrong
			key = chart{course.Machine, course.Long}
			if last, known := c.charts[key]; known && last.end.Equal(course.End) {
				k.answer(l.N, wire.Answer{View: last.text})
				return
			}
		}
	}
	a, err := board.Build(n, c.past, q, k.hello.Machine)
	var refused *board.Refused
	switch {
	case errors.As(err, &refused):
		k.answer(l.N, wire.Answer{Code: int(refused.Code), Reason: refused.Reason})
		return
	case err != nil:
		k.answer(l.N, wire.Answer{Code: codeAway, Reason: "cannot read the history: " + err.Error()})
		return
	}
	text, err := json.Marshal(a)
	if err != nil { // such as a number that JSON does not have: a question must never end the controller
		k.answer(l.N, wire.Answer{Code: codeAway, Reason: "the answer cannot be written: " + err.Error()})
		return
	}
	if overview {
		c.queue.of, c.queue.text = n, text
	}
	if a.Curves != nil {
		c.charts[key] = curves{course.End, text}
	}
	k.answer(l.N, wire.Answer{View: text})
}

// chart is a question for curves, and curves is the answer to it.
type (
	chart struct {
		machine string
		long    int64
	}
	curves struct {
		end  time.Time
		text json.RawMessage
	}
)

const (
	hotFrom  = 85.0 // degrees of the machine of the controller, from which it does less for those who only look
	coolTime = 15 * time.Second
)

// hot tells whether the controller warms a machine that is too warm already. Only one with a limit has a temperature.
func (c *Controller) hot(n *board.Now) bool {
	i := c.node(c.o.Conf.Here)
	return i >= 0 && n.State.Machines()[i].TempC >= hotFrom
}
