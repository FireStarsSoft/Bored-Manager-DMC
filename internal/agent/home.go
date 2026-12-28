package agent

import (
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// homeEvery is how often the name and the addresses of the computer are looked up. They change seldom.
const homeEvery = time.Minute

// home keeps what the computer is called and where it is reached.
type home struct {
	at   time.Time
	last wire.Computer
}

// get returns a new copy: it is written on a line while the next round goes on.
func (h *home) get(look func() wire.Computer, now time.Time) *wire.Computer {
	if h.at.IsZero() || now.Sub(h.at) >= homeEvery {
		h.last, h.at = look(), now
	}
	c := h.last
	return &c
}

// computer asks the system. What it does not say is left empty: it is only shown.
func computer() wire.Computer {
	c := wire.Computer{Addresses: []string{}}
	c.Host, _ = os.Hostname()
	cards, _ := net.Interfaces()
	for _, card := range cards {
		if card.Flags&net.FlagUp == 0 || card.Flags&net.FlagLoopback != 0 || bridge(card.Name) {
			continue
		}
		list, _ := card.Addrs()
		for _, a := range list {
			if text := reachable(a); text != "" && len(c.Addresses) < wire.MostAddresses && !slices.Contains(c.Addresses, text) {
				c.Addresses = append(c.Addresses, text)
			}
		}
	}
	return c
}

// bridge tells whether a network card is one that Docker, libvirt or Hyper-V makes for what runs inside the computer.
func bridge(name string) bool {
	return slices.ContainsFunc([]string{"docker", "br-", "veth", "virbr", "vEthernet ("}, func(p string) bool { return strings.HasPrefix(name, p) })
}

// reachable returns an IPv4 address that other machines may know the computer by, or nothing.
func reachable(a net.Addr) string {
	p, err := netip.ParsePrefix(a.String())
	ip := p.Addr().Unmap()
	if err != nil || !ip.Is4() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return ""
	}
	return ip.String()
}
