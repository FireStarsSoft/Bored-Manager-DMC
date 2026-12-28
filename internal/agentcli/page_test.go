package agentcli

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/page"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// aConnector is that of win-2, whose home folder is one of the test.
func aConnector(t *testing.T) *connector {
	t.Helper()
	dir := t.TempDir()
	s := Usual()
	s.Self = []string{filepath.Join(dir, "dmc-agent.exe")}
	s.Place = func() (func(), error) { return func() {}, nil }
	return &connector{&program{Setup: s}, host.Files{Config: filepath.Join(dir, "agent.toml"), Key: filepath.Join(dir, "key"), Status: filepath.Join(dir, "status.json")}, dir}
}

func texts(notes []page.Note) string {
	var b strings.Builder
	for _, n := range notes {
		b.WriteString(n.Kind + ": " + n.Text + n.Code + n.After + "\n")
	}
	return b.String()
}

func TestTheNotesOfThePage(t *testing.T) {
	c := aConnector(t)
	port := int64(7422)
	change := ": To change them, type in a terminal here: " + thisSystem(c.home, c.Self[0]).command("") + "\n"
	if !strings.Contains(change, c.Self[0]) || !strings.HasSuffix(change, " drive\n") {
		t.Fatal(change)
	}
	letter := func(name string) string {
		if onWindows {
			return strings.ToUpper(name)
		}
		return name
	}
	closed := []host.Step{{Name: "Port", State: host.StepFail, Text: "7443 gave no answer in 5s"}}
	for what, x := range map[string]struct {
		own     conf.OwnAgent
		steps   []host.Step
		machine string
		want    string
	}{
		"only measured": {conf.OwnAgent{}, nil, "win-2", ": This computer will be measured. For jobs, type dmc agent add win-2 on your PC and paste its line into a terminal here.\n"},
		"it cannot":     {conf.OwnAgent{}, nil, "", ""},
		"with drives": {conf.OwnAgent{SSHPort: &port, Drives: []conf.Drive{{Name: "d", Folder: "/d", Kind: "nvme"}, {Name: "e", Folder: "/e", Kind: "hdd"}, {Name: "big", Folder: "/big"}}}, nil, "win-2",
			"set: Drives for jobs: " + letter("d") + " (NVMe), " + letter("e") + " (HDD), big (SSD)\n" + change},
		"with drives, and nobody answers": {conf.OwnAgent{SSHPort: &port, Drives: []conf.Drive{{Name: "d", Folder: "/d"}}}, closed, "",
			"set: Drives for jobs: " + letter("d") + "\n" + change + "advice: Does dmc-door run on the controller, and does the firewall there let this network in on port 7443?\n"},
	} {
		if err := x.own.Save(c.files.Config); err != nil {
			t.Fatal(err)
		}
		writeStatus(t, c.files.Status, host.Status{Format: host.StatusFormat, At: time.Now(), State: host.New, Drives: []host.Drive{{Drive: view.Drive{Name: "big", Kind: "ssd"}}}})
		if got := texts(c.notes(&x.own, x.steps, x.machine, "192.0.2.10:7443")); got != x.want {
			t.Errorf("%s:\n%s\nwant\n%s", what, got, x.want)
		}
	}
	if got := texts(c.notes(&conf.OwnAgent{SSHPort: &port}, nil, "win-2", "192.0.2.10:7443")); !strings.HasPrefix(got, "set: Drives for jobs: ") || strings.Contains(got, "will be measured") {
		t.Errorf("without a list: %s", got)
	}
}

