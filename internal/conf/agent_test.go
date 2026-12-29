package conf

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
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
		{text: joined + "ssh_port = 7422\ndirect_port = 7444"},
		{text: joined + "direct_port = 0", want: "direct_port: expected a number from 1024 to 65535, found 0", skipped: []string{"agent.toml: direct_port: expected a number from 1024 to 65535, found 0"}},
		{text: `address = "192.0.2.10:7443"`, want: "machine: missing: the name of this computer in the configuration of the controller", watched: "the same"},
		{text: strings.Replace(joined, "192.0.2.10:7443", "192.0.2.10", 1), want: `address: "192.0.2.10" is not the address of a door, such as "192.0.2.10:7443"`, watched: "the same"},
		{text: "machine = \"win-2\"\naddress = \"lab-1:7443\"", want: "door: missing: the fingerprint of the door. dmc-agent connect writes it", watched: "the same"},
		{text: strings.Replace(joined, print1, "sha256:11", 1), want: "door: a fingerprint is sha256: and 64 digits 0-9 a-f", watched: "the same"},
		{text: joined + "machine_ = 1", want: "machine_: unknown key; did you mean machine?", skipped: []string{"machine_"}},
		{text: joined + "job_suspend_after = \"0\"\njob_end_after = \"never\""},
		{text: joined + "job_end_after = \"0\"", want: `job_end_after: "0" would end a job in the moment in which it is suspended. Write a time such as "24h", or "never"`,
			skipped: []string{`agent.toml: job_end_after: "0" would end a job in the moment in which it is suspended. Write a time such as "24h", or "never"`}},
		{text: joined + "job_later = \"30m\"\n[[later]]\nname = \"d\"\n[[later]]\nname = \"e\"", want: "job_later: unknown key", skipped: []string{"job_later", "later"}},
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
	if err := os.WriteFile(path, []byte("speed_gb_per_day = 0\nssh_port = 7422\ndirect_port = 7444\ndistro = \"Debian\"\njob_suspend_after = \"0\"\njob_end_after = \"never\""), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := LoadOwnAgent(path)
	if err != nil {
		t.Fatal(err)
	}
	a.Drives = []Drive{{Name: "d", Folder: whole("jobs \u1ea5"), Kind: "nvme"}, {Name: "e", Folder: whole("")}}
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
	if err != nil || !reflect.DeepEqual(got, a) || *got.Speed != 0 || *got.SSHPort != 7422 || *got.Direct != 7444 || got.Reads("home").Distro != "Debian" || !reflect.DeepEqual(got.Drives, a.Drives) || len(a.Drives) != 2 || got.SuspendAfter != "0" || got.EndAfter != "never" {
		t.Errorf("%+v, %v\nwant %+v", got, err, a)
	}
	if i, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && i.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", i.Mode(), err)
	}
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 1 {
		t.Errorf("%v are left beside it", left)
	}
}

// whole is a path from the root of a drive.
func whole(name string) string { return filepath.Join(root(), name) }

