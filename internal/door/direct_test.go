package door

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

const directTo = `{"want":"direct","machine":"win-2","from":["192.0.2.5","192.0.2.6"]}` + "\n"

// asked returns the last of so many calls for a direct connection that an agent has got.
func (d *desk) asked(stand *peer, n int) (l wire.DoorLine) {
	d.Helper()
	many := 0
	for line := range strings.Lines(stand.text()) {
		var one wire.DoorLine
		if err := json.Unmarshal([]byte(line), &one); err != nil {
			d.Fatal(err)
		}
		if one.Do == wire.DoDirect {
			many, l = many+1, one
		}
	}
	if many != n || len(l.Token) < 22 || !reflect.DeepEqual(l.From, []string{"192.0.2.5", "192.0.2.6"}) {
		d.Fatalf("%d calls, want %d; the last: %+v", many, n, l)
	}
	return l
}

func TestDirect(t *testing.T) {
	work(t, nil, func(d *desk) {
		if a := d.answers(directTo); a.OK || !strings.Contains(a.Why, "no agent of win-2 waits") || a.Lacks != LacksAgent {
			t.Errorf("without an agent: %+v", a)
		}
		stand, other := d.signIn(d.agents["win-2"], wantStand), d.signIn(d.agents["linux-2"], wantStand)
		owner := d.ask(directTo)
		at := `{"at":"192.0.2.7:7444","token":"` + d.asked(stand, 1).Token + `"}` + "\n"
		other.say(at)                                                  // another agent cannot answer for this one
		stand.say(`{"at":"192.0.2.9:7444","token":"invented"}` + "\n") // nor this one without its token
		if got := owner.text(); got != "" {
			t.Fatalf("the owner has got %q", got)
		}
		stand.say(at)
		time.Sleep(lastWords)
		var a Answer
		if d.one(owner, &a); !a.OK || a.At != "192.0.2.7:7444" || !owner.ended() {
			t.Errorf("%+v", a)
		}
		stand.say(at) // twice does no harm

		for says, want := range map[string]string{
			`"no":"` + wire.NoDirect + `"`:                               "win-2 says: " + wire.NoDirect,
			`"no":"` + wire.NoIdea + `does not know what \"direct\" is"`: `the agent there is too old. win-2 says: ` + wire.NoIdea + `does not know what "direct" is`,
			`"at":"0.0.0.0:7444"`:                                        "the agent does not say in a way that can be read where it listens",
			`"at":"-oProxyCommand=x:1"`:                                  "the agent does not say in a way that can be read where it listens",
		} {
			owner := d.ask(directTo)
			n := strings.Count(stand.text(), `"direct"`)
			stand.say(`{` + says + `,"token":"` + d.asked(stand, n).Token + `"}` + "\n")
			time.Sleep(lastWords)
			var a Answer
			if d.one(owner, &a); a.OK || a.Why != want || a.At != "" {
				t.Errorf("%s: %+v", says, a)
			}
		}

		// An agent that is silent.
		began := time.Now()
		owner = d.ask(directTo)
		d.asked(stand, 6)
		stand.say(ping)
		<-owner.over
		if took := owner.at.Sub(began); took < 10*time.Second || took > 11*time.Second {
			t.Errorf("the owner waits %s", took)
		}
		if n := d.machines["win-2"].calls; len(n) != 0 {
			t.Errorf("%d calls are left", len(n))
		}
		if stand.ended() {
			t.Error("the waiting path was cut")
		}
	})
}

// The addresses are looked at here too: an agent that does not look would let everybody in.
func TestDirectForNobodyInParticular(t *testing.T) {
	work(t, nil, func(d *desk) {
		stand := d.signIn(d.agents["win-2"], wantStand)
		for _, from := range []string{`[]`, `null`, `["0.0.0.0"]`, `["192.0.2.0/24"]`, `["2001:db8::5"]`, `["1.1.1.1","1.1.1.2","1.1.1.3","1.1.1.4","1.1.1.5","1.1.1.6","1.1.1.7","1.1.1.8","1.1.1.9"]`} {
			if a := d.answers(`{"want":"direct","machine":"win-2","from":` + from + `}` + "\n"); a.OK || a.At != "" || a.Why == "" {
				t.Errorf("%s: %+v", from, a)
			}
		}
		if got := stand.text(); strings.Contains(got, "direct") {
			t.Errorf("the agent was asked: %q", got)
		}
	})
}

// The token of such a call opens no way through the door, and an agent has no way to ask: whatever it wants with its key, this it cannot.
func TestADirectCallIsNoCarry(t *testing.T) {
	work(t, nil, func(d *desk) {
		stand := d.signIn(d.agents["win-2"], wantStand)
		d.ask(directTo)
		token := d.asked(stand, 1).Token
		d.signIn(d.agents["win-2"], wantCarry(token)).refused("token")
		d.signIn(d.agents["win-2"], `{"want":"direct","token":"`+token+`"}`+"\n").refused("")
		d.signIn(d.agents["linux-2"], directTo).refused("")
		stand.say(`{"do":"direct","machine":"linux-2","from":["192.0.2.5"]}` + "\n")
		owner := d.ask(carryTo("win-2"))
		stand.say(`{"at":"192.0.2.7:7444","token":"` + lastToken(stand) + `"}` + "\n") // it answers one question with the words for the other
		if got := owner.text(); got != "" {
			t.Errorf("the owner has got %q", got)
		}
	})
}

func lastToken(stand *peer) string {
	text := stand.text()
	_, after, _ := strings.Cut(text[strings.LastIndex(text, `"token":"`):], `:"`)
	token, _, _ := strings.Cut(after, `"`)
	return token
}
