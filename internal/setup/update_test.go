package setup

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
)

// Whatever is up or down when an update is typed, and from wherever, there is an agent that runs afterwards. A good version is not taken back for
// what has nothing to do with it, and a bad one is found where anybody can tell. A session through the agent is cut as soon as that stops, and
// everything in it ends without a word. On Windows an update in such a session is refused, see TestWhatIsTypedInASessionThroughTheAgent.
func TestAnUpdateWhateverIsDown(t *testing.T) {
	const (
		bad      = lostAgent
		runs     = "runs"
		stopped  = "is stopped"
		tries    = "has no connection yet"
		kept     = "it stays"
		unsure   = "it stays, and nobody can tell"
		back     = "the one before is back"
		anything = "" // good and bad end in the same way
	)
	for _, c := range []struct {
		controller, door bool
		agent            string
		next             string
		ends             string
	}{
		{true, true, runs, goodAgent, kept},
		{true, true, runs, bad, back},
		{true, true, tries, goodAgent, kept},
		{true, true, tries, bad, back},
		{true, true, stopped, goodAgent, kept},
		{true, true, stopped, bad, back},

		{false, true, runs, goodAgent, unsure}, // the door has let it in, and says so
		{false, true, runs, bad, back},
		{false, true, tries, goodAgent, unsure},
		{false, true, tries, bad, back},
		{false, true, stopped, goodAgent, unsure},
		{false, true, stopped, bad, back},

		{true, false, runs, anything, unsure}, // the controller does not matter: nobody gets to it
		{true, false, tries, anything, unsure},
		{true, false, stopped, anything, unsure},
		{false, false, runs, anything, unsure},
		{false, false, tries, anything, unsure},
		{false, false, stopped, anything, unsure},
	} {
		next := []string{c.next}
		if c.next == anything {
			next = []string{goodAgent, bad}
		}
		for _, version := range next {
			next, how := version, "good"
			if version == bad {
				how = "bad"
			} else {
				next = otherAgent
			}
			for _, through := range []bool{false, true} {
				if through && (onWindows() || c.agent == stopped) {
					continue // there is no such session
				}
				is := map[bool]string{true: "up", false: "down"}
				t.Run(fmt.Sprintf("through=%v controller=%s door=%s agent %s, %s version", through, is[c.controller], is[c.door], c.agent, how), func(t *testing.T) {
					b, d := newBench(t), newDoor(t)
					b.waits = &Waits{Start: 600 * time.Millisecond, Door: 700 * time.Millisecond, Server: time.Second}
					b.installed(d, nil)
					b.goesDown(d, c.controller, c.door)
					switch c.agent {
					case stopped:
						b.kill()
					case tries:
						b.mu.Lock()
						b.mute = b.began
						b.mu.Unlock()
					}
					b.agentSays(c.agent != stopped, c.controller && c.door && c.agent == runs)
					o := b.optionsOf(b.program(next))
					o.Terminal = false
					if through {
						b.inASession(o)
					} else {
						Install(t.Context(), o)
					}
					want := next
					if c.ends == back {
						want = goodAgent
					}
					if is, _ := os.ReadFile(b.target()); string(is) != want || !b.works() {
						t.Errorf("the program is %q, runs: %v\n%s", is, b.works(), b.text())
					}
					if through {
						return // nobody has heard more
					}
					b.hasNot("is in place and connected")
					switch c.ends {
					case kept:
						b.has("Updated: ", "Checked again: agent runs, controller takes its reports.")
					case unsure:
						b.has("Updated: ", "The new version runs. Nobody can tell yet whether it gets a connection: ", ". The one before had none either, so the new one stays.\n", "Not right yet: ")
					case back:
						b.has("The agent was not installed: the door has not let the new version in within 0.7 s: ", ". The one before is back, and runs\n")
					}
				})
			}
		}
	}
}

// goesDown takes the controller or the door away. The agents say it as they do it outside of a test.
func (b *bench) goesDown(d *fakeDoor, controller, door bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !controller {
		b.keeps = "the door says: the controller does not answer. Try again later"
	}
	if !door {
		b.keeps = "cannot connect to " + d.address + ": connection refused"
		d.close()
	}
}

// agentSays waits until the status is that of now.
func (b *bench) agentSays(works, up bool) {
	b.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if st, is := (&setup{Options: b.optionsOf("")}).status(); is == works && (st != nil && st.State == host.Up) == up {
			return
		}
		if time.Now().After(end) {
			b.Fatal("the agent does not say it")
		}
	}
}

// inASession installs from a session that goes through the agent: it ends with it, and nothing in it gets to do anything any more. Then the unit
// of the update, if there is one, goes on to its end.
func (b *bench) inASession(o Options) {
	var cut atomic.Bool
	b.event = func(line string, command bool) {
		if command && strings.HasSuffix(line, " stop dmc-agent.service") {
			cut.Store(true)
		}
	}
	o.System.Run = func(ctx context.Context, name string, args ...string) (string, error) {
		out, err := b.run(ctx, name, args...)
		if cut.Load() {
			runtime.Goexit()
		}
		return out, err
	}
	over := make(chan struct{})
	go func() {
		defer close(over)
		Install(b.Context(), o)
	}()
	<-over
	if !cut.Load() {
		b.Errorf("the session was not cut:\n%s", b.text())
	}
	b.updateEnds()
	b.event = nil
}

