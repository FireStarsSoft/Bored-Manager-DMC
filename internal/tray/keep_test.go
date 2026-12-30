package tray

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestKeepAnIcon(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		began := time.Now()
		var mu sync.Mutex // guards starts and said
		var starts []time.Duration
		ctx, stop := context.WithCancel(context.Background())
		var said []string
		done := make(chan bool)
		go func() {
			done <- keep(ctx, func(context.Context) (int, error) {
				mu.Lock()
				defer mu.Unlock()
				starts = append(starts, time.Since(began))
				if len(starts) == 1 {
					return 0, errors.New("exit status 2")
				}
				return 0, nil
			}, func(text string) {
				mu.Lock()
				defer mu.Unlock()
				said = append(said, text)
			})
		}()
		time.Sleep(time.Hour + time.Minute)
		want := []time.Duration{0, 5 * time.Second, 10 * time.Second, 15 * time.Second, time.Hour + 5*time.Second, time.Hour + 10*time.Second, time.Hour + 15*time.Second}
		mu.Lock()
		if !slices.Equal(starts, want) {
			t.Errorf("it starts at %v, want %v", starts, want)
		}
		if len(said) < 2 || said[0] != "the icon has ended: exit status 2" || said[1] != "the icon has ended" {
			t.Errorf("%q", said)
		}
		mu.Unlock()
		stop()
		if <-done {
			t.Error("the end of the agent is taken for Quit")
		}
	})
}

func TestQuitIsForTheAgentToo(t *testing.T) {
	if !keep(context.Background(), func(context.Context) (int, error) { return QuitCode, nil }, func(string) {}) {
		t.Error("the agent goes on after Quit")
	}
}

// An icon that stays when its agent ends is ended after its time, and not before.
func TestAnIconThatDoesNotGo(t *testing.T) {
	dir := t.TempDir()
	self, _ := os.Executable()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan error, 1)
	go func() {
		_, err := attend(ctx, exec.Command(self, "deaf", dir), func(text string) { t.Log(text) })
		done <- err
	}()
	until(t, "begun", func() bool { return len(noted(dir, "begins")) == 1 })
	stop()
	began := time.Now()
	err := <-done // it has waited for the process
	if took := time.Since(began); err == nil || took < closeTime || took > closeTime+10*time.Second {
		t.Errorf("after %s: %v", took, err)
	}
}

func TestLinesOfAnIcon(t *testing.T) {
	var said []string
	l := &lines{say: func(text string) { said = append(said, text) }}
	for _, s := range []string{"dmc-agent: a", " b\n\nc\x1b[2J\r\nd"} {
		l.Write([]byte(s))
	}
	if !slices.Equal(said, []string{"a b", "c"}) || l.rest != "d" {
		t.Errorf("%q, and %q", said, l.rest)
	}
}
