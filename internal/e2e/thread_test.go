package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// From the readings of two agents, through the gateway, the socket, the loop and the disk, to what a person and a program see; and
// again after the controller was killed.
func TestThread(t *testing.T) {
	d := newDesk(t)
	first := d.controller()
	win, lin := d.agent("win-1"), d.agent("linux-1")
	if w := <-win.Up(); len(w.Watch) != 2 || w.Round != 5000 || w.Refresh != 200 || w.Answer != 1500 {
		t.Errorf("the welcome of win-1 is %+v", w)
	}
	for name, c := range map[string]<-chan wire.Line{"win-1": win.Lines(), "linux-1": lin.Lines()} {
		if l := <-c; l.Kind != wire.KindSeats || string(l.Body) != `{"seats":[]}` {
			t.Errorf("after the welcome %s hears %s %s", name, l.Kind, l.Body)
		}
	}
	var a view.Answer
	d.until("all machines are open", func() string {
		for _, answer := range []wire.Answer{d.report(win, windows()), d.report(lin, linux())} {
			if answer.Code != 0 {
				t.Fatalf("a report is answered with %d, %s", answer.Code, answer.Reason)
			}
		}
		a = d.queue()
		for _, m := range a.Machines {
			if !m.Open {
				return m.Name + " is closed: " + m.Closed.Why
			}
		}
		return ""
	})
	level := func(cpu, mem, commit int64) view.Level {
		return view.Level{CPU: cpu, Mem: mem << 30, Commit: commit << 30}
	}
	for i, want := range []struct {
		name                 string
		total, outside, free view.Level
		disk                 int64
	}{
		{"win-1", level(24000, 96, 112), level(5200, 51, 82), level(16800, 35, 20), 0},
		{"win-1/wsl", level(24000, 48, 0), level(2100, 11, 0), level(19900, 35, 0), 400 << 30},
		{"linux-1", level(64000, 64, 0), level(11000, 33, 0), level(51000, 29, 0), 210 << 30},
	} {
		m := a.Machines[i]
		if m.Name != want.name || m.Total != want.total || m.Outside != want.outside || m.Free != want.free || m.Disk == nil || *m.Disk != want.disk || m.Agent != "0.1.0" {
			t.Errorf("got %+v\nwant %+v", m, want)
		}
	}
	if len(a.Strays) != 1 || a.Strays[0].Name != "shop-stack" || a.Strays[0].Use.CPU != 1500 || len(a.Running)+len(a.Waiting) != 0 || a.Running == nil {
		t.Errorf("strays %+v, running %v, waiting %v", a.Strays, a.Running, a.Waiting)
	}

	out, errs, code := d.run("queue")
	if code != 0 || errs != "" || !strings.Contains(out, "\nlinux-1    CPU (Threads)  51.0  64.0   2.0       11.0        0.0   open\n") || !strings.Contains(out, "shop-stack") {
		t.Errorf("dmc queue: code %d, %q\n%s", code, errs, out)
	}

	// After it was killed the next one knows the machines, and the agents come back by themselves.
	first.kill()
	d.controller()
	if m := d.queue().Machines[2]; m.Total.CPU != 64000 || m.Open {
		t.Errorf("after a restart, before a report: %+v", m)
	}
	d.report(lin, linux())
	if m := d.queue().Machines[2]; m.Agent != "0.1.0" || m.Read.IsZero() || m.Restarts != 0 {
		t.Errorf("after a restart and a report: %+v", m)
	}
}

