package wire

import (
	"fmt"
	"strings"
	"testing"
)

// Nobody can ask for more than some single computers: not for everybody, and not for a network.
func TestWhoMayComeDirectly(t *testing.T) {
	eight := strings.Split("192.0.2.1 192.0.2.2 192.0.2.3 192.0.2.4 192.0.2.5 192.0.2.6 192.0.2.7 192.0.2.8", " ")
	if got, err := Comers(eight); err != nil || len(got) != 8 || got[7].String() != "192.0.2.8" {
		t.Errorf("eight: %v, %v", got, err)
	}
	for _, from := range [][]string{nil, {}, append(eight, "192.0.2.9"), {"192.0.2.5", ""}, {"0.0.0.0"}, {"255.255.255.255"}, {"224.0.0.1"}, {"192.0.2.0/24"}, {"192.0.2.5:22"},
		{"2001:db8::5"}, {"::ffff:192.0.2.5"}, {"::"}, {"win-1"}, {"192.0.2.5 "}, {"192.0.2.5,192.0.2.6"}, {"192.0.2.05"}} {
		if got, err := Comers(from); err == nil {
			t.Errorf("%q: %v", from, got)
		}
	}
}

func TestWhereAnAgentListens(t *testing.T) {
	if p, err := Place("192.0.2.7:7444"); err != nil || fmt.Sprint(p.Addr(), p.Port()) != "192.0.2.7 7444" {
		t.Error(p, err)
	}
	for _, at := range []string{"", "192.0.2.7", "192.0.2.7:0", "192.0.2.7:70000", "0.0.0.0:7444", "win-2:7444", "[2001:db8::7]:7444", "-oProxyCommand=x:22", "192.0.2.7:7444 x"} {
		if p, err := Place(at); err == nil {
			t.Errorf("%q: %v", at, p)
		}
	}
}
