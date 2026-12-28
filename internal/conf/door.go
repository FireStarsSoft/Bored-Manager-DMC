package conf

import (
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
)

// Door is door.toml, on the controller only: where agents of the network come in.
//
//	listen = "192.0.2.10:7443"   # the address of this computer in that network, in numbers
type Door struct {
	Listen string // agents are told the same address, so it is never one for every network
}

// LoadDoor reads the file at path.
func LoadDoor(path string) (*Door, error) {
	t, err := open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf(`%w
Write into that file where agents of the network connect to, for example:
listen = "192.0.2.10:7443"`, err)
	}
	if err != nil {
		return nil, err
	}
	t.only("listen")
	text := t.text("listen")
	a, err := netip.ParseAddrPort(text)
	switch {
	case text == "":
		t.fail("listen", `missing: the address of this computer in the network and a port, such as "192.0.2.10:7443"`)
	case err != nil || a.Port() == 0 || a.Addr().Zone() != "": // a zone is the name of a network card, which means nothing on another machine
		t.fail("listen", `%q is not an address in numbers with a port, such as "192.0.2.10:7443"`, text)
	case a.Addr().IsUnspecified():
		t.fail("listen", "%s means every network of this computer. Name the address that the agents connect to", a.Addr())
	}
	if *t.file.err != nil {
		return nil, *t.file.err
	}
	return &Door{Listen: a.String()}, nil
}
