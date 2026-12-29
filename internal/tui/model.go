package tui

import (
	"slices"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

func (m Model) list(l List) []view.Job {
	switch {
	case m.Data == nil:
		return nil
	case l == Running:
		return m.Data.Running
	case l == Waiting:
		return m.Data.Waiting
	}
	return nil
}

func (m Model) machineList() []view.Machine {
	if m.Data == nil {
		return nil
	}
	return m.Data.Machines
}

// lengths says how many entries each List has.
func (m Model) lengths() [3]int {
	return [3]int{Running: len(m.list(Running)), Waiting: len(m.list(Waiting)), Machines: len(m.machineList())}
}

// at is where the mark stands in the list Focus; -1: on nothing.
func (m Model) at() int {
	if m.Focus == Machines {
		return slices.IndexFunc(m.machineList(), func(v view.Machine) bool { return v.Name == m.Machine })
	}
	return find(m.list(m.Focus), m.Selected)
}

// put sets the mark on an entry of the list Focus.
func (m Model) put(at int) Model {
	if m.Focus == Machines {
		m.Machine = m.Data.Machines[at].Name
	} else {
		m.Selected = m.list(m.Focus)[at].ID
	}
	return m
}

func find(jobs []view.Job, id string) int {
	return slices.IndexFunc(jobs, func(j view.Job) bool { return j.ID == id })
}

// take puts new data in the model. The mark stays on its job or machine, also when a job goes from one list to the other. On the page of a job
// nothing else is selected when the job has ended.
func (m Model) take(a *view.Answer, now time.Time) Model {
	at := m.at()
	if m.Data != nil && (!m.Data.Controller.Started.Equal(a.Controller.Started) || m.Data.Controller.Version != a.Controller.Version) {
		m.NoCurves = false // another one may know them
	}
	if m.Away != nil && m.Course == nil { // the question for them was lost with the connection
		m.NoCourse = nil
	}
	m.Data, m.Got, m.Away = a, now, nil
	if ms := a.Controller.Refresh; !m.Chosen && ms > 0 && ms <= time.Hour.Milliseconds() { // newer numbers do not come more often than that
		m.Every = max(time.Duration(ms)*time.Millisecond, Fastest)
	}
	switch {
	case m.Page == Detail:
		at = -1
	case m.Page == Machine && machine(a, m.Machine) == nil:
		m.Page, m.Skip = Overview, 0
	}
	return m.settle(at)
}

// settle makes the mark stand on something in the list Focus, if there is anything: on what is selected, else on what took its place at, else
// on the first job that waits or runs, else on the first machine.
func (m Model) settle(at int) Model {
	if m.Focus == Machines {
		if m.at() >= 0 {
			return m
		}
		if n := len(m.machineList()); n > 0 {
			return m.put(min(max(at, 0), n-1))
		}
		m.Focus = Waiting
	}
	for _, l := range []List{m.Focus, 1 - m.Focus} {
		if find(m.list(l), m.Selected) >= 0 {
			m.Focus = l
			return m
		}
	}
	if m.Page == Detail {
		return m
	}
	if n := len(m.list(m.Focus)); at >= 0 && n > 0 {
		return m.put(min(at, n-1))
	}
	m.Selected = ""
	for _, l := range []List{Waiting, Running, Machines} {
		if m.lengths()[l] > 0 {
			m.Focus = l
			return m.put(0)
		}
	}
	return m
}

func (m Model) every() time.Duration {
	if m.Every <= 0 {
		return usual
	}
	return m.Every
}

// Press says what follows from a key.
func (m Model) Press(k Key) (Model, Do) {
	switch k {
	case KeyQuit, KeyCtrlC:
		return m, Quit
	case KeyFaster, KeySlower:
		return m.pace(k == KeyFaster), Nothing
	case KeyHelp:
		if m.Page != Help {
			m.Page, m.Skip = Help, 0
		}
		return m, Nothing
	case KeyEsc:
		if m.Page == Overview {
			return m, Nothing
		}
		m.Page, m.Skip, m.Detail, m.Missing = Overview, 0, nil, nil
		return m.settle(-1), Nothing
	}
	switch m.Page {
	case Overview:
		return m.pressOverview(k)
	case Detail:
		if step := map[Key]int{KeyUp: -1, KeyDown: 1}[k]; step != 0 {
			return m.other(step)
		}
	case Machine:
		switch k {
		case KeyUp, KeyDown:
			step := map[Key]int{KeyUp: -1, KeyDown: 1}[k]
			if n := len(m.machineList()); n > 0 {
				return m.open(min(max(m.at()+step, 0), n-1), m.Span), Nothing
			}
			return m, Nothing
		case KeyLeft, KeyRight:
			step := map[Key]int{KeyLeft: -1, KeyRight: 1}[k]
			if at := m.at(); at >= 0 {
				return m.open(at, min(max(m.Span+step, 0), len(view.Spans)-1)), Nothing
			}
			return m, Nothing
		}
	}
	// A page of text.
	m.Skip = max(0, m.Skip+map[Key]int{KeyUp: -1, KeyDown: 1, KeyPgUp: -max(1, m.Room-1), KeyPgDn: max(1, m.Room-1)}[k])
	return m, Nothing
}

func (m Model) pace(faster bool) Model {
	now := m.every()
	m.Every, m.Chosen = now, true
	if faster {
		for _, p := range slices.Backward(Paces) {
			if p < now {
				m.Every = p
				break
			}
		}
		return m
	}
	for _, p := range Paces {
		if p > now {
			m.Every = p
			break
		}
	}
	return m
}

// open shows the page of a machine over one of view.Spans. What was read about another one does not belong there.
func (m Model) open(at, span int) Model {
	before, was := m.Machine, m.Span
	m.Focus = Machines
	if m = m.put(at); m.Page != Machine || m.Machine != before || span != was {
		m.Page, m.Span, m.Skip, m.Course, m.NoCourse = Machine, span, 0, nil, nil
	}
	return m
}

func (m Model) pressOverview(k Key) (Model, Do) {
	n := m.lengths()
	step := 0
	switch k {
	case KeyTab, KeyBack:
		order := []List{Machines, Running, Waiting}
		if k == KeyBack {
			slices.Reverse(order)
		}
		at := slices.Index(order, m.Focus)
		for i := 1; i < len(order); i++ {
			l := order[(at+i)%len(order)]
			if n[l] == 0 {
				continue
			}
			if m.Focus = l; l != Machines || m.at() < 0 {
				m = m.put(min(max(m.Top[l], 0), n[l]-1))
			}
			break
		}
		return m, Nothing
	case KeyEnter:
		switch {
		case m.at() < 0 || m.Away != nil: // without the controller there is nothing more to show
			return m, Nothing
		case m.Focus == Machines:
			return m.open(m.at(), m.Span), Nothing
		}
		m.Page, m.Skip, m.Detail, m.Missing = Detail, 0, nil, nil
		return m, Ask
	case KeyUp:
		step = -1
	case KeyDown:
		step = 1
	case KeyPgUp:
		step = -max(1, m.Rows[m.Focus])
	case KeyPgDn:
		step = max(1, m.Rows[m.Focus])
	}
	if step == 0 || n[m.Focus] == 0 {
		return m, Nothing
	}
	if m.Away != nil { // nothing has the mark, so the list itself moves; fit keeps Top inside
		m.Top[m.Focus] = max(m.Top[m.Focus]+step, 0)
		return m, Nothing
	}
	at := m.at()
	if at < 0 { // nothing is selected yet
		at, step = min(max(m.Top[m.Focus], 0), n[m.Focus]-1), 0
	}
	m = m.put(min(max(at+step, 0), n[m.Focus]-1))
	if k == KeyPgUp || k == KeyPgDn {
		m.Top[m.Focus] += step // the mark stays where it is on the screen; fit keeps Top inside
	}
	return m, Nothing
}

// other goes to the next job on the page of a job, through both lists as if they were one.
func (m Model) other(step int) (Model, Do) {
	running := len(m.list(Running))
	all := slices.Concat(m.list(Running), m.list(Waiting))
	if len(all) == 0 {
		return m, Nothing
	}
	at := 0
	if i := find(all, m.Selected); i >= 0 {
		at = min(max(i+step, 0), len(all)-1)
	}
	if all[at].ID == m.Selected {
		return m, Nothing
	}
	m.Selected, m.Focus, m.Skip, m.Detail, m.Missing = all[at].ID, Running, 0, nil, nil
	if at >= running {
		m.Focus = Waiting
	}
	return m, Ask
}
