package e2e

import (
	"fmt"
	"os/exec"
	"testing"
	"time"
)

// one is a process of this computer. Its number alone does not name it: when it has ended, that is given to another one, which may be of
// anybody. So nothing here is ended by its number alone.
type one struct {
	parent int
	name   string
	born   uint64 // when it was started, in a measure of the system
}

// tag is what a file keeps of a process, to end it later.
func tag(pid int) string { return fmt.Sprintf("%d-%d", pid, born(pid)) }

// endTagged ends the process of a tag, if it is still that one.
func endTagged(tag string) bool {
	var pid int
	var born uint64
	n, _ := fmt.Sscanf(tag, "%d-%d", &pid, &born)
	return n == 2 && pid > 0 && born > 0 && endOne(pid, born)
}

// below is all that this process has started, and what that has started. A child is never older than its parent: such a one had another
// parent, with the same number.
func below(t *testing.T, pid int, born uint64) map[int]one {
	t.Helper()
	all, found := processes(t), map[int]one{}
	for more := true; more; {
		more = false
		for p, o := range all {
			since := born
			if o.parent != pid {
				parent, known := found[o.parent]
				if !known {
					continue
				}
				since = parent.born
			}
			if _, known := found[p]; !known && p != pid && since > 0 && o.born >= since {
				found[p], more = o, true
			}
		}
	}
	return found
}

// The number of a process that has ended may be that of another one by now.
func TestOnlyTheOneThatIsMeantIsEnded(t *testing.T) {
	d := newDesk(t)
	p := d.watch(&process{d: d, ended: make(chan struct{}), cmd: exec.Command(d.self(), "stand-work", d.dir, "waits")})
	pid := p.cmd.Process.Pid
	since := born(pid)
	if since == 0 || endOne(pid, since-1) || endTagged(fmt.Sprintf("%d-%d", pid, since+1)) || endTagged(fmt.Sprint(pid)) {
		t.Fatal("it was ended with the time of another one")
	}
	select {
	case <-p.ended:
		t.Fatal("it has ended")
	case <-time.After(300 * time.Millisecond):
	}
	if !endTagged(tag(pid)) {
		t.Fatal("it was not ended")
	}
	<-p.ended
	if born(pid) == since {
		t.Error("it is still there")
	}
}
