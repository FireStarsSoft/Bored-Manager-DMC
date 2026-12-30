package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/cli"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// The way between the computer where dmc run or dmc speedtest is typed and the one that is measured. ssh is this program, and what it finds over
// there is the real command gauge, unless a test has written another word into the file does of that computer.
const (
	does    = "does"
	started = "gauges" // each start of it, with what was asked for
	beats   = "beats"  // grows as long as one runs
)

// standGauge is ssh for the command gauge. yes: it was one.
func standGauge(base string, args []string) (code int, yes bool) {
	n := len(args)
	if base == "" || n < 2 || args[n-2] != "linux-1" || !strings.HasSuffix(args[n-1], " gauge") {
		return 0, false
	}
	note := func(name, text string) {
		if f, err := os.OpenFile(filepath.Join(base, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			f.WriteString(text)
			f.Close()
		}
	}
	note(started, args[n-1]+"\n")
	b, _ := os.ReadFile(filepath.Join(base, does))
	switch string(b) {
	case "hang":
		for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(base); err != nil {
				break
			}
			note(beats, ".")
		}
		return 255, true
	case "fail":
		fmt.Fprintln(os.Stderr, "Host key verification failed.")
		return 255, true
	case "old":
		fmt.Fprintln(os.Stderr, `dmc: there is no command "gauge"`)
		return 2, true
	}
	switch args[n-1] {
	case "~/.local/bin/dmc gauge":
		return cli.Main([]string{"gauge"}, os.Stdin, os.Stdout, os.Stderr), true
	case "~/.local/bin/dmc-agent gauge", `"%LocalAppData%\dmc-agent\dmc-agent.exe" gauge`:
		for name, value := range map[string]string{"HOME": filepath.Join(base, "home"), "USERPROFILE": filepath.Join(base, "home"), "LocalAppData": base, "XDG_CONFIG_HOME": filepath.Join(base, "config")} {
			os.Setenv(name, value)
		}
		return standAgent([]string{"gauge"}), true
	}
	return 254, true
}

// gauges are those that were started since the last time.
func (c *place) gauges() string {
	b, _ := os.ReadFile(filepath.Join(c.dir, started))
	os.Remove(filepath.Join(c.dir, started))
	return strings.ReplaceAll(strings.TrimSpace(string(b)), "\n", ", ")
}

// speed is what dmc machines says of a line.
func (d *desk) speed(from, to string) view.Speed {
	d.Helper()
	a := d.queue()
	if s := a.Speed(from, to); s != nil {
		return *s
	}
	return view.Speed{}
}

// speedtest runs a dmc speedtest to its end, and another one when the line from here stood still. code is what such a one ends with.
func speedtest(t *testing.T, code int, start func() *process) (p *process) {
	t.Helper()
	tries(t, func() (still bool) {
		p = start()
		return stoodStill(p, code)
	})
	return p
}

// stoodStill waits for the end of a dmc speedtest.
func stoodStill(p *process, code int) bool {
	p.d.Helper()
	return p.code() == code && strings.Contains(p.text(), " is not measured: "+stood)
}

