package setup

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
)

// installed installs the agent, connects it as win-2 and forgets how.
func (b *bench) installed(d *fakeDoor, change func(*Options)) Options {
	b.Helper()
	o := b.options()
	o.Join = d.code("win-2")
	if change != nil {
		change(&o)
	}
	terminal := o.Terminal
	o.Terminal = false
	if code := Install(b.Context(), o); code != OK && code != Unasked {
		b.Fatalf("it ends with %d:\n%s", code, b.text())
	}
	o.Terminal = terminal
	b.forget()
	return o
}

func (b *bench) ends(want int, o Options) {
	b.Helper()
	if code := Install(b.Context(), o); code != want {
		b.Fatalf("it ends with %d, not %d:\n%s", code, want, b.text())
	}
}

// unasked is what an install without a terminal ends with, where the start without sign-in is always a question.
func unasked() int {
	if onWindows() {
		return OK
	}
	return Unasked
}

func TestInstallAndConnect(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.options()
	o.Terminal = false
	o.Join = d.code("win-2")
	b.ends(unasked(), o)
	b.has("dmc-agent "+host.Version+" for win-2, from "+d.address, "Looking at this computer. Nothing is changed yet.",
		"the controller of this code", "for win-2, 11 min left", "Installed: "+b.target(), "Connected: the controller took the first report of win-2 at ",
		"The code is used up.", "Checked again: agent runs, controller takes its reports.", "win-2 is measured, and takes no job.")
	if c, _ := os.ReadFile(b.target()); string(c) != goodAgent {
		t.Errorf("the program is %q", c)
	}
	if c := b.own(); c.Machine != "win-2" || c.SSHPort != nil {
		t.Errorf("agent.toml: %+v", c)
	}
	if _, err := os.Stat(filepath.Join(b.home, jobsFolder)); err == nil {
		t.Error("a computer that takes no jobs has a folder for them")
	}
	if !b.works() || b.began != 1 {
		t.Errorf("the agent was started %d times", b.began)
	}
}

func TestInstallOnly(t *testing.T) {
	b := newBench(t)
	o := b.options()
	o.Terminal = false
	b.ends(unasked(), o)
	b.has("It is not connected and sends nothing yet.", " connect")
	if !strings.HasSuffix(strings.TrimSpace(b.text()), " connect") {
		t.Errorf("the last line does not say what comes next:\n%s", b.text())
	}
	b.hasNot("controller takes", "Connected:")
}

func TestTheSameLineAgain(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.installed(d, func(o *Options) { o.Key = publicKey(t, 1) })
	o.Terminal = false
	began, before := b.began, b.snapshot()
	b.ends(Unasked, o)
	b.has("used here before, for win-2: this is a repair", "In place: "+b.target(), "controller takes its reports")
	b.same(before)
	if d.joins != 1 {
		t.Errorf("the code was used %d times", d.joins)
	}
	if c := b.changes(); len(c) > 0 || b.began != began {
		t.Errorf("what was right was touched: %q, started %d times", c, b.began-began)
	}

	// A service that somebody has changed is put right, and the program stays.
	b.forget()
	right := b.service()
	b.spoil()
	b.ends(Unasked, o)
	b.has("Repaired: " + b.target())
	if b.service() != right {
		t.Errorf("it is still:\n%s", b.service())
	}

	// One that does not run is started.
	b.forget()
	b.kill()
	b.ends(Unasked, o)
	b.has("Repaired: "+b.target(), "controller takes its reports")
}

// The option that is missing the second time takes nothing away.
func TestAgainWithoutTheKeyForJobs(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.installed(d, nil)
	port, _ := sshServer(t)
	c := b.own()
	c.SSHPort = &port
	must(t, c.Save(b.files.Config))
	b.sshPort(port)
	o.Terminal, o.Join = false, nil
	Install(t.Context(), o)
	if c := b.own(); c.SSHPort == nil || *c.SSHPort != port || !c.HasJoined() {
		t.Errorf("agent.toml after it: %+v", c)
	}
	b.hasNot("takes no job.", "Your PC tests the sign-in now") // it is an update, and dmc agent line does not wait for it
}

