package tui

import (
	"slices"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

func (m Model) list(l List) []view.Job {
	switch {
	case m.Data == nil:
		return nil
	case l == Running:
		return m.Data.Running
	}
	return m.Data.Waiting
}

func find(jobs []view.Job, id string) int {
	return slices.IndexFunc(jobs, func(j view.Job) bool { return j.ID == id })
}

// take puts new data in the model. The mark stays on its job, also when that goes from one list to the other. On the page of a job
// nothing else is selected when the job has ended.
func (m Model) take(a *view.Answer, now time.Time) Model {
	at := find(m.list(m.Focus), m.Selected)
	m.Data, m.Got, m.Away = a, now, nil
	if ms := a.Controller.Refresh; !m.Chosen && ms > 0 && ms <= time.Hour.Milliseconds() { // newer numbers do not come more often than that
		m.Every = max(time.Duration(ms)*time.Millisecond, Fastest)
	}
	if m.Page == Detail {
		at = -1
	}
	return m.settle(at)
}

// settle makes the mark stand on a job of the list Focus, if there is any job: on the one that is selected, else on the one that
// took its place at, else on the first that waits or runs.
func (m Model) settle(at int) Model {
	for _, l := range []List{m.Focus, 1 - m.Focus} {
		if find(m.list(l), m.Selected) >= 0 {
			m.Focus = l
			return m
		}
	}
	if m.Page == Detail {
		return m
	}
	if jobs := m.list(m.Focus); at >= 0 && len(jobs) > 0 {
		m.Selected = jobs[min(at, len(jobs)-1)].ID
		return m
	}
	m.Selected = ""
	for _, l := range []List{Waiting, Running} {
		if jobs := m.list(l); len(jobs) > 0 {
			m.Focus, m.Selected = l, jobs[0].ID
			break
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

func (m Model) pressOverview(k Key) (Model, Do) {
	jobs := m.list(m.Focus)
	step := 0
	switch k {
	case KeyTab:
		if other := m.list(1 - m.Focus); len(other) > 0 {
			m.Focus = 1 - m.Focus
			m.Selected = other[min(max(m.Top[m.Focus], 0), len(other)-1)].ID
		}
		return m, Nothing
	case KeyEnter:
		if find(jobs, m.Selected) < 0 || m.Away != nil { // without the controller there is nothing more to show
			return m, Nothing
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
	if step == 0 || len(jobs) == 0 {
		return m, Nothing
	}
	at := find(jobs, m.Selected)
	if at < 0 { // nothing is selected yet
		at, step = min(max(m.Top[m.Focus], 0), len(jobs)-1), 0
	}
	m.Selected = jobs[min(max(at+step, 0), len(jobs)-1)].ID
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
