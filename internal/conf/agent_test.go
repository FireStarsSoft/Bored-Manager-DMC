package conf

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
)

const (
	print1 = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	print2 = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	joined = "machine = \"win-2\"\naddress = \"192.0.2.10:7443\"\ndoor = [\"" + print1 + "\"]\n"
)

func TestOwnAgent(t *testing.T) {
	for _, c := range []struct {
		text    string
		want    string // the error of a typed command; empty: none
		watched string // that of an agent at work
		skipped []string
	}{
		{text: joined + "joined = \"" + print2 + "\"\ndistro = \"Debian\"\nspeed_gb_per_day = 0\nssh_port = 7422"},
		{text: ""}, {text: "ssh_port = 7422"}, // it has not joined
		{text: `address = "192.0.2.10:7443"`, want: "machine: missing: the name of this computer in the configuration of the controller", watched: "the same"},
		{text: strings.Replace(joined, "192.0.2.10:7443", "192.0.2.10", 1), want: `address: "192.0.2.10" is not the address of a door, such as "192.0.2.10:7443"`, watched: "the same"},
		{text: "machine = \"win-2\"\naddress = \"lab-1:7443\"", want: "door: missing: the fingerprint of the door. dmc-agent connect writes it", watched: "the same"},
		{text: strings.Replace(joined, print1, "sha256:11", 1), want: "door: a fingerprint is sha256: and 64 digits 0-9 a-f", watched: "the same"},
		{text: joined + "machine_ = 1", want: "machine_: unknown key; did you mean machine?", skipped: []string{"machine_"}},
		{text: joined + "job_suspend_after = \"30m\"\n[[drive]]\nname = \"d\"\n[[drive]]\nname = \"e\"", want: "job_suspend_after: unknown key", skipped: []string{"job_suspend_after", "drive"}},
		{text: joined + "joined = 1", want: "joined: expected text in quotes, found the number 1", skipped: []string{"agent.toml: joined: expected text in quotes, found the number 1"}},
		{text: joined + `ssh_port = "7422"`, want: `ssh_port: expected a whole number, found the text "7422"`, skipped: []string{`agent.toml: ssh_port: expected a whole number, found the text "7422"`}},
		{text: joined + "ssh_port = 0\ndistro = 1", want: `distro: expected text in quotes, found the number 1`,
			skipped: []string{"agent.toml: distro: expected text in quotes, found the number 1", "agent.toml: ssh_port: expected a number from 1 to 65535, found 0"}},
	} {
		path := write(t, c.text)
		if c.watched != "" {
			c.watched = c.want
		}
		for i, load := range []func(string) (*OwnAgent, error){LoadOwnAgent, WatchOwnAgent} {
			want := []string{c.want, c.watched}[i]
			got, err := load(path)
			switch {
			case want != "" && (err == nil || got != nil || err.Error() != path+": "+want):
				t.Errorf("%s\ngot  %v\nwant %s", c.text, err, want)
			case want == "" && err != nil:
				t.Errorf("%s\n%v", c.text, err)
			case want == "" && got.HasJoined() != strings.Contains(c.text, "win-2"):
				t.Errorf("%s\nit has joined: %v", c.text, got.HasJoined())
			case i == 1 && err == nil && !reflect.DeepEqual(got.Skipped, c.skipped):
				t.Errorf("%s\nskipped %q, want %q", c.text, got.Skipped, c.skipped)
			}
		}
	}
	if _, err := WatchOwnAgent(write(t, "machine = ")); err == nil {
		t.Error("a file that is no TOML")
	}
	if a, err := LoadOwnAgent(filepath.Join(t.TempDir(), "agent.toml")); err != nil || a.HasJoined() {
		t.Errorf("no file: %+v, %v", a, err)
	}
}

// What connect does not know the meaning of stays when it writes the file.
func TestSaveOwnAgent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dmc-agent", "agent.toml")
	a := &OwnAgent{}
	if err := a.Save(path); err != nil {
		t.Fatal(err)
	}
	if a, err := LoadOwnAgent(path); err != nil || a.HasJoined() {
		t.Errorf("an empty one: %+v, %v", a, err)
	}
	if err := os.WriteFile(path, []byte("speed_gb_per_day = 0\nssh_port = 7422\ndistro = \"Debian\""), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := LoadOwnAgent(path)
	if err != nil {
		t.Fatal(err)
	}
	a.Machine, a.Address, a.Joined = "win \"2\"/\u1ea5", "[2001:db8::10]:7443", print2
	for _, text := range []string{print1, print2} {
		f, err := pin.ParseFingerprint(text)
		if err != nil {
			t.Fatal(err)
		}
		a.Door = append(a.Door, f)
	}
	if err := a.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadOwnAgent(path)
	if err != nil || !reflect.DeepEqual(got, a) || *got.Speed != 0 || *got.SSHPort != 7422 || !reflect.DeepEqual(got.Reads("home"), Agent{Disk: "home", Distro: "Debian"}) {
		t.Errorf("%+v, %v\nwant %+v", got, err, a)
	}
	if i, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && i.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", i.Mode(), err)
	}
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 1 {
		t.Errorf("%v are left beside it", left)
	}
}