func TestTheListOfDrivesStays(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	c := b.own()
	folder := filepath.Join(b.dir, "data", jobsFolder)
	c.Drives = []conf.Drive{{Name: "data", Folder: folder}}
	must(t, c.Save(b.files.Config))
	o := b.options()
	o.Terminal, o.Key = false, publicKey(t, 1)
	Install(t.Context(), o)
	if c := b.own(); len(c.Drives) != 1 || c.Drives[0].Folder != folder {
		t.Errorf("the drives are %+v", c.Drives)
	}
	if _, err := os.Stat(filepath.Join(b.home, jobsFolder)); err == nil {
		t.Error("a folder in the home folder was made beside the drives that somebody has chosen")
	}
}

// Whatever fails before the agent is installed, the computer is as it was.
func TestNothingChangesWhenTheLookFails(t *testing.T) {
	for name, c := range map[string]struct {
		change func(b *bench, d *fakeDoor, o *Options)
		code   int
		says   string
	}{
		"rights": {func(b *bench, _ *fakeDoor, _ *Options) {
			b.refuse = "Type this in an ordinary window, not as administrator."
		}, Wrong, "Type this in an ordinary window, not as administrator. Nothing was changed."},
		"port closed":  {func(_ *bench, d *fakeDoor, o *Options) { o.Join.Address = closedPort(d.T) }, Away, "Does dmc-door run there"},
		"code unknown": {func(_ *bench, d *fakeDoor, o *Options) { d.secret = "another" }, Away, "this code is not valid"},
		"code used": {func(_ *bench, d *fakeDoor, _ *Options) { d.used = true }, Away,
			"This code was used. Another computer may have joined as win-2.\nOn your PC: dmc agent remove win-2, then dmc agent add win-2"},
		"another door":    {func(_ *bench, d *fakeDoor, o *Options) { o.Join.Address = newDoor(d.T).address }, Away, "Controller"},
		"controller away": {func(_ *bench, d *fakeDoor, _ *Options) { d.away = true }, Away, "the controller behind it does not run. Start it"},
		"another service": {func(b *bench, _ *fakeDoor, _ *Options) { b.foreign() }, Away, "has the name dmc-agent and is of another program: "},
		"another agent": {func(b *bench, _ *fakeDoor, _ *Options) {
			b.place = errors.New("another agent runs on this computer already")
		}, Away, "Account"},
		"settings broken": {func(b *bench, _ *fakeDoor, _ *Options) {
			must(b.T, os.MkdirAll(filepath.Dir(b.files.Config), 0o700))
			must(b.T, os.WriteFile(b.files.Config, []byte("machine = 7\n"), 0o600))
		}, Wrong, "Nothing was changed."},
	} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			o := b.options()
			o.Join, o.Key = d.code("win-2"), publicKey(t, 1)
			b.answers = []string{"y", "y", "y", "y"}
			c.change(b, d, &o)
			before := b.snapshot()
			b.ends(c.code, o)
			b.has(c.says)
			b.same(before)
			if c := b.changes(); len(c) > 0 {
				t.Errorf("it has run %q", c)
			}
			if d.joins > 0 {
				t.Error("the code was used up")
			}
		})
	}
}