// Nobody changes the version in a repair, so there is nothing that the door could say about it.
func TestARepairWhateverIsDown(t *testing.T) {
	for _, through := range []bool{false, true} {
		for _, door := range []bool{false, true} {
			t.Run(fmt.Sprintf("through=%v door=%v", through, door), func(t *testing.T) {
				if through && onWindows() {
					t.Skip("there it is refused")
				}
				b, d := newBench(t), newDoor(t)
				o := b.installed(d, nil)
				right := b.service()
				b.goesDown(d, false, door)
				b.agentSays(true, false)
				b.spoil()
				if o.Terminal = false; through {
					b.inASession(o)
				} else {
					Install(t.Context(), o)
					b.has("Repaired: ")
				}
				if b.hasNot("The one before had none"); b.service() != right || !b.works() {
					t.Errorf("runs: %v, its service is\n%s\n%s", b.works(), b.service(), b.text())
				}
			})
		}
	}
}

// A door that says the same to both versions says nothing about the new one.
func TestADoorThatSaysNoToBoth(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	b.mu.Lock()
	b.keeps = "what answers at " + d.address + " is no dmc door: it speaks of something else"
	b.mu.Unlock()
	b.agentSays(true, false)
	o := b.optionsOf(b.program(otherAgent))
	o.Terminal = false
	b.ends(Away, o)
	b.has("Updated: ", "The new version runs. Nobody can tell yet whether it gets a connection: what answers at "+d.address+" is no dmc door: it speaks of something else. The one before had none either")
	if is, _ := os.ReadFile(b.target()); string(is) != otherAgent || !b.works() {
		t.Errorf("the program is %q, runs: %v", is, b.works())
	}
}

// An agent whose connection has just come is about to be connected. A new version that gets no further than that is a bad one.
func TestAnUpdateWhileTheConnectionIsNew(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.waits = &Waits{Start: 300 * time.Millisecond, Door: 1500 * time.Millisecond, Server: time.Second}
	b.installed(d, nil)
	b.mu.Lock()
	b.keeps = host.First
	b.mu.Unlock()
	b.agentSays(true, false)
	o := b.optionsOf(b.program(otherAgent))
	o.Terminal = false
	b.ends(Away, o)
	b.has("The agent was not installed: the door has not let the new version in within 1.5 s: it is not connected: " + host.First + ". The one before is back, and runs\n")
	if is, _ := os.ReadFile(b.target()); string(is) != goodAgent || !b.works() {
		t.Errorf("the program is %q, runs: %v", is, b.works())
	}
}

// What an update takes for a sign that its version is understood is what the door and the way to it say.
func TestTheWordsThatSayNothingOfAVersion(t *testing.T) {
	door, err := os.ReadFile("../door/report.go")
	must(t, err)
	far, err := os.ReadFile("../far/far.go")
	must(t, err)
	all := `"the door says: ` + strings.Join(strings.Split(string(door)+string(far), `"`), `"the door says: `) + strings.ReplaceAll(string(far), `"`, "\n")
	for _, text := range ofNoVersion {
		if !strings.Contains(all, text) {
			t.Errorf("nobody says %q any more", text)
		}
	}
}

// Before the wait it is said what is waited for, and how long: a window that stands still is closed.
func TestTheWaitIsSaidBefore(t *testing.T) {
	const what = "Waiting until the door lets %s in, for 3 min at most. When it does not, the one before comes back."
	for name, c := range map[string]struct {
		change func(b *bench)
		says   string
	}{
		"an update":  {func(b *bench) { b.program(otherAgent) }, fmt.Sprintf(what, "the new version")},
		"a repair":   {(*bench).spoil, fmt.Sprintf(what, "the repaired agent")},
		"a stop":     {func(b *bench) { b.kill(); b.program(otherAgent) }, fmt.Sprintf(what, "the new version")},
		"both ended": {(*bench).kill, ""},
	} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			o := b.installed(d, nil)
			o.Waits.Door = 3 * time.Minute
			b.waits, o.Terminal = &o.Waits, false
			c.change(b)
			want := c.says
			if apart := !onWindows() && (name == "an update" || name == "a repair"); apart {
				want = map[bool]string{true: "The repair", false: "The update"}[name == "a repair"] + " goes on by itself now, also when this session ends. " + want
			} else if want != "" {
				want += " Keep this window open."
			}
			started, inTime := false, false
			b.event = func(line string, command bool) {
				started = started || command && (strings.HasPrefix(line, "systemd-run ") || strings.HasSuffix(line, " stop dmc-agent.service") || strings.Contains(line, "/end /tn dmc-agent"))
				inTime = inTime || line == want && (onWindows() || !started || name == "a stop")
			}
			b.ends(unasked(), o)
			b.event = nil
			if want == "" {
				b.hasNot("Waiting")
			} else if !inTime || strings.Count(b.text(), "Waiting") != 1 {
				t.Errorf("it does not say %q in time and once:\n%s", want, b.text())
			}
		})
	}
}
