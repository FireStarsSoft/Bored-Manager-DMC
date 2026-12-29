package controller

import (
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// offer is what an older agent hears of the one at the door. That one has the version of this controller: whoever puts a new controller in its
// place puts both files beside the door too. When somebody has forgotten that, the agent finds it out before it changes anything. It is said
// with every answer: when an agent does not hear it any more, a yes to it ends there.
func (c *Controller) offer(k *conn) *wire.Offer {
	i := c.node(k.gate.Machine)
	if c.o.Program == nil || i < 0 || !view.Older(k.hello.Version, c.o.Version) {
		return nil
	}
	o := &wire.Offer{Version: c.o.Version}
	if o.Size, o.Sum = c.o.Program(c.o.Conf.Kinds[i]); !o.Right() {
		return nil
	}
	return o
}