// Somebody else can use the code between the look and the join. What this line has installed goes away again, and nothing else.
func TestTheDoorRefusesAfterTheLook(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.options()
	o.Join, o.Key = d.code("win-2"), publicKey(t, 1)
	b.answers = []string{"y", "y", "y", "y"}
	d.refuses = "this code was used just now"
	before := b.snapshot()
	b.ends(Away, o)
	b.has("It could not connect: ", "this code was used just now", "What this line had installed was taken away again.")
	if b.works() || b.service() != "" {
		t.Error("the agent is still there")
	}
	if _, err := os.Lstat(filepath.Join(b.home, jobsFolder)); err == nil {
		t.Error("the folder for jobs is still there")
	}
	lock := b.files.Config + ".lock" // another command may wait for it, so it stays, and its folder with it
	if _, err := os.Lstat(lock); err != nil {
		t.Errorf("the lock of agent.toml: %v", err)
	}
	for _, line := range b.snapshot() {
		path := filepath.Join(b.dir, strings.TrimSuffix(line, ` ""`))
		if !slices.Contains(before, line) && !emptyFolder(path) && path != lock && path != filepath.Dir(lock) {
			t.Errorf("this is left: %s", line)
		}
	}
}

// The door can have taken the code and the key, and the answer is lost on its way. With another key this computer would never get in.
func TestTheKeyStaysWhenTheDoorSaysNothing(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.options()
	o.Join, d.silent = d.code("win-2"), true
	b.ends(Away, o)
	b.has("It could not connect: ")
	if d.joins != 1 {
		t.Fatalf("the code was used %d times", d.joins)
	}
	if _, err := os.Lstat(b.files.Key); err != nil {
		t.Fatalf("the key that the door knows is gone: %v", err)
	}
	if k, err := pin.OpenKey(b.files.Key); err != nil || k.Fingerprint() != d.keys[0] {
		t.Errorf("it is another key: %v", err)
	}
}

func emptyFolder(path string) bool {
	i, err := os.Stat(path)
	return err == nil && i.IsDir()
}

// A new version that does not work must not cost the one that did.
func TestABadVersionGivesTheOneBeforeBack(t *testing.T) {
	for _, bad := range []string{deadAgent, lostAgent} {
		t.Run(bad, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			o := b.installed(d, nil)
			before := b.snapshot()
			b.program(bad)
			o.Terminal = false
			b.ends(Away, o)
			b.has("The agent was not installed: ", "one before")
			b.same(before)
			if c, _ := os.ReadFile(b.target()); string(c) != goodAgent || !b.works() {
				t.Errorf("the program at work is %q, running: %v", c, b.works())
			}
			if st, _, err := host.ReadStatus(b.files.Status); err != nil || st.State != host.Up {
				t.Errorf("its status is %+v, %v", st, err)
			}
		})
	}
}

func TestAnotherVersionIsAnUpdate(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.installed(d, nil)
	b.program(otherAgent)
	o.Terminal = false
	b.ends(unasked(), o)
	b.has("Updated: "+b.target(), "controller takes its reports")
	if c, _ := os.ReadFile(b.target()); string(c) != otherAgent {
		t.Errorf("the program is %q", c)
	}
	if c, _ := os.ReadFile(beforeName(b.target(), 0)); string(c) != goodAgent {
		t.Errorf("the one before is %q: a job that still runs with it needs the file", c)
	}
	if d.joins != 1 {
		t.Errorf("it has joined %d times", d.joins)
	}
}

// An update cuts the sessions that go through the agent, so it is asked for, and no is the usual answer.
func TestAnUpdateAsksWhileASessionIsCarried(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.installed(d, nil)
	port, conns := sshServer(t)
	c := b.own()
	c.SSHPort = &port
	must(t, c.Save(b.files.Config))
	hold, other := dial(t, port), <-conns
	b.sshPort(port)
	b.program(otherAgent)
	const question = "An SSH session goes through this agent now, and the update cuts it. Jobs of dmc run --there go on. Update it? [y/N] "
	for _, answer := range []string{"\n", "sure", "n"} {
		b.forget()
		b.answers = []string{answer}
		Install(t.Context(), o)
		b.has(question, "Left as it was")
		if c, _ := os.ReadFile(b.target()); string(c) != goodAgent {
			t.Fatalf("%q was taken for a yes", answer)
		}
	}
	b.forget()
	b.answers = []string{"y"}
	Install(t.Context(), o)
	b.has(question)
	if c, _ := os.ReadFile(b.target()); string(c) != otherAgent {
		t.Errorf("yes, and the program is %q", c)
	}
	hold.Close()
	other.Close()
}