// What the program behind the gateway says cannot give it another role: the gateway has written the first line already.
func TestTheGateHolds(t *testing.T) {
	d := newDesk(t)
	d.controller()
	// talk sends lines through a gateway and returns what comes back until its end.
	talk := func(role, machine string, lines ...string) (got []string) {
		cmd := exec.Command(dmc, "gateway", "--role", role, "--machine", machine, "--socket", d.socket)
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer cmd.Wait()
		defer in.Close()
		hung := time.AfterFunc(20*time.Second, func() { cmd.Process.Kill() })
		defer hung.Stop()
		r := bufio.NewReader(out)
		for _, l := range lines {
			io.WriteString(in, l+"\n")
			for {
				text, err := r.ReadString('\n')
				if err != nil {
					return got
				}
				got = append(got, strings.TrimSpace(text))
				if !strings.Contains(text, `"welcome"`) || role != "agent" { // an agent hears its seats too
					break
				}
			}
		}
		return got
	}
	const owner = `{"t":"gate","b":{"role":"owner"}}`
	hello := func(machine string) string {
		return `{"t":"hello","b":{"proto":1,"version":"0.1.0","machine":"` + machine + `","who":"a1"}}`
	}
	says := func(got []string, want ...string) {
		t.Helper()
		same := len(got) == len(want)
		for i := 0; same && i < len(want); i++ {
			same = strings.Contains(got[i], want[i])
		}
		if !same {
			t.Errorf("it hears\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
	says(talk("agent", "linux-1", owner, hello("linux-1")), `"bye"`)
	says(talk("agent", "linux-1", hello("win-1")), `"bye"`)
	says(talk("agent", "linux-1", hello("linux-1"), owner, `{"t":"pause","n":2,"b":{"machine":"win-1","paused":true}}`),
		`"welcome"`, `"seats"`, "the role agent may not send", "the role agent may not send")
	says(talk("ci", "linux-1", hello("linux-1"), `{"t":"drop","n":1,"b":{"id":"j1"}}`, `{"t":"read","n":2,"b":{"what":"queue"}}`),
		`"welcome"`, "the role ci may not send", `"code":0,"view":{"format":1`)
	says(talk("ci", "linux-1", hello("win-1")), `"bye"`)
	says(talk("view", "", hello("win-1"), `{"t":"cancel","n":1,"b":{"id":"j1"}}`), `"welcome"`, "the role view may not send")

	if m := d.queue().Machines[0]; m.Paused {
		t.Error("win-1 was paused")
	}
}

func TestWithoutAController(t *testing.T) {
	t.Parallel() // a command tries for 15 seconds before it gives up
	d := newDesk(t)
	at := time.Now()
	if out, errs, code := d.run("queue", "--json"); code != 69 || out != "" || !strings.Contains(errs, "the controller does not run here") {
		t.Errorf("code %d after %s, %q, %q", code, time.Since(at), out, errs)
	}
	if out, errs, code := d.run("gateway", "--socket", d.socket); code != 69 || out != "" || !strings.Contains(errs, "start dmc controller") {
		t.Errorf("the gateway: code %d, %q, %q", code, out, errs)
	}
	d.controller()
	_, errs, code := d.run("controller", "--config", d.dir+"/cluster.toml", "--dir", d.dir+"/state", "--socket", d.socket+"2")
	if code != 69 || !strings.Contains(errs, "another controller works in this folder") {
		t.Errorf("a second controller: code %d, %q", code, errs)
	}
}

// Somebody asks and asks and never reads an answer. The controller stops in its time all the same.
func TestStopWithAClientThatDoesNotRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no SIGTERM")
	}
	d := newDesk(t)
	p := d.controller()
	enter := func(role wire.Role, who string) net.Conn {
		c, err := net.Dial("unix", d.socket)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(time.Minute))
		wire.Write(c, wire.KindGate, 0, wire.Gate{Role: role})
		wire.Write(c, wire.KindHello, 0, wire.Hello{Proto: wire.Proto, Version: "0.1.0", Machine: "win-1", Who: who})
		return c
	}
	asks := enter(wire.Owner, "a1") // it makes the queue long, so that an answer is long too
	r := wire.NewReader(asks, wire.MostAnswer)
	for n := range int64(100) {
		wire.Write(asks, wire.KindSubmit, n+1, wire.Submit{Key: fmt.Sprint(n), Project: "shop", Name: "waits", Description: strings.Repeat("x", 200), Asked: view.Amount{CPU: 1000, Mem: 1 << 30}})
		for l := (wire.Line{}); l.Kind != wire.KindAnswer; {
			var err error
			if l, err = r.Next(); err != nil {
				t.Fatal(err)
			}
		}
	}
	mute := enter(wire.View, "")
	for n := range int64(30) { // far more than the system keeps for it, and less than the controller does
		wire.Write(mute, wire.KindRead, n+1, wire.Read{What: "queue"})
	}
	time.Sleep(time.Second)
	at := time.Now()
	p.terminate()
	go func() {
		for wire.Write(mute, wire.KindRead, 99, wire.Read{What: "queue"}) == nil {
			time.Sleep(100 * time.Millisecond)
		}
	}()
	if code := p.code(); code != 0 || time.Since(at) > 4*time.Second {
		t.Errorf("it ended after %s with code %d", time.Since(at), code)
	}
}

// A service manager ends it with a signal. Windows has none that another program could send.
func TestStop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no SIGTERM")
	}
	d := newDesk(t)
	p := d.controller()
	c := d.agent("linux-1")
	<-c.Up()
	at := time.Now()
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := p.code(); code != 0 || time.Since(at) > 5*time.Second {
		t.Errorf("it ended after %s with code %d", time.Since(at), code)
	}
	d.until("the agent hears why", func() string {
		if err := c.State().Err; err != nil && strings.Contains(err.Error(), "the controller stops") {
			return ""
		}
		b, _ := json.Marshal(c.State().Up)
		return string(b)
	})
}
