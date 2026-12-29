package hold

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A command moves out of the unit of its holder, by itself or as the child of a shell. It is seen as one that works. The system does not suspend
// what is not in its group, so nobody says that it does: such a command goes on to its end. Who stops it ends it, also when it does not listen.
func TestACommandOutsideOfItsUnit(t *testing.T) {
	t.Parallel()
	for _, word := range []string{"tick", "deaf"} {
		for _, shell := range []bool{false, true} {
			name := word
			if shell {
				name += ", below a shell"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				p := newPlace(t, func(s *setup) { s.Times.Grace = 300 * time.Millisecond })
				p.file("agent.toml", "job_suspend_after = \"500ms\"")
				args := append([]string{"systemd-run", "--user", "--scope", "--quiet", "--collect", "--unit=dmc-test-" + filepath.Base(p.base)}, p.do(word, p.path("ticks"))...)
				if shell {
					args = append([]string{"sh", "-c", `"$@"; exit 3`, "sh"}, args...)
				}
				q := newRequest(args)
				c := p.call(q, nil)
				until(t, "the command", func() bool { return p.dots("ticks") > 0 })
				pid := pidIn(t, p.read("ticks"))
				if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup"); err != nil || !strings.Contains(string(b), "dmc-test-") {
					t.Fatalf("it is in %q, %v", b, err)
				}
				p.leaves(c, q)
				l := NewLooker(options(p.base, p.s))
				one := func() Looked {
					t.Helper()
					list, _ := l.Look()
					if len(list) != 1 {
						t.Fatalf("%+v", list)
					}
					return list[0]
				}
				until(t, "it to be known that it stays", func() bool { return one().Stays })
				time.Sleep(time.Second) // past the time to suspend it
				if s := one(); !s.Working || !s.Suspended.IsZero() || !s.Suspends.IsZero() || p.state(q) != running {
					t.Errorf("%+v, and its record says %s", s, p.state(q))
				}
				n := p.dots("ticks")
				until(t, "more of it", func() bool { return p.dots("ticks") > n })
				if x := <-p.ask(q).end; x.What != Ended {
					t.Errorf("%+v", x)
				}
				if isAlive(pid) {
					t.Error("it goes on behind its end")
				}
			})
		}
	}
}

// What is in the group, or in one below it, is no stray, nor is a process that has ended.
func TestStrays(t *testing.T) {
	t.Parallel()
	p := newPlace(t, nil)
	q := newRequest(p.do("tick", p.path("ticks")))
	c := p.call(q, nil)
	until(t, "the command", func() bool { return p.dots("ticks") > 0 })
	pid := pidIn(t, p.read("ticks"))
	its, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	at, err := groupOf(strconv.Itoa(pid))
	if err != nil || filepath.Base(at) != "job" {
		t.Fatal(at, err)
	}
	in := &group{own: filepath.Dir(at), pid: pid, its: its}
	if left := in.strays(); len(left) != 0 {
		t.Error(left)
	}
	out := &group{own: filepath.Join(filepath.Dir(at), "hold"), pid: pid, its: its}
	if left := out.strays(); !slices.Equal(left, []int{pid}) {
		t.Error(left)
	}
	c.Stop()
	c.Stop()
	<-c.end
	until(t, "its end", func() bool { return !isAlive(pid) })
	if left := out.strays(); len(left) != 0 {
		t.Error(left)
	}
}