func TestWake(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.options()
	Wake(t.Context(), o)
	if len(b.runs) > 0 {
		t.Errorf("nothing is installed, and it runs %q", b.runs)
	}
	o = b.installed(d, nil)
	Wake(t.Context(), o)
	if len(b.runs) > 0 {
		t.Errorf("it runs already, and it does %q", b.runs)
	}
	b.kill()
	began := b.began
	update := o // that moves the program just now
	update.turn = new(turn)
	if !update.take(0) {
		t.Fatal("no turn")
	}
	Wake(t.Context(), o)
	update.turn.give()
	if b.works() || b.began != began {
		t.Error("it starts the agent in the middle of an update")
	}
	Wake(t.Context(), o)
	if !b.works() || b.began != began+1 {
		t.Error("the agent does not run after it")
	}
	if _, _, err := host.ReadStatus(b.files.Status); err != nil {
		t.Errorf("it came back before the agent had started: %v", err)
	}
}

func TestNoAnswerInstallsNothing(t *testing.T) {
	for name, answers := range map[string][]string{"enter": nil, "unknown word": {"ja", "ok", "1", "yess"}, "no": {"n", "no", "N", "n"}} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			o := b.options()
			o.Join, o.Key = d.code("win-2"), publicKey(t, 1)
			o.Docker, o.WSL = !onWindows(), onWindows()
			b.answers = answers
			b.ends(OK, o)
			b.has("Enter means no.", "[y/N]", "win-2 is measured but takes no job: ", "To change that later: ", "After that, on your PC: dmc agent add win-2")
			if len(b.shows) > 0 || len(b.gets) > 0 {
				t.Errorf("it has run %q and got %q", b.shows, b.gets)
			}
			if c := b.own(); c.SSHPort != nil || !c.HasJoined() {
				t.Errorf("agent.toml: %+v", c)
			}
		})
	}
}

func TestNobodyToAsk(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.options()
	o.Join, o.Key, o.Terminal = d.code("win-2"), publicKey(t, 1), false
	o.Docker, o.WSL = !onWindows(), onWindows()
	b.answers = []string{"y", "y", "y", "y"}
	b.ends(Unasked, o)
	b.has("Found", "Without", "Nobody can be asked here, so nothing more is installed.", "Connected: ")
	b.hasNot("[y/N]")
	if len(b.shows) > 0 || len(b.gets) > 0 {
		t.Errorf("it has run %q and got %q", b.shows, b.gets)
	}
}

func TestUninstall(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, func(o *Options) { o.Key = publicKey(t, 1) })
	if code := Uninstall(t.Context(), b.options()); code != OK {
		t.Fatalf("it ends with %d:\n%s", code, b.text())
	}
	b.has("dmc-agent was taken away", "dmc agent remove win-2")
	if b.works() || b.service() != "" {
		t.Error("it still runs or is still a service")
	}
	for _, path := range []string{b.target(), b.files.Config, b.files.Key, filepath.Join(b.home, jobsFolder)} {
		if _, err := os.Lstat(path); err == nil {
			t.Errorf("%s is still there", path)
		}
	}
	b.forget()
	if code := Uninstall(t.Context(), b.options()); code != OK {
		t.Errorf("again, it ends with %d", code)
	}
	b.has("dmc-agent is not installed for ")
}