func TestWhatThePageKnows(t *testing.T) {
	c := aConnector(t)
	if n := c.now(); n.Machine != "" || n.Address != "" || !strings.HasSuffix(n.Command, " connect") || !strings.Contains(n.Command, c.Self[0]) {
		t.Errorf("%+v", n)
	}
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	code, err := pin.NewJoin("192.0.2.10:7443", k.Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	own := conf.OwnAgent{Machine: "win-2", Address: code.Address, Door: []pin.Fingerprint{code.Door}, Joined: code.Secret.Hash()}
	if err := own.Save(c.files.Config); err != nil {
		t.Fatal(err)
	}
	if n := c.now(); n.Machine != "win-2" || n.Address != code.Address {
		t.Errorf("%+v", n)
	}
	if a := c.check(context.Background(), code); a.Machine != "" || a.Error != "This computer has joined with this code already, as win-2. See "+c.typed(c.home)+" status." || !strings.Contains(a.Error, c.Self[0]) {
		t.Errorf("the same code again: %+v", a)
	}
}

// An address without a code is looked at as far as its port. Nothing is sent there.
func TestAnAddressAlone(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	came := make(chan int, 9)
	go func() {
		for {
			x, err := l.Accept()
			if err != nil {
				return
			}
			b, _ := io.ReadAll(x)
			x.Close()
			came <- len(b)
		}
	}()
	c, address := aConnector(t), l.Addr().String()
	a := c.look(context.Background(), address)
	if len(a.Steps) != 2 || a.Steps[0].Name != "Address" || a.Steps[1].Name != "Port" || a.Steps[1].State != host.StepOK || a.Notes != nil || a.Error != "" {
		t.Errorf("%+v", a)
	}
	if n := <-came; n != 0 || len(came) != 0 {
		t.Errorf("%d bytes came, and %d more times somebody", n, len(came))
	}
	l.Close()
	if a := c.look(context.Background(), address); len(a.Steps) != 2 || a.Steps[1].State != host.StepFail || len(a.Notes) != 1 || a.Notes[0].Kind != page.Advice {
		t.Errorf("a closed port: %+v", a)
	}
}

// This program is also dmc-agent connect for the page: it says the line in the file "says" of a folder, and at the end of its stdin writes
// down what has come.
func init() {
	if len(os.Args) != 5 || os.Args[1] != "stand-connect" {
		return
	}
	dir := os.Args[2]
	in := bufio.NewReader(os.Stdin)
	first, _ := in.ReadString('\n')
	says, _ := os.ReadFile(filepath.Join(dir, "says"))
	os.Stdout.Write(says)
	rest, _ := io.ReadAll(in)
	os.WriteFile(filepath.Join(dir, "part"), []byte(strings.Join(os.Args[3:], " ")+"\n"+first+string(rest)), 0o600)
	os.Rename(filepath.Join(dir, "part"), filepath.Join(dir, "came"))
	os.Exit(1)
}

// with is a connector whose dmc-agent connect finds this name for the computer. came waits for its end, and is what it was told.
func with(t *testing.T, machine string) (c *connector, code pin.Join, came func() string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	before := joinMost
	t.Cleanup(func() { joinMost = before })
	joinMost = 5 * time.Second
	c = aConnector(t)
	c.Self = []string{self, "stand-connect", c.home}
	says, err := json.Marshal(looked{[]host.Step{{Name: "Port", State: host.StepOK, Text: "7443 answers in 2 ms"}}, machine})
	if err == nil {
		err = os.WriteFile(filepath.Join(c.home, "says"), append(says, '\n'), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	if code, err = pin.NewJoin("192.0.2.10:7443", k.Fingerprint()); err != nil {
		t.Fatal(err)
	}
	return c, code, func() string {
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if b, err := os.ReadFile(filepath.Join(c.home, "came")); err == nil {
				return string(b)
			}
		}
		t.Fatal("dmc-agent connect does not end")
		return ""
	}
}

// The person has pressed "Connect as win-2". When the code would give the computer another name by now, nobody has agreed to that.
func TestAnotherNameThanAtTheCheck(t *testing.T) {
	c, code, came := with(t, "shop")
	a := c.connect(context.Background(), code, "win-2", func() bool { t.Error("it begins"); return true })
	if want := "the code is for shop now, and not for win-2 any more. " + stillGood; a.Error != want || a.Done != "" || a.Machine != "" {
		t.Errorf("%+v\nwant %s", a, want)
	}
	if got, want := came(), "connect --page\n"+code.Code()+"\n"; got != want {
		t.Errorf("it was told %q, want %q", got, want)
	}
}

// The command does not end. The page says so in time, and what to type to see how it goes on.
func TestAConnectWithoutAnEnd(t *testing.T) {
	c, code, came := with(t, "win-2")
	a := c.connect(context.Background(), code, "win-2", func() bool { return true })
	if want := "This takes longer than it should. The command goes on: see " + c.typed(c.home) + " status"; a.Error != want || a.Done != "" || !strings.Contains(want, c.Self[0]) {
		t.Errorf("%+v\nwant %s", a, want)
	}
	if got, want := came(), "connect --page\n"+code.Code()+"\ny\n"; got != want {
		t.Errorf("it was told %q, want %q", got, want)
	}
}

// Without a browser of its own the menu says what to type, and a test never opens one.
func TestWhoHasThePage(t *testing.T) {
	if Usual().Browser != nil || Program().Browser == nil {
		t.Error("only the program itself opens a browser")
	}
	for want, open := range map[bool]func(string) error{false: nil, true: func(string) error { return nil }} {
		s := Usual()
		s.Browser = open
		if o, err := (&program{Setup: s}).iconOptions(); err != nil || (o.Page != nil) != want {
			t.Errorf("%v: %v", want, err)
		}
	}
}

func writeStatus(t *testing.T, path string, s host.Status) {
	t.Helper()
	b, err := json.Marshal(s)
	if err == nil {
		err = os.WriteFile(path, b, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}
