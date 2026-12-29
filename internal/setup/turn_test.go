package setup

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
)

// becomes waits until the program that is installed is this one, and runs.
func (b *bench) becomes(text string) {
	b.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if is, _ := os.ReadFile(b.target()); string(is) == text && b.works() {
			return
		}
		if time.Now().After(end) {
			b.Fatalf("the program is not %q:\n%s", text, b.text())
		}
	}
}

// Two at once would each bring back what the other has put there. The second one ends before it has changed anything.
func TestTwoAtOnce(t *testing.T) {
	const cut = "the session of the first is cut"
	cases := []string{"the agent is stopped", "the agent runs"}
	if inOwnUnit {
		cases = append(cases, cut) // then only the unit of its update is left
	}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			b.waits = &Waits{Start: 2 * time.Second, Door: 3 * time.Second, Server: time.Second}
			b.installed(d, nil)
			if name == cases[0] {
				b.kill()
			}
			first := filepath.Join(b.dir, "down", "first")
			must(t, os.WriteFile(first, []byte(lostAgent), 0o700))
			one := b.optionsOf(first)
			one.Terminal = false
			over := make(chan struct{})
			go func() {
				defer close(over)
				if name == cut {
					b.inASession(one)
				} else {
					Install(t.Context(), one)
				}
			}()
			b.becomes(lostAgent)
			two := b.optionsOf(b.program(otherAgent))
			two.Terminal = false
			b.mu.Lock()
			began := b.began
			b.mu.Unlock()
			for what, do := range map[string]func() int{
				"an install":   func() int { return Install(t.Context(), two) },
				"an uninstall": func() int { return Uninstall(t.Context(), two) },
			} {
				b.mu.Lock()
				b.said = nil
				b.mu.Unlock()
				if code := do(); code != Failed || b.text() != takenNow+"\n" {
					t.Errorf("%s ends with %d and says\n%s", what, code, b.text())
				}
				b.mu.Lock()
				again := b.began != began
				b.mu.Unlock()
				if is, _ := os.ReadFile(b.target()); string(is) != lostAgent || again {
					t.Errorf("after %s the program is %q, was started again: %v", what, is, again)
				}
			}
			<-over
			if is, _ := os.ReadFile(b.target()); string(is) != goodAgent || !b.works() {
				t.Errorf("the program is %q, runs: %v\n%s", is, b.works(), b.text())
			}
			b.event = nil
			Install(t.Context(), two) // now it is its turn
			if is, _ := os.ReadFile(b.target()); string(is) != otherAgent {
				t.Errorf("the program is %q\n%s", is, b.text())
			}
		})
	}
}

// A program that is ended by force gives its turn back, and leaves nothing that would be in the way.
func TestTheTurnEndsWithItsProgram(t *testing.T) {
	dir := t.TempDir()
	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), "DMC_TEST_TURN="+dir)
	out, err := c.StdoutPipe()
	must(t, err)
	must(t, c.Start())
	t.Cleanup(func() { c.Process.Kill(); c.Wait() })
	if line, _ := bufio.NewReader(out).ReadString('\n'); line != "true\n" {
		t.Fatalf("it says %q", line)
	}
	o := turnIn(dir)
	if o.take(0) {
		t.Fatal("two have the turn")
	}
	must(t, c.Process.Kill())
	c.Wait()
	if !o.take(5 * time.Second) {
		t.Fatal("it still has the turn")
	}
	o.turn.give()
	if left := inside(t, dir); len(left) > 0 {
		t.Errorf("there is %q", left)
	}
}

func turnIn(dir string) Options {
	return Options{Files: host.Files{Config: filepath.Join(dir, "agent.toml")}, Home: dir, Say: func(line string) { fmt.Println(line) }, turn: new(turn)}
}