func TestDrives(t *testing.T) {
	// drive writes an entry with single quotes: a path of Windows has no other form that is easy to read.
	drive := func(name, folder, more string) string {
		return fmt.Sprintf("[[drive]]\nname = '%s'\nfolder = '%s'\n%s\n", name, folder, more)
	}
	d, e := Drive{Name: "d", Folder: whole("jobs"), Kind: "nvme"}, Drive{Name: "my_e-2", Folder: whole("other")}
	good, last := drive("d", whole("jobs"), `kind = "nvme"`), drive("my_e-2", whole("other"), "")
	many, sixteen := "", []Drive(nil)
	for i := range MostDrives + 2 {
		many += drive(fmt.Sprint("n", i), whole("jobs"), "")
		if i < MostDrives {
			sixteen = append(sixteen, Drive{Name: fmt.Sprint("n", i), Folder: whole("jobs")})
		}
	}
	for _, c := range []struct {
		text    string
		want    string  // of a typed command
		uses    []Drive // what an agent at work uses all the same
		skipped string  // empty: agent.toml, and then as want
	}{
		{"", "", nil, ""},
		{good + last, "", []Drive{d, e}, ""},
		{drive("d", whole("x")+string(filepath.Separator)+".."+string(filepath.Separator)+"jobs"+string(filepath.Separator), `kind = "nvme"`), "", []Drive{d}, ""},
		{last + good, "", []Drive{e, d}, ""},
		{good + drive("d", whole("other"), "") + last, `drive: number 2: name: "d" is the name of another one already`, []Drive{d, e}, ""},
		{good + drive("ssd", whole("other"), "") + last, `drive: number 2: name: "ssd" is a kind of drive, so it cannot be the name of one`, []Drive{d, e}, ""},
		{drive("nvme", whole("other"), ""), `drive: number 1: name: "nvme" is a kind of drive, so it cannot be the name of one`, []Drive{}, ""},
		{drive("hdd", whole("other"), ""), `drive: number 1: name: "hdd" is a kind of drive, so it cannot be the name of one`, []Drive{}, ""},
		{drive("D", whole("other"), "") + last, `drive: number 1: name: "D" is no name for a drive: 1 to 16 small letters, digits, _ and -, with a letter or a digit first`, []Drive{e}, ""},
		{good + "[[drive]]\nfolder = '" + whole("x") + "'", `drive: number 2: name: "" is no name for a drive: 1 to 16 small letters, digits, _ and -, with a letter or a digit first`, []Drive{d}, ""},
		{good + drive("x", whole("x"), `kind = "tape"`), `drive: number 2: kind: "tape" is not known. Write nvme, ssd or hdd, or leave the line out`, []Drive{d}, ""},
		{good + drive("x", whole("x"), `kind = "SSD"`), `drive: number 2: kind: "SSD" is not known. Write nvme, ssd or hdd, or leave the line out`, []Drive{d}, ""},
		{good + drive("x", "jobs", ""), `drive: number 2: folder: "jobs" is not a whole path, such as `, []Drive{d}, ""},
		{good + "[[drive]]\nname = \"x\"", `drive: number 2: folder: "" is not a whole path, such as `, []Drive{d}, ""},
		{good + "[[drive]]\nname = 7", `drive: number 2: name: expected text in quotes, found the number 7`, []Drive{d}, ""},
		{last + drive("d", whole("jobs"), "kind = \"nvme\"\nfolders = 1"), `drive: number 2: folders: unknown key; did you mean folder?`, []Drive{e, d}, "folders of number 2 in drive"},
		{good + "[[drive]]\nname = \"x\"\nfolder = \"D:\\temp\"", `drive: number 2: folder: "D:\temp" has a character that no path has. Write a path of Windows in single quotes, such as 'D:\dmc-jobs'`, []Drive{d}, ""},
		{many, fmt.Sprintf("drive: there are %d, and at most %d can be used", MostDrives+2, MostDrives), sixteen, ""},
		{"[drive]\nname = \"d\"", "drive: expected entries that begin with [[drive]], found a table", []Drive{}, ""},
		{"drive = \"d\"", "drive: expected entries that begin with [[drive]], found the text \"d\"", []Drive{}, ""},
	} {
		path := write(t, c.text)
		got, err := LoadOwnAgent(path)
		if c.want == "" && (err != nil || !reflect.DeepEqual(got.Drives, c.uses)) || c.want != "" && (err == nil || !strings.HasPrefix(err.Error(), path+": "+c.want)) {
			t.Errorf("%s\ngot  %+v, %v\nwant %s", c.text, got, err, c.want)
		}
		got, err = WatchOwnAgent(path)
		if err != nil {
			t.Errorf("%s\nthe agent at work: %v", c.text, err)
			continue
		}
		if c.skipped == "" && c.want != "" {
			c.skipped = "agent.toml: " + c.want
		}
		if !reflect.DeepEqual(got.Drives, c.uses) || len(got.Skipped) > 1 || !strings.HasPrefix(strings.Join(got.Skipped, ""), c.skipped) || c.skipped == "" && got.Skipped != nil {
			t.Errorf("%s\nthe agent at work uses %+v, and skips %q\nwant %+v, and %q", c.text, got.Drives, got.Skipped, c.uses, c.skipped)
		}
	}
}

// A path of Windows in double quotes is no TOML, and then nothing of the file can be used.
func TestAPathInDoubleQuotes(t *testing.T) {
	for _, folder := range []string{`D:\dmc-jobs`, `D:\Utility`, `D:\xyz`} {
		path := write(t, "[[drive]]\nname = \"d\"\nfolder = \""+folder+"\"\n")
		for _, read := range []func(string) (*OwnAgent, error){LoadOwnAgent, WatchOwnAgent} {
			if _, err := read(path); err == nil || !strings.Contains(err.Error(), "line 3") || !strings.HasSuffix(err.Error(), `. Write a path of Windows in single quotes, such as 'D:\dmc-jobs'`) {
				t.Errorf("%s: %v", folder, err)
			}
		}
	}
	if _, err := LoadOwnAgent(write(t, "machine = ")); err == nil || strings.Contains(err.Error(), "single quotes") {
		t.Errorf("another mistake: %v", err)
	}
}

func TestWhichDrivesAreRead(t *testing.T) {
	home := whole(filepath.Join("users", "anna"))
	name := map[bool]string{true: "c", false: "home"}[runtime.GOOS == "windows"]
	a := &OwnAgent{}
	if got, want := a.Reads(home), (Agent{Distro: "docker-desktop", Drives: []Drive{{Name: name, Folder: home, Home: true}}}); !reflect.DeepEqual(got, want) {
		t.Errorf("without an entry: %+v, want %+v", got, want)
	}
	if long := `\\?\` + home; runtime.GOOS == "windows" { // another form of the same folder
		if got := a.Reads(long).Drives; len(got) != 1 || got[0].Name != "home" || got[0].Folder != long {
			t.Errorf("%s: %+v", long, got)
		}
	}
	a.Drives = []Drive{}
	if got := a.Reads(home).Drives; got == nil || len(got) != 0 {
		t.Errorf("entries that cannot be used: %+v", got)
	}
	a.Drives = []Drive{{Name: "d", Folder: whole("jobs")}, {Name: "home", Folder: filepath.Join(home, "dmc-jobs"), Kind: "ssd"}, {Name: "x", Folder: home + "-2"}}
	if got := a.Reads(home).Drives; len(got) != 3 || got[0].Home || !got[1].Home || got[1].Kind != "ssd" || got[2].Home {
		t.Errorf("%+v", got)
	}
	if a.Drives[1].Home {
		t.Error("what stands in the file has changed")
	}
}
