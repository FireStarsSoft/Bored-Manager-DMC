package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
)

// narrow is a line of the network that lets so many bits through in a second, for all connections of an agent together, each way for itself.
type narrow struct {
	l    net.Listener
	bits float64
	sent atomic.Int64 // both ways
	ways [2]struct {
		mu   sync.Mutex
		free time.Time // guarded by mu
	}
}

func (d *desk) narrow(to string, bits float64) *narrow {
	d.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		d.Fatal(err)
	}
	n := &narrow{l: l, bits: bits}
	d.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			o, err := net.Dial("tcp", to)
			if err != nil {
				c.Close()
				continue
			}
			go n.pass(0, o, c)
			go n.pass(1, c, o)
		}
	}()
	return n
}

func (n *narrow) pass(way int, to, from net.Conn) {
	w := &n.ways[way]
	b := make([]byte, 4<<10)
	for {
		k, err := from.Read(b)
		if err != nil {
			to.(*net.TCPConn).CloseWrite()
			if err != io.EOF { // the other way too: it was cut
				to.Close()
			}
			return
		}
		w.mu.Lock()
		if now := time.Now(); w.free.Before(now.Add(-20 * time.Millisecond)) { // the clock of a sleep is not exact
			w.free = now
		}
		w.free = w.free.Add(time.Duration(float64(k) * 8 / n.bits * 1e9))
		until := w.free
		w.mu.Unlock()
		time.Sleep(time.Until(until))
		n.sent.Add(int64(k))
		if _, err := to.Write(b[:k]); err != nil {
			from.Close()
			return
		}
	}
}

// measuring is joined for a computer on which so many GB may be measured in a day.
func (c *computer) measuring(address string, door pin.Fingerprint, gb int64) {
	c.Helper()
	a := conf.OwnAgent{Machine: "linux-1", Address: address, Door: []pin.Fingerprint{door}, Speed: &gb}
	if err := a.Save(c.file("agent.toml")); err != nil {
		c.Fatal(err)
	}
}

func (d *desk) speedtest(more ...string) (r speed.Result, stderr string, code int) {
	d.Helper()
	out, errs, code := d.run(append([]string{"speedtest", "linux-1", "--json", "--socket", d.socket}, more...)...)
	if code == 0 {
		if err := json.Unmarshal([]byte(out), &r); err != nil || errs != "" {
			d.Fatalf("%v: %s%s", err, out, errs)
		}
	} else if out != "" {
		d.Errorf("code %d, and it prints %s", code, out)
	}
	return r, errs, code
}

// A line of 20 Mbit/s that the reports of the agent share with the measurement.
func TestSpeed(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	c := d.computer("far")
	w := d.knows(c.key())
	d.controller()
	d.standDoor(w, "15m")
	n := d.narrow(w.address, 20e6)
	c.measuring(n.l.Addr().String(), w.door, 10)
	c.begin("run")
	d.measured()
	d.standing()

	over, oldest := make(chan struct{}), make(chan time.Duration, 1)
	go func() {
		most := time.Duration(0)
		defer func() { oldest <- most }()
		for {
			select {
			case <-over:
				return
			case <-time.After(300 * time.Millisecond):
			}
			out, _, code := d.run("queue", "--json")
			if code != 0 {
				t.Errorf("queue: code %d", code)
				return
			}
			a := decode(t, out)
			most = max(most, a.Made.Sub(a.Machines[0].Read))
			if m := a.Machines[0]; m.Lost || m.Refused != "" {
				t.Errorf("while it is measured: lost %v, refused %q", m.Lost, m.Refused)
			}
		}
	}()
	r, errs, code := d.speedtest()
	close(over)
	late := <-oldest
	t.Logf("%+v; the oldest report was %s old", r, late)
	if code != 0 {
		t.Fatalf("code %d, %s", code, errs)
	}
	for way, got := range map[string]speed.Rate{"to": r.To, "from": r.From} {
		if math.Abs(float64(got.Bits)-20e6) > 2e6 || got.LimitedBy != "time" {
			t.Errorf("%s the agent: %+v", way, got)
		}
	}
	if late > 15*time.Second {
		t.Errorf("a report was %s old", late)
	}
}