func TestAJobMeasuresItsWay(t *testing.T) {
	const over = "~/.local/bin/dmc gauge"
	for name, c := range map[string]struct {
		does string
		why  string // empty: there is a speed
		most time.Duration
	}{
		"measured": {most: 5 * time.Second},
		"hangs":    {"hang", "it took too long", 5 * time.Second},
		"fails":    {"fail", "ssh does not get there", 4 * time.Second},
		"is old":   {"old", "the dmc there is too old", 4 * time.Second},
	} {
		once := func(t *testing.T) (still bool) {
			d := newDesk(t)
			d.lines()
			p := d.there()
			d.write(filepath.Join("there", does), c.does)
			run := func(label string) (*process, time.Duration) {
				t.Helper()
				j := p.goes(d.work(label)...)
				j.id()
				seat := time.Now() // it has one at once: nothing else is there
				d.begins(label)
				took := time.Since(seat)
				d.end(label, 7)
				j.ends(7, "started=yes state=released exit=7 code=0")
				return j, took
			}
			j, took := run("first")
			if took > c.most+2*time.Second { // the last part is for a busy computer
				t.Errorf("the job has begun after %s", took)
			}
			if got := p.gauges(); got != over {
				t.Errorf("it was started: %q", got)
			}
			s := d.speed("win-1", "linux-1")
			if c.why == "" && !s.Known() && s.Why == stood && strings.Contains(j.text(), "dmc: win-1 to linux-1: not measured, "+stood) {
				return true
			}
			if c.why == "" {
				if s.Bits < 1e6 || s.Back < 1e6 || s.Why != "" || s.Job == "" || !strings.Contains(j.text(), "dmc: win-1 to linux-1: "+s.Rate()) {
					t.Errorf("%+v\n%s", s, j.text())
				}
			} else if s.Known() || s.Why != c.why || !strings.Contains(j.text(), "dmc: win-1 to linux-1: not measured, "+c.why) {
				t.Errorf("%+v\n%s", s, j.text())
			}
			if c.does == "hang" {
				p.quiet()
			}
			// The next one does not wait for it, whatever became of the first.
			if _, took := run("second"); took > 2500*time.Millisecond {
				t.Errorf("the second job has begun after %s", took)
			}
			if got := p.gauges(); got != "" {
				t.Errorf("the second job has started %q", got)
			}
			return false
		}
		t.Run(name, func(t *testing.T) { t.Parallel(); desks(t, once) })
	}
}

// quiet makes sure that no gauge runs over there any more.
func (c *place) quiet() {
	c.Helper()
	size := func() int64 {
		if i, err := os.Stat(filepath.Join(c.dir, beats)); err == nil {
			return i.Size()
		}
		return 0
	}
	was := size()
	time.Sleep(500 * time.Millisecond)
	if now := size(); was == 0 || now != was {
		c.Errorf("the ssh has made %d beats, and %d half a second later", was, now)
	}
}

func TestAStopWhileTheWayIsMeasured(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.lines()
	c := d.there()
	d.write(filepath.Join("there", does), "hang")
	j := c.goes(d.work("never")...)
	id := j.id()
	d.until("it is measured", func() string {
		if _, err := os.Stat(filepath.Join(c.dir, beats)); err != nil {
			return err.Error()
		}
		return ""
	})
	began := time.Now()
	if err := ctrlC(j.cmd); err != nil {
		t.Fatal(err)
	}
	j.ends(125, "started=no state=released exit=none code=4")
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("it has ended after %s", took)
	}
	c.quiet()
	d.ended(id, view.ResultReleased)
	if _, yes := d.began("never"); yes {
		t.Error("the work has begun")
	}
}

