package e2e

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Files in bin, by which a test sees and changes what the programs for dmc test --full do.
const (
	loads    = "load-runs"       // while the step load works
	noImage  = "image-is-absent" // Docker does not have it
	boxStays = "container-stays" // the container does nothing until its stdin ends
	boxRuns  = "container-runs"
	deaf     = "stop-is-not-heard" // the command of the step stop goes on when it is told to end
	asked    = "asked"             // what docker was called with
)

const testImage = "busybox@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

var (
	loadOf = regexp.MustCompile(`536870912[\s\S]*(dmc-test-[a-z0-9]{12})`)
	markOf = regexp.MustCompile(`dmc-test-[a-z0-9]{12}`)
)

// standLoad is in the place of the step load, which would keep two threads of this computer busy for half a minute. An agent of the tests says
// what it measures.
func standLoad(bin, script string) bool {
	m := loadOf.FindStringSubmatch(script)
	if m == nil {
		return false
	}
	os.WriteFile(filepath.Join(bin, loads), nil, 0o600)
	time.Sleep(2 * time.Second)
	os.Remove(filepath.Join(bin, loads))
	fmt.Println(m[1])
	return true
}

// standDeaf is the command of the step stop, and returns for every other one.
func standDeaf(bin, script string) {
	if !strings.Contains(script, "Start-Sleep -Seconds 60") && !strings.Contains(script, "timeout 60 cat >/dev/null") {
		return
	}
	stop := make(chan os.Signal, 8)
	signal.Notify(stop, os.Interrupt)
	fmt.Println(markOf.FindString(script))
	for end := time.After(time.Minute); ; {
		select {
		case <-stop:
			os.WriteFile(filepath.Join(bin, heardStop), nil, 0o600)
		case <-end:
			os.Exit(9)
		}
	}
}

// standFull is docker, or systemd without a unit. Docker says that it has nothing, and its container what a good kernel makes it say.
func standFull(args []string) int {
	self, err := os.Executable()
	if err != nil {
		return 98
	}
	bin, last := filepath.Dir(self), args[len(args)-1]
	is := func(name string) bool { _, err := os.Stat(filepath.Join(bin, name)); return err == nil }
	switch name := strings.TrimSuffix(filepath.Base(args[0]), ".exe"); {
	case name == "systemctl":
		return 0
	case name == "systemd-run":
		if !standLoad(bin, last) {
			return 98
		}
		return 7
	}
	if f, err := os.OpenFile(filepath.Join(bin, asked), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintln(f, strings.Join(args[1:len(args)-1], " "))
		f.Close()
	}
	switch args[1] {
	case "image":
		if is(noImage) {
			fmt.Fprintln(os.Stderr, "Error response from daemon: No such image: "+last)
			return 1
		}
		fmt.Println("ok")
	case "ps":
	case "run":
		if is(boxStays) {
			os.WriteFile(filepath.Join(bin, boxRuns), nil, 0o600)
			io.Copy(io.Discard, os.Stdin)
			os.Remove(filepath.Join(bin, boxRuns))
			return 92
		}
		fmt.Println(markOf.FindString(last) + " child 137 0 1")
		return 7
	default:
		return 98
	}
	return 0
}

// full runs dmc test --full --json.
func (d *desk) full(config, there, machine string) (r map[string]string, code int, said string) {
	d.Helper()
	by, code, said := d.quickWithin(3*time.Minute, config, there, "--full", "--image", testImage, machine)
	r = map[string]string{}
	for name, one := range by {
		r[name] = steps(one)
	}
	return r, code, said
}

// measuring is a report in which the job j2, the second of a dmc test --full, uses what the step load does as long as that works.
func (d *desk) measuring(machine string, report func() wire.Report) func() wire.Report {
	return func() wire.Report {
		r := report()
		if d.marked(loads) {
			use := view.Amount{CPU: 2000, Mem: 540 << 20}
			r.Works = []wire.Work{{ID: "j2", Use: use, Parts: []view.Part{{Kind: "unit", Name: "dmc-dmc-j2-sload", Use: use}}}}
		}
		return r
	}
}

// dockerAsked fails when docker was asked for something that dmc test never does.
func (d *desk) dockerAsked() (all string) {
	d.Helper()
	b, _ := os.ReadFile(filepath.Join(d.dir, "bin", asked))
	for line := range strings.Lines(string(b)) {
		if words := strings.Fields(line); !slices.Contains([]string{"image", "run", "ps"}, words[0]) || words[0] == "run" && !strings.Contains(line, " --rm -i --pull never ") {
			d.Errorf("docker was called with %s", line)
		}
	}
	return string(b)
}

