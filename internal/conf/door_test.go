package conf

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoor(t *testing.T) {
	for _, c := range []struct{ text, listen, want string }{
		{`listen = "192.0.2.10:7443"`, "192.0.2.10:7443", ""},
		{`listen = "[2001:DB8:0::10]:7443"`, "[2001:db8::10]:7443", ""}, // as the address stands in what an agent gets
		{``, "", `listen: missing: the address of this computer in the network and a port, such as "192.0.2.10:7443"`},
		{`listen = 7443`, "", `listen: expected text in quotes, found the number 7443`},
		{`listen = ":7443"`, "", `listen: ":7443" is not an address in numbers with a port, such as "192.0.2.10:7443"`},
		{`listen = "lab-1:7443"`, "", `listen: "lab-1:7443" is not an address in numbers with a port, such as "192.0.2.10:7443"`},
		{`listen = "192.0.2.10"`, "", `listen: "192.0.2.10" is not an address in numbers with a port, such as "192.0.2.10:7443"`},
		{`listen = "192.0.2.10:0"`, "", `listen: "192.0.2.10:0" is not an address in numbers with a port, such as "192.0.2.10:7443"`},
		{`listen = "[fe80::1%eth0]:7443"`, "", `listen: "[fe80::1%eth0]:7443" is not an address in numbers with a port, such as "192.0.2.10:7443"`},
		{`listen = "0.0.0.0:7443"`, "", `listen: 0.0.0.0 means every network of this computer. Name the address that the agents connect to`},
		{`listen = "[::]:7443"`, "", `listen: :: means every network of this computer. Name the address that the agents connect to`},
		{"listen = \"192.0.2.10:7443\"\nlisen = 1", "", `lisen: unknown key; did you mean listen?`},
	} {
		path := write(t, c.text)
		got, err := LoadDoor(path)
		switch {
		case c.want == "" && (err != nil || got.Listen != c.listen):
			t.Errorf("%s: %+v, %v", c.text, got, err)
		case c.want != "" && (got != nil || err == nil || err.Error() != path+": "+c.want):
			t.Errorf("%s\ngot  %v\nwant %s", c.text, err, c.want)
		}
	}

	path := filepath.Join(t.TempDir(), "door.toml")
	_, err := LoadDoor(path)
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), path) {
		t.Fatalf("no file: %v", err)
	}
	// The example in the error is a file that works.
	_, example, _ := strings.Cut(err.Error(), "for example:\n")
	if err := os.WriteFile(path, []byte(example), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := LoadDoor(path); err != nil || c.Listen != "192.0.2.10:7443" {
		t.Errorf("%+v, %v from %q", c, err, example)
	}
}