// dmc speedtest for a machine with an agent that comes over ssh, and for one behind the door, where it has two parts.
func TestSpeedtestFromHere(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.there()
	end := func(p *process) (string, int) { return p.out.String(), p.code() }
	p := speedtest(t, 69, func() *process { return c.dmc("speedtest", "linux-1", "--json") })
	code := p.code()
	out, _ := end(p)
	var r struct {
		Format  int
		Machine string
		At      time.Time
		To      any `json:"to_agent"`
		Between *view.Speed
	}
	if err := json.Unmarshal([]byte(out), &r); code != 0 || err != nil || p.text() != "" || r.Format != 1 || r.Machine != "linux-1" || r.At.IsZero() || r.To != nil ||
		r.Between == nil || r.Between.From != "win-1" || r.Between.To != "linux-1" || r.Between.Bits < 1e6 || r.Between.Back < 1e6 {
		t.Fatalf("code %d, %v, %s%s", code, err, out, p.text())
	}
	if s := d.speed("win-1", "linux-1"); s.Bits != r.Between.Bits || s.Back != r.Between.Back || s.Job != "" {
		t.Errorf("the controller knows %+v, and it was %+v", s, r.Between)
	}
	// Again at once, although measure_speed is false here and half an hour is not over.
	p = speedtest(t, 69, func() *process { return c.dmc("speedtest", "linux-1") })
	if code := p.code(); code != 0 || !strings.Contains(p.out.String(), "win-1 to linux-1 ") || !strings.Contains(p.out.String(), "\nlinux-1 to win-1 ") ||
		!strings.HasSuffix(strings.TrimSpace(p.out.String()), "This is what dmc gets through its ssh. The line itself is at least as fast as the faster way.") || !strings.Contains(p.text(), "measuring linux-1, some 5 seconds") {
		t.Errorf("code %d, %s%s", code, p.out.String(), p.text())
	}
	no := func(what string, code int, says string, args ...string) {
		t.Helper()
		p := c.dmc(append([]string{"speedtest"}, args...)...)
		if got := p.code(); got != code || p.out.String() != "" || !strings.Contains(p.text(), says) {
			t.Errorf("%s: code %d, want %d: %s%s", what, got, code, p.out.String(), p.text())
		}
	}
	no("no machine", 3, "there is no machine linux-9", "linux-9")
	d.write(filepath.Join("there", does), "fail")
	no("no way", 69, "the way from win-1 to linux-1 is not measured: ssh does not get there", "linux-1")
	if s := d.speed("win-1", "linux-1"); !s.Known() || s.Why != "ssh does not get there" {
		t.Errorf("%+v", s)
	}
	d.write(filepath.Join("there", does), "")

	// A job is there; and one comes while it is measured.
	j := d.job("busy", "--cpus 1 --mem 1g --runner linux-1")
	d.begins("busy")
	id := j.id()
	c.gauges()
	no("a job", 75, "Try again when no job is there, or measure all the same with --force", "linux-1")
	if got := c.gauges(); got != "" {
		t.Errorf("beside a job it has started %s", got)
	}
	if p = speedtest(t, 69, func() *process { return c.dmc("speedtest", "linux-1", "--force") }); p.code() != 0 {
		t.Errorf("with force: %s", p.text())
	}
	d.end("busy", 0)
	j.code()
	d.ended(id, view.ResultFinished)
	d.write(filepath.Join("there", does), "hang")
	os.Remove(filepath.Join(c.dir, beats))
	p = c.dmc("speedtest", "linux-1")
	d.until("it is measured", func() string {
		if _, err := os.Stat(filepath.Join(c.dir, beats)); err != nil {
			return err.Error()
		}
		return ""
	})
	began := time.Now()
	j = d.job("comes", "--cpus 1 --mem 1g --runner linux-1")
	if code := p.code(); code != 75 || !strings.Contains(p.text(), "a job has got a seat") || time.Since(began) > 5*time.Second {
		t.Errorf("a new seat: code %d after %s, %s", code, time.Since(began), p.text())
	}
	c.quiet()
	d.begins("comes")
	d.end("comes", 0)
	j.code()
}

func TestSpeedtestThroughTheDoorAndFromHere(t *testing.T) {
	t.Parallel()
	desks(t, speedtestThroughTheDoorAndFromHere)
}

