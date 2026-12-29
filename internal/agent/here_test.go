package agent

import (
	"reflect"
	"testing"
	"testing/synctest"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// What the controller says of this computer stays until it says something else, also while it cannot be reached. A controller that does not
// say it clears it: it may be another one than before.
func TestWhatTheControllerSaysOfHere(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		paused := []wire.Here{{Machine: "linux-1", ID: "m3", Closed: "paused"}}
		var says []wire.Here
		d.link.answer = func(string, any) (wire.Answer, error) { return wire.Answer{Here: says}, nil }
		here := func(what string, want []wire.Here) {
			t.Helper()
			if got := d.shown[len(d.shown)-1].Here; !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %+v, want %+v", what, got, want)
			}
		}
		says = paused
		d.start()
		pass(1)
		here("the first report", paused)
		says = nil
		pass(2)
		here("nothing new", paused)
		says = []wire.Here{{Machine: "linux-1", ID: "m3"}}
		pass(1)
		here("it is open", says)
		says = nil
		d.link.state = link.State{}
		pass(2)
		here("without a connection", []wire.Here{{Machine: "linux-1", ID: "m3"}})

		d.start() // over a new connection
		here("before the first answer", []wire.Here{{Machine: "linux-1", ID: "m3"}})
		pass(1)
		here("an older controller", nil)

		says, d.link.answer = paused, func(string, any) (wire.Answer, error) { return wire.Answer{Code: 2, Reason: "no", Here: says}, nil }
		pass(1)
		here("a report that was not used", paused)
		synctest.Wait()
	})
}

// Each answer to a report says anew whether the door has a newer program. One that does not say it ends the offer: the file may be gone, or
// the controller an older one.
func TestAnOfferLastsAsLongAsItIsSaid(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		var says *wire.Offer
		code := 0
		d.link.answer = func(string, any) (wire.Answer, error) { return wire.Answer{Code: code, Offer: says}, nil }
		offer := func(what string, want *wire.Offer) {
			t.Helper()
			if got := d.shown[len(d.shown)-1].Offer; !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %+v, want %+v", what, got, want)
			}
		}
		first, next := &wire.Offer{Version: "0.4.0", Size: 5, Sum: "a"}, &wire.Offer{Version: "0.4.0", Size: 5, Sum: "b"}
		says = first
		d.start()
		pass(1)
		offer("the first report", first)
		says = next
		pass(1)
		offer("another file", next)
		code = 2
		pass(1)
		offer("a report that was not used", next)
		says = nil
		pass(1)
		offer("none any more", nil)
		synctest.Wait()
	})
}