// After an uninstall nothing here says any more that a firewall was opened for direct connections. The command that closes it is that of
// dmc-agent direct off, which this package cannot ask for it: the test of that one has it word for word.
func TestUninstallNamesTheFirewall(t *testing.T) {
	for _, port := range []int64{0, 7444} {
		b, d := newBench(t), newDoor(t)
		b.installed(d, nil)
		if port != 0 {
			own := b.own()
			own.Direct = &port
			must(t, own.Save(b.files.Config))
		}
		if code := Uninstall(t.Context(), b.options()); code != OK {
			t.Fatalf("it ends with %d:\n%s", code, b.text())
		}
		command := map[bool]string{true: `netsh advfirewall firewall delete rule name="dmc-agent direct"`, false: "sudo ufw delete allow 7444/tcp"}[onWindows()]
		if port == 0 {
			b.hasNot("firewall", command)
			continue
		}
		b.has("Left as it is, for you to decide:", "  TCP port 7444 in the firewall", command)
		same := filepath.Join("..", "agentcli", "direct_"+runtime.GOOS+"_test.go")
		if text, err := os.ReadFile(same); err != nil || !strings.Contains(string(text), command) {
			t.Errorf("%s does not have %s: %v", same, command, err)
		}
	}
}

func TestUninstallLeavesWhatIsOfOthers(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, func(o *Options) { o.Key = publicKey(t, 1) })
	file := filepath.Join(b.home, jobsFolder, "shop", "result.txt")
	must(t, os.MkdirAll(filepath.Dir(file), 0o700))
	must(t, os.WriteFile(file, []byte("work"), 0o600))
	b.kill()
	b.foreign()
	other := b.service()
	Uninstall(t.Context(), b.options())
	b.has("the folder for jobs "+filepath.Join(b.home, jobsFolder)+", which is not empty", "is of another program", "It stays.")
	if _, err := os.Stat(file); err != nil {
		t.Errorf("the file of a job: %v", err)
	}
	if b.service() != other {
		t.Error("the service of another program was changed")
	}
}

func TestUninstallAsksWhenJobsRun(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	b.kill()
	busy := `{"format":1,"at":"` + now() + `","version":"1","state":"up","since":"` + now() + `","jobs":[{"id":"j142","project":"shop"}]}`
	must(t, os.MkdirAll(filepath.Dir(b.files.Status), 0o700))
	must(t, os.WriteFile(b.files.Status, []byte(busy), 0o600))
	before := b.snapshot()

	o := b.options()
	o.Terminal = false
	if code := Uninstall(t.Context(), o); code != Unasked {
		t.Errorf("without a terminal it ends with %d", code)
	}
	b.same(before)
	b.forget()
	if code := Uninstall(t.Context(), b.options()); code != Failed {
		t.Errorf("Enter ends with %d", code)
	}
	b.has("Jobs run here: j142 of shop. They end when dmc-agent is taken away.", "Take it away? [y/N] ", "Nothing was changed.")
	b.same(before)
	b.answers = []string{"yes"}
	if code := Uninstall(t.Context(), b.options()); code != OK {
		t.Errorf("yes ends with %d", code)
	}
	if _, err := os.Lstat(b.target()); err == nil {
		t.Error("the program is still there")
	}
}

func TestPublicKey(t *testing.T) {
	k := publicKey(t, 1)
	for _, bad := range []string{"", "AAAA", k.text[:len(k.text)-8], k.text + "AAAA", "-----BEGIN the wrong file-----", "ssh-ed25519"} {
		if _, err := ReadKey(bad); err == nil {
			t.Errorf("%q is taken for a key", bad)
		} else if bad != "" && strings.Contains(err.Error(), "the wrong file") {
			t.Errorf("the error repeats what it got: %v", err)
		}
	}
	if whole, err := ReadKey("ssh-ed25519 " + k.text + " anna@win-1"); err != nil || whole.text != k.text {
		t.Errorf("a whole line: %v", err)
	}
	for file, in := range map[string]bool{"": false, k.line(): true, "# " + k.line(): false, "from=\"192.0.2.1\" " + k.line(): true, "ssh-ed25519 " + k.text[:20] + "\n": false} {
		if k.in([]byte(file)) != in {
			t.Errorf("in %q: %v", file, !in)
		}
	}
	if got := k.add([]byte("one")); got != "\n"+k.line() {
		t.Errorf("behind a line without an end: %q", got)
	}
}