func speedtestThroughTheDoorAndFromHere(t *testing.T) (still bool) {
	d := newDesk(t)
	d.sshThere()
	d.patient()
	c := d.thereAt("speed_gb_per_day = 4\n", func(w *way) *process { return d.standDoor(w, "15m") })
	d.standing()
	d.write("ssh.toml", fmt.Sprintf("machine = \"win-1\"\ncontroller = \"lab-1\"\nprogram = '%s'\n", filepath.ToSlash(dmc)))
	d.write("own.toml", fmt.Sprintf("machine = \"linux-1\"\ncontroller = \"lab-1\"\nprogram = '%s'\n", filepath.ToSlash(dmc)))
	d.again()
	test := func(config string, args ...string) *process {
		t.Helper()
		p := &process{d: d, ended: make(chan struct{})}
		p.cmd = d.command(t.Context(), config, append([]string{"speedtest", "linux-1"}, args...)...)
		p.cmd.Env = append(p.cmd.Env, "DMC_TEST_THERE="+c.dir, waysOf+"="+d.socket, "PATH="+filepath.Join(d.dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
		ownGroup(p.cmd)
		return c.watch(p)
	}

	// The computer itself: its line to the controller, with its own key.
	p := speedtest(t, 69, func() *process { return test("own.toml") })
	if code := p.code(); code != 0 || !strings.HasPrefix(p.out.String(), "linux-1 to the controller ") || !strings.Contains(p.out.String(), "\nthe controller to linux-1 ") {
		t.Errorf("code %d, %s%s", code, p.out.String(), p.text())
	}
	own := d.speed("linux-1", "")
	if own.Bits < 1e6 || own.Back < 1e6 {
		t.Errorf("%+v", own)
	}

	p = test("ssh.toml", "--json")
	code := p.code()
	var r struct {
		To struct {
			Bits int64 `json:"bits_per_s"`
		} `json:"to_agent"`
		From struct {
			Bits int64 `json:"bits_per_s"`
		} `json:"from_agent"`
		Between *view.Speed
	}
	err := json.Unmarshal([]byte(p.out.String()), &r)
	if stoodStill(p, 69) && err == nil && r.To.Bits >= 1e6 && r.From.Bits >= 1e6 { // the door has measured its half and rests now, so not again here
		return true
	}
	if code != 0 || err != nil || r.To.Bits < 1e6 || r.From.Bits < 1e6 || r.Between == nil || r.Between.Bits < 1e6 || r.Between.To != "linux-1" {
		t.Fatalf("code %d, %v, %s%s", code, err, p.out.String(), p.text())
	}
	if s := d.speed("linux-1", ""); s.Bits != r.From.Bits || s.Back != r.To.Bits {
		t.Errorf("the controller knows %+v, and the door has said %+v", s, r)
	}
	if s := d.speed("win-1", "linux-1"); s.Bits != r.Between.Bits || s.Back != r.Between.Back {
		t.Errorf("the controller knows %+v, and it was %+v", s, r.Between)
	}
	want := "~/.local/bin/dmc-agent gauge"
	if runtime.GOOS == "windows" {
		want = `"%LocalAppData%\dmc-agent\dmc-agent.exe" gauge`
	}
	if got := c.gauges(); got != want {
		t.Errorf("it was started: %s", got)
	}

	// The door rests now: the other half is measured and printed all the same.
	p = speedtest(t, 75, func() *process { return test("ssh.toml", "--force") })
	if code := p.code(); code != 69 || !strings.HasPrefix(p.out.String(), "win-1 to linux-1 ") || !strings.Contains(p.text(), "the door rests") {
		t.Errorf("one half: code %d, %s%s", code, p.out.String(), p.text())
	}
	c.lists("speed_gb_per_day = 0\n" + strings.Replace(c.config(), "speed_gb_per_day = 4\n", "", 1))
	p = test("ssh.toml", "--force") // the door still rests, but that this machine never allows it says more
	if code := p.code(); code != 3 || p.out.String() != "" || !strings.Contains(p.text(), "is not measured: speed_gb_per_day is 0") {
		t.Errorf("not allowed: code %d, %s%s", code, p.out.String(), p.text())
	}
	return false
}

func (c *place) config() string {
	c.Helper()
	b, err := os.ReadFile(c.file("agent.toml"))
	if err != nil {
		c.Fatal(err)
	}
	return string(b)
}

// dmc-agent status and the tables of the controller say the same about the line that the agent has measured by itself.
func TestTheAgentSaysWhatItHasMeasured(t *testing.T) {
	t.Parallel()
	desks(t, theAgentSaysWhatItHasMeasured)
}

func theAgentSaysWhatItHasMeasured(t *testing.T) (still bool) {
	d := newDesk(t)
	d.patient()
	d.lines()
	c := d.computer("far")
	w := d.knows(c.key())
	d.controller()
	d.standDoor(w, "15m")
	c.measuring(w.address, w.door, 10)
	c.begin("run")
	d.within(byItself, "the agent has measured", func() string {
		s := c.status().Speed
		if still = s != nil && s.Why == stood; still { // it measures again only in half an hour
			return ""
		}
		if !s.Known() || s.Why != "" || s.From != "linux-1" || s.At.IsZero() {
			return fmt.Sprintf("%+v", s)
		}
		return ""
	})
	if still {
		return true
	}
	s := *c.status().Speed
	d.until("the controller knows it", func() string {
		if got := d.speed("linux-1", ""); got.Bits != s.Bits || got.Back != s.Back {
			return fmt.Sprintf("%+v, and the agent says %+v", got, s)
		}
		return ""
	})
	if out, errs, code := c.types("", "status"); code != 0 || !strings.Contains(out, "To the controller "+s.Rate()) {
		t.Errorf("code %d, %s%s", code, out, errs)
	}
	return false
}