// A machine with dmc-agent: much data, a line that is cut, and a command that is stopped, with the real holder.
func TestFullThere(t *testing.T) {
	t.Parallel()
	asDmc.Lock()
	defer asDmc.Unlock()
	d := newDesk(t)
	report := d.likeHere()
	free := int64(100 << 30)
	d.bin(ownShell)
	d.mark(deaf)
	box := "not_here"
	if runtime.GOOS != "windows" {
		d.bin("docker")
		bin := filepath.Join(d.dir, "bin")
		if err := os.Mkdir(filepath.Join(bin, moreBin), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(bin, "docker"), filepath.Join(bin, moreBin, "docker")); err != nil {
			t.Fatal(err)
		}
		box = "ok"
	}
	c := d.thereSaying(d.measuring("linux-1", func() wire.Report {
		r := report()
		r.Readings[0].Drives = []view.Drive{{Name: "home", Size: 200 << 30, Free: &free}}
		return r
	}))
	by, code, said := d.full("client.toml", c.dir, "linux-1")
	want := "controller=ok seat=ok way=ok command=ok back=ok seat=ok data=ok load=ok cut=ok stop=ok container=" + box + " clean=ok back=ok"
	if code != 0 || by["linux-1"] != want {
		t.Errorf("code %d: %s", code, said)
	}
	if !d.marked(heardStop) {
		t.Error("the command was not asked to end before it was ended by force")
	}
	if all := d.dockerAsked(); box == "ok" && !strings.Contains(all, "--name dmc-j2-limit "+testImage+" sh -c") {
		t.Errorf("docker was called with %s", all)
	}
	c.keeps("")
	d.left("there")
}

// A WSL on another computer has no numbers of its own, and containers.
func TestFullThereInWSL(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL is only on Windows")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("there is no sh to take for the one of Ubuntu")
	}
	t.Parallel()
	asDmc.Lock()
	defer asDmc.Unlock()
	d := newDesk(t)
	c := d.farWSL()
	d.bin("wsl.exe", "docker.exe")
	d.mark(ubuntuRuns)
	by, code, said := d.full("client.toml", c.dir, "linux-1/wsl")
	want := "controller=ok seat=ok way=ok command=ok back=ok seat=ok data=ok load=not_here cut=ok stop=ok container=ok clean=ok back=ok"
	if code != 0 || by["far-wsl"] != want {
		t.Errorf("code %d: %s", code, said)
	}
	if all := d.dockerAsked(); !strings.Contains(all, "--label dmc.job=j2 --label dmc.test=j2 --name dmc-j2-limit "+testImage+" sh -c") {
		t.Errorf("docker was called with %s", all)
	}
	d.left("a WSL there")
}

// A machine on this computer: its container goes with the dmc test that has started it, and an image that is not there is never loaded.
func TestFullHere(t *testing.T) {
	config, machine, runner, load := "linux.toml", "linux-1", "linux-1", "ok"
	if runtime.GOOS == "windows" {
		if _, err := exec.LookPath("sh"); err != nil {
			t.Skip("there is no sh to take for the one of Ubuntu")
		}
		config, machine, runner, load = "client.toml", "win-1/wsl", "wsl", "not_here"
	} else if read.InWSL() {
		t.Skip("here a command for WSL needs no wsl.exe")
	}
	t.Parallel()
	d := newDesk(t)
	d.client("linux.toml", "linux-1")
	if runtime.GOOS == "windows" {
		d.bin("wsl.exe", "docker.exe")
	} else {
		d.bin("docker", "systemd-run", "systemctl")
	}
	d.mark(ubuntuRuns)
	d.controller()
	f := d.fleet()
	if runtime.GOOS != "windows" {
		f.say("linux-1", d.measuring("linux-1", linux))
	}
	first := "controller=ok seat=ok command=ok back=ok seat=ok data=not_here load=" + load + " cut=not_here stop=not_here "
	by, code, said := d.full(config, "", machine)
	if code != 0 || by[runner] != first+"container=ok clean=ok back=ok" {
		t.Errorf("code %d: %s", code, said)
	}
	d.left("here")
	if runtime.GOOS != "windows" {
		return // the job of measuring is the second one, and here the next is another
	}

	d.mark(noImage)
	by, code, said = d.full(config, "", machine)
	if code != 75 || by[runner] != first+"container=skipped clean=ok back=ok" || !strings.Contains(said, "docker pull "+testImage) {
		t.Errorf("without the image: code %d: %s", code, said)
	}
	d.unmark(noImage)
	d.left("without the image")

	d.mark(boxStays)
	p := d.tests(config, "", "--full", "--image", testImage, machine)
	d.until("the container runs", func() string {
		if !d.marked(boxRuns) {
			return "it has said: " + p.text()
		}
		return ""
	})
	p.kill()
	d.until("the container ends", func() string {
		if d.marked(boxRuns) {
			return "it still runs"
		}
		return ""
	})
	d.unmark(boxStays)
	var now string
	d.until("a later test passes", func() string {
		if _, code, now = d.quick(config, "", machine); code != 0 {
			return now
		}
		return ""
	})
	d.dockerAsked()
	d.left("after the kill")
}
