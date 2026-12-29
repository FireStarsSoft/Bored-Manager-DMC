package door

import (
	"context"
	"crypto/tls"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// code is the newest join code. There is one at a time.
type code struct {
	hash    string // of its secret, see pin.Secret.Hash
	machine string
	until   time.Time
	checks  int  // so many were answered, see Limits.Checks
	used    bool // it lets nobody in any more. It stays here until its time is over, so that who comes second with it hears that
}

// invites says whether strangers may show a code now, also one that was used.
func (d *Door) invites() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.code != nil && time.Now().Before(d.code.until)
}

// opens returns the code that this secret belongs to, or says why it does nothing for this key. What is wrong with a secret is not said: a
// stranger could learn from it which codes there have been. Only who has the secret of one that was used hears of it, and gets that code
// too. The caller has mu.
func (d *Door) opens(secret string, who pin.Fingerprint) (c code, why string) {
	s, err := pin.ParseSecret(secret)
	if err != nil {
		return code{}, err.Error()
	}
	if d.code != nil {
		c = *d.code
	}
	if !time.Now().Before(c.until) || s.Hash() != c.hash {
		return code{}, "this code is not valid. It was used, or its time is over, or there is a newer one. Ask the owner of the controller for a new code"
	}
	if c.used {
		return c, "this code was used. If that was not you, somebody else has joined in your place: ask the owner of the controller to remove the machine, and for a new code"
	}
	if m := d.pins.machine(who); m != "" && m != c.machine {
		return code{}, fmt.Sprintf("this computer has the key of %s, and the code is for %s. Remove %s first; or, when the disk was copied from there, remove the key file on this computer", m, c.machine, m)
	}
	return c, ""
}

// check says what a code is good for, and leaves it open. To see whether the controller answers, each check opens a connection to it and
// closes it again. The controller logs that as a connection that it has refused, because nobody has said who he is. So Limits.Checks ends it.
func (d *Door) check(ctx context.Context, g *guest, t *tls.Conn, who pin.Fingerprint, ask wire.DoorAsk) outcome {
	d.mu.Lock()
	c, why := d.opens(ask.Secret, who)
	switch {
	case why != "":
	case c.checks >= d.o.Limits.Checks:
		why = fmt.Sprintf("this code was checked %d times, and the door says no more about it. Nobody has joined with it. Ask the owner of the controller for a new code", c.checks)
		c.machine = "" // it was not used for that
	default:
		d.code.checks++
	}
	d.mu.Unlock()
	if why != "" {
		g.finish(t, wire.DoorAnswer{Why: why, Used: c.machine})
		return refused
	}
	soon, stop := context.WithTimeout(ctx, d.o.Limits.Handshake)
	defer stop()
	conn, err := d.enter(soon, c.machine)
	if err == nil {
		conn.Close()
	}
	d.letIn()
	g.finish(t, wire.DoorCheck{
		DoorAnswer: wire.DoorAnswer{OK: true, Machine: c.machine},
		LeftS:      int64(time.Until(c.until) / time.Second), Version: d.o.Version, Now: time.Now().UTC(), Controller: err == nil,
	})
	return entered
}

// mostUser is far above what an account is called.
const mostUser = 256

// join makes the key of this connection that of the machine for which the code is. The handshake is over, so the key is proven.
func (d *Door) join(g *guest, t *tls.Conn, who pin.Fingerprint, ask wire.DoorAsk) outcome {
	// The name will stand in the ssh configuration of the owner, where another line would be another order.
	if ask.User == "" || len(ask.User) > mostUser || strings.ContainsFunc(ask.User, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return g.refuse(t, "the name of the account for jobs is missing, is too long or has characters that cannot be shown")
	}
	machine, why := d.take(who, ask)
	if why != "" {
		return g.refuse(t, why)
	}
	d.letIn()
	g.finish(t, wire.DoorAnswer{OK: true, Machine: machine})
	return entered
}

// take uses the code up, first of all, so that nobody else gets in with it, whatever happens then. When it returns, the key is on the
// disk and nothing goes on that came in with the one before.
func (d *Door) take(who pin.Fingerprint, ask wire.DoorAsk) (machine, why string) {
	d.change.Lock()
	defer d.change.Unlock()
	d.mu.Lock()
	c, why := d.opens(ask.Secret, who)
	if why == "" {
		d.code.used = true
	}
	d.mu.Unlock()
	if why != "" {
		return "", why
	}
	again := d.pins.machine(who) == c.machine // a repair: what this agent carries now goes on
	if err := d.pins.set(c.machine, who, ask.User, time.Now()); err != nil {
		d.o.Log("cannot write down that " + c.machine + " has joined: " + err.Error())
		return "", "the door could not write down the new key. The code is used up: ask the owner of the controller for a new one"
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !again {
		d.cut(c.machine, arrival{why: c.machine + " joins again just now, with a new key. Try again in a moment", lacks: LacksAgent})
	}
	return c.machine, ""
}