// Each part that can be missing, and a measurement beside a job, with nothing between the two programs.
func TestSpeedtest(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	c := d.computer("far")
	w := d.knows(c.key())
	no := func(what string, code int, why string, more ...string) {
		t.Helper()
		if _, errs, got := d.speedtest(more...); got != code || !strings.Contains(errs, why) {
			t.Errorf("%s: code %d, %s", what, got, errs)
		}
	}
	d.controller()
	no("no door", 69, "no door runs here, start dmc door")
	d.standDoor(w, "15m")
	no("no agent", 69, "no agent of linux-1 waits at the door")
	c.measuring(w.address, w.door, 0)
	p := c.begin("run")
	d.measured()
	d.standing()
	no("not allowed there", 3, "linux-1 says: the speed may not be measured on this computer")
	if _, errs, code := d.run("speedtest", "--socket", d.socket, "win-9"); code != 3 || !strings.Contains(errs, "no machine with the name win-9 has joined at the door") {
		t.Errorf("another machine: code %d, %s", code, errs)
	}

	// The day is used up, also for the agent that starts again.
	file := filepath.Join(filepath.Dir(c.file("key")), "speed.json")
	write := func(gb float64) {
		t.Helper()
		if err := os.WriteFile(file, fmt.Appendf(nil, `{"format":1,"day":%q,"bytes":%.0f}`, time.Now().Format(time.DateOnly), gb*1e9), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(3)
	c.measuring(w.address, w.door, 3)
	d.until("the agent has read the new number", func() string {
		_, errs, code := d.speedtest()
		if code != 75 || !strings.Contains(errs, "Try again tomorrow") {
			return fmt.Sprintf("code %d, %s", code, errs)
		}
		return ""
	})
	p.kill()
	d.until("the door has seen that", func() string {
		if m := d.at(); m.Stands {
			return "it stands"
		}
		return ""
	})
	c.begin("run")
	d.standing()
	no("the day is used up", 75, "Try again tomorrow")

	// Beside a job.
	write(0)
	d.again()
	d.client("linux.toml", "linux-1")
	seat := d.doAs("linux.toml", "lease --name smoke --project shop --desc Smoke --cpus 1 --mem 1g --runner linux-1", 0)
	no("a job", 75, "linux-1 has a seat for "+seat+" of shop. Try again when no job is there")
	r, errs, code := d.speedtest("--force")
	if code != 0 || r.Machine != "linux-1" || r.Format != 1 || r.To.Bits < 50e6 || r.From.Bits < 50e6 || r.To.Bytes > 1e9 || r.From.Bytes > 1e9 || time.Since(r.At) > time.Minute {
		t.Fatalf("code %d, %+v, %s", code, r, errs)
	}
	t.Logf("%+v", r)
	var used struct{ Bytes int64 }
	d.until("the agent has written down how much it was", func() string {
		b, _ := os.ReadFile(file)
		if json.Unmarshal(b, &used); used.Bytes < r.To.Bytes+r.From.Bytes || used.Bytes > 2e9 {
			return string(b)
		}
		return ""
	})
	no("at once again", 75, "the door rests after it. Try again in ", "--force")
	out, errs, code := d.run("speedtest", "linux-1", "--pass", "--socket", d.socket)
	if code != 0 || !strings.HasPrefix(out, `{"ok":false,"why":"a measurement has just ended`) || !strings.Contains(out, `"lacks":"time"`) || errs != "" {
		t.Errorf("--pass: code %d, %s%s", code, out, errs)
	}
}

// The two programs as they are, with all their times. Not parallel: these agents look for each other on this computer.
func TestSpeedtestForReal(t *testing.T) {
	if agent == "" {
		t.Skip("DMC_TEST_AGENT names no program")
	}
	d := newDesk(t)
	c := d.computerWith("far", agent)
	w := d.knows(c.key())
	d.realDoor(w)
	c.measuring(w.address, w.door, 10)
	p := c.begin("run")
	d.until("the agent waits at the door", func() string {
		if s := p.text(); strings.Contains(s, "no agent runs inside WSL") {
			t.Skip(s)
		}
		if m := d.at(); !m.Stands {
			return fmt.Sprintf("%+v", m)
		}
		return ""
	})
	out, errs, code := d.run("speedtest", "linux-1", "--force", "--socket", d.socket)
	if lines := strings.Split(out, "\n"); code != 0 || len(lines) != 5 || !strings.HasPrefix(lines[0], "to the agent ") || !strings.HasPrefix(lines[1], "from the agent ") || !strings.HasPrefix(lines[2], "round trip ") {
		t.Fatalf("code %d, %s%s", code, out, errs)
	}
	t.Log("\n" + out)
}

// Whoever stops the command stops the measurement, also behind an ssh, where only stdin ends.
func TestSpeedtestIsStopped(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	c := d.computer("far")
	w := d.knows(c.key())
	d.standDoor(w, "15m")
	n := d.narrow(w.address, 20e6)
	c.measuring(n.l.Addr().String(), w.door, 10)
	c.begin("run")
	d.standing()
	p := &process{d: d, ended: make(chan struct{}), cmd: d.command(t.Context(), "none.toml", "speedtest", "linux-1", "--pass", "--socket", d.socket)}
	in, err := p.cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	d.watch(p)
	d.until("it has begun", func() string {
		if p.out.String() != `{"ok":true}`+"\n" {
			return p.out.String()
		}
		return ""
	})
	time.Sleep(time.Second)
	in.Close()
	began := time.Now()
	p.code()
	_, errs, code := d.speedtest("--force")
	if took := time.Since(began); took > 3*time.Second || code != 75 || !strings.Contains(errs, "the door rests") {
		t.Errorf("after %s: code %d, %s", took, code, errs)
	}
}
