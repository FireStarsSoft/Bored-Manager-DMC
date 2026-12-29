package agentcli

import (
	"fmt"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
)

// offered says that the door has a newer version, and how far its file is.
func (p *program) offered(s *host.Status, now time.Time) {
	switch l, o := s.Loads, s.Offer; {
	case l != nil && s.Update != nil && (l.Held || l.Why == ""): // renewing says so
	case l != nil && l.Held:
		p.say("dmc-agent %s does not take the place of %s: %s.", l.Version, s.Version, l.Why)
	case l != nil && l.Why == "":
		p.say("dmc-agent %s is on its way from the door.", l.Version)
	case l != nil:
		next := "It is tried again now."
		if l.Next != nil {
			next = fmt.Sprintf("The next try is at %s.", host.Until(*l.Next, now))
		}
		p.say("dmc-agent %s has not come from the door yet: %s. %s", l.Version, l.Why, next)
	case o == nil || o.Agreed:
	case o.Broken:
		p.say("The door has dmc-agent %s, which did not work here before. To try it once more: %s update %s", o.Version, p.typed(), o.Version)
	default:
		p.say("The door has dmc-agent %s, and this is %s. To put it in its place when no job runs here: %s update", o.Version, s.Version, p.typed())
	}
}
