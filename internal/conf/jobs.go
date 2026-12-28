package conf

import (
	"errors"
	"io/fs"
	"time"
)

// JobTimes say what becomes of a job of dmc run --there when nobody is connected to it. Never is a time that does not come.
type JobTimes struct {
	Suspend time.Duration // after so long without anybody; 0: at once
	End     time.Duration // after so long suspended
}

// Never is less than any time that can be written.
const Never time.Duration = -1

// The keys of agent.toml for them.
const (
	keySuspend = "job_suspend_after"
	keyEnd     = "job_end_after"
)

// DefaultJobTimes are the usual ones.
func DefaultJobTimes() JobTimes { return JobTimes{Suspend: 30 * time.Minute, End: 24 * time.Hour} }

// LoadJobTimes reads them from agent.toml. An error says what is wrong with one of them or with the file; whoever has read them before
// goes on with those then, because a slip must not end a job. Anything else in the file is not looked at. there is false without a file.
func LoadJobTimes(path string) (times JobTimes, there bool, err error) {
	times = DefaultJobTimes()
	t, err := open(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return times, false, nil
	case err != nil:
		return times, true, err
	}
	t.jobTime(keySuspend, &times.Suspend)
	t.jobTime(keyEnd, &times.End)
	if *t.file.err != nil {
		return DefaultJobTimes(), true, *t.file.err
	}
	return times, true, nil
}

// jobTime changes d only when the key is there.
func (t table) jobTime(name string, d *time.Duration) {
	if !t.has(name) {
		return
	}
	s, ok := t.values[name].(string)
	if ok && s == "never" {
		*d = Never
		return
	}
	v, err := time.ParseDuration(s)
	switch {
	case !ok || err != nil:
		t.wrong(name, `a time such as "30m" or "24h", or "never"`)
	case v < 0:
		t.fail(name, "%s is below zero", s)
	case v == 0 && name == keyEnd:
		t.fail(name, `"%s" would end a job in the moment in which it is suspended. Write a time such as "24h", or "never"`, s)
	default:
		*d = v
	}
}
