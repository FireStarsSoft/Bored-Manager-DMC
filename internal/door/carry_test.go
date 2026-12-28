package door

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

const (
	wantStand = `{"want":"stand"}` + "\n"
	ping      = `{"ping":1}` + "\n"
	ownerOK   = `{"ok":true}` + "\n"
)

func wantCarry(token string) string { return `{"want":"carry","token":"` + token + `"}` + "\n" }

func carryTo(machine string) string { return `{"want":"carry","machine":"` + machine + `"}` + "\n" }

// called returns the token of the last of so many calls that an agent has got.
func (d *desk) called(stand *peer, n int) string {
	d.Helper()
	var calls []wire.DoorLine
	for line := range strings.Lines(stand.text()) {
		var l wire.DoorLine
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			d.Fatal(err)
		}
		if l.Do != "" {
			calls = append(calls, l)
		}
	}
	if len(calls) != n {
		d.Fatalf("%d calls, want %d: %q", len(calls), n, stand.text())
	}
	if l := calls[n-1]; l.Do != "carry" || len(l.Token) < 22 {
		d.Fatalf("the call is %+v", l)
	}
	return calls[n-1].Token
}

// carried opens a way through the agent that stands, and returns both ends.
func (d *desk) carried(stand *peer) (owner, agent *peer) {
	d.Helper()
	n := strings.Count(stand.text(), `"do"`)
	owner = d.ask(carryTo("win-2"))
	agent = d.signIn(d.agents["win-2"], wantCarry(d.called(stand, n+1)))
	if owner.text() != ownerOK || agent.text() != welcome {
		d.Fatalf("the owner gets %q, the agent %q", owner.text(), agent.text())
	}
	return owner, agent
}

func TestTheWaitingPath(t *testing.T) {
	work(t, nil, func(d *desk) {
		at := time.Now()
		p := d.signIn(d.agents["win-2"], wantStand+"{\"ping\":1}\nnonsense\n{\"later\":[1]}\n")
		time.Sleep(85 * time.Second)
		if got := p.text(); got != welcome+ping+ping {
			t.Errorf("after 85 seconds it has %q", got)
		}
		p.say(ping)
		time.Sleep(20 * time.Second)
		p.say(`{"ping"`) // half a line is no sign of life
		<-p.over
		if took := p.at.Sub(at); took != 175*time.Second {
			t.Errorf("the silent agent is cut after %s", took)
		}

		// With a ping in time it stays.
		p = d.signIn(d.agents["win-2"], wantStand)
		for range 1000 {
			time.Sleep(80 * time.Second)
			p.say(ping)
		}
		if p.ended() {
			t.Error("it was cut")
		}
		p.say(strings.Repeat("x", 2000))
		if !p.ended() {
			t.Error("a line without an end")
		}
	})
}

func TestOneStands(t *testing.T) {
	const yields = `{"want":"stand","yield":true}` + "\n"
	work(t, nil, func(d *desk) {
		k := d.agents["win-2"]
		first := d.signIn(k, wantStand)
		other := d.signIn(d.agents["linux-2"], wantStand)
		d.signIn(k, yields).refused("another agent")
		second := d.signIn(k, wantStand)
		if !first.ended() || second.ended() || other.ended() || second.text() != welcome {
			t.Error("the new one does not take the place of the old one")
		}
		// Two computers with one key would push each other out for ever if the one that has to go took this for a broken network.
		if got := first.text(); got != welcome+`{"no":"another agent of win-2 has taken this place"}`+"\n" {
			t.Errorf("the old one has heard %q", got)
		}
		d.ask(carryTo("win-2"))
		d.called(second, 1)
		second.conn.Close()
		synctest.Wait()
		if got := d.signIn(k, yields).text(); got != welcome {
			t.Errorf("one that yields, when nobody is there, gets %q", got)
		}
		for range 3 {
			d.signIn(k, wantStand)
		}
		d.signIn(k, wantStand).refused("6 times")
		d.report(wantReport) // reporting has a count of its own: an agent that comes back does both
	})
}

// The one that has to go gets its last word, but it cannot stay by not taking it, or by talking on.
func TestWhoIsReplacedGoes(t *testing.T) {
	work(t, nil, func(d *desk) {
		for _, talks := range []bool{false, true} {
			old := d.tls(d.agents["win-2"])
			io.WriteString(old, wantStand)
			if _, err := io.ReadFull(old, make([]byte, len(welcome))); err != nil {
				t.Fatal(err)
			}
			at := time.Now()
			d.signIn(d.agents["win-2"], wantStand)
			for talks && time.Since(at) < time.Minute {
				if _, err := io.WriteString(old, ping); err != nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			for time.Since(at) < time.Minute && open(d.Door) > 1 {
				time.Sleep(10 * time.Millisecond)
			}
			if took := time.Since(at); took > lastWords+100*time.Millisecond {
				t.Errorf("talks %v: it is gone after %s", talks, took)
			}
			old.Close()
			time.Sleep(time.Minute) // for the sign-ins
		}
	})
}

// open is how many connections the door has.
func open(d *Door) int {
	synctest.Wait()
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.open)
}

// What comes in one piece with the first line counts.
func TestTheFirstWordsOfWhoStands(t *testing.T) {
	work(t, nil, func(d *desk) {
		k := d.agents["win-2"]
		stand := d.signIn(k, wantStand)
		owner := d.ask(carryTo("win-2"))
		token := d.called(stand, 1)
		d.signIn(k, wantStand+`{"no":"no jobs here","token":"`+token+`"}`+"\n")
		time.Sleep(lastWords)
		owner.refused("win-2 says: no jobs here")
	})
}

// An agent that talks without end is held back, as one that reports is.
func TestTooMuchOnTheWaitingPath(t *testing.T) {
	work(t, nil, func(d *desk) {
		p := d.signIn(d.agents["win-2"], wantStand)
		at := time.Now()
		for range 100 {
			p.say(strings.Repeat("{}\n", 100)) // the pipe takes a piece when the one before was read
		}
		if took := time.Since(at); took < 300*time.Second {
			t.Errorf("ten thousand lines took %s", took)
		}
	})
}

func TestCarry(t *testing.T) {
	work(t, nil, func(d *desk) {
		k := d.agents["win-2"]
		stand := d.signIn(k, wantStand)
		owner := d.ask(carryTo("win-2") + "SSH-2.0-")
		token := d.called(stand, 1)
		if !strings.Contains(stand.text(), `{"do":"carry","machine":"win-2","token":"`+token+`"}`+"\n") {
			t.Errorf("the agent gets %q", stand.text())
		}
		if owner.text() != "" {
			t.Errorf("before the agent comes, the owner gets %q", owner.text())
		}
		time.Sleep(9 * time.Second)

		// Only the agent that was asked can use the token, and only once.
		d.signIn(d.agents["linux-2"], wantCarry(token)).refused("token")
		for _, invented := range []string{"", token[1:], token + "A", strings.Repeat("A", len(token))} {
			d.signIn(k, wantCarry(invented)).refused("token")
		}
		agent := d.signIn(k, wantCarry(token)+"SSH-2.0-there\n")
		d.signIn(k, wantCarry(token)).refused("token")
		owner.say("here\n")
		if got := agent.text(); got != welcome+"SSH-2.0-here\n" {
			t.Errorf("the agent gets %q", got)
		}
		if got := owner.text(); got != ownerOK+"SSH-2.0-there\n" {
			t.Errorf("the owner gets %q", got)
		}

		// It stays, however long nobody says anything, however many strangers come, and also when the waiting path is replaced.
		for range 40 {
			d.dial()
		}
		if stand.ended() {
			t.Error("strangers have pushed out the agent that stands")
		}
		d.signIn(k, wantStand)
		time.Sleep(24 * time.Hour)
		owner.say("still\n")
		if got := agent.text(); !strings.HasSuffix(got, "still\n") {
			t.Errorf("after a day: %q", got)
		}
		agent.conn.(*tls.Conn).NetConn().Close() // cut, without a word
		owner.say("anybody?\n")
		if !owner.ended() {
			t.Error("the agent is gone, and the owner does not hear of it")
		}
	})
}

func TestACarryThatDoesNotComeAbout(t *testing.T) {
	work(t, nil, func(d *desk) {
		k := d.agents["win-2"]
		if a := d.answers(carryTo("win-2")); a.OK || !strings.Contains(a.Why, "no agent of win-2 waits") || a.Lacks != LacksAgent {
			t.Errorf("without an agent: %+v", a)
		}
		if a := d.answers(carryTo("win-9")); a.OK || !strings.Contains(a.Why, "no machine with the name win-9") || a.Lacks != LacksMachine {
			t.Errorf("one that has not joined: %+v", a)
		}
		stand := d.signIn(k, wantStand)
		at := time.Now()
		owner := d.ask(carryTo("win-2"))
		token := d.called(stand, 1)
		stand.say(ping)
		<-owner.over
		owner.refused("within 10s")
		if took := owner.at.Sub(at); took < 10*time.Second || took > 11*time.Second {
			t.Errorf("the owner waits %s", took)
		}
		d.signIn(k, wantCarry(token)).refused("token") // too late

		owner = d.ask(carryTo("win-2"))
		token = d.called(stand, 2)
		no := `{"no":"no jobs here","token":"` + token + `"}` + "\n"
		d.signIn(d.agents["linux-2"], wantStand+no)
		stand.say(`{"no":"x","token":"invented"}` + "\n" + `{"no":"","token":"` + token + `"}` + "\n")
		if owner.text() != "" {
			t.Errorf("somebody else has said no: %q", owner.text())
		}
		stand.say(no)
		time.Sleep(lastWords)
		owner.refused("win-2 says: no jobs here")
		stand.say(no) // twice does no harm
		for text, want := range map[string]string{wire.NoSSH: LacksSSH, wire.NoPlace: LacksPlace, "its ssh server does not answer": ""} {
			owner := d.ask(carryTo("win-2"))
			n := strings.Count(stand.text(), `"do"`)
			b, err := json.Marshal(wire.DoorLine{No: text, Token: d.called(stand, n)})
			if err != nil {
				t.Fatal(err)
			}
			stand.say(string(b) + "\n")
			time.Sleep(lastWords)
			var a Answer
			if d.one(owner, &a); a.OK || a.Why != "win-2 says: "+text || a.Lacks != want {
				t.Errorf("%s: %+v", text, a)
			}
		}
		d.signIn(k, wantCarry(token)).refused("token")
		if stand.ended() {
			t.Error("the waiting path was cut")
		}
	})
}

func TestOnlySoManyCarries(t *testing.T) {
	work(t, nil, func(d *desk) {
		stand := d.signIn(d.agents["win-2"], wantStand)
		var owners, agents []*peer
		for range 7 {
			o, a := d.carried(stand)
			owners, agents = append(owners, o), append(agents, a)
		}
		d.ask(carryTo("win-2")) // one that only waits counts too
		d.called(stand, 8)
		if a := d.answers(carryTo("win-2")); a.OK || !strings.Contains(a.Why, "8 connections") || a.Lacks != LacksPlace {
			t.Errorf("the ninth: %+v", a)
		}
		if n := strings.Count(stand.text(), `"do"`); n != 8 {
			t.Errorf("the agent was called %d times", n)
		}
		for i := range agents {
			if owners[i].ended() || agents[i].ended() {
				t.Errorf("number %d was cut", i)
			}
		}
		owners[0].conn.Close()
		if !agents[0].ended() {
			t.Error("the owner is gone, and the agent does not hear of it")
		}
		d.carried(stand)
	})
	work(t, func(o *Options) { o.Limits.AllCarries = 3 }, func(d *desk) {
		stand := d.signIn(d.agents["win-2"], wantStand)
		other := d.signIn(d.agents["linux-2"], wantStand)
		d.carried(stand)
		d.carried(stand)
		d.ask(carryTo("linux-2"))
		d.called(other, 1)
		if a := d.answers(carryTo("linux-2")); a.OK || !strings.Contains(a.Why, "3 connections") || a.Lacks != LacksPlace {
			t.Errorf("the fourth of all: %+v", a)
		}
	})
}

// twoWay is a connection of which each side can end its half, as a pipe cannot.
type twoWay struct {
	net.Conn // from which it reads
	out      net.Conn
}

func newTwoWay() (here, there *twoWay) {
	a, b := net.Pipe()
	c, e := net.Pipe()
	return &twoWay{a, c}, &twoWay{e, b}
}

func (c *twoWay) Write(p []byte) (int, error) { return c.out.Write(p) }
func (c *twoWay) CloseWrite() error           { return c.out.Close() }
func (c *twoWay) Close() error                { return errors.Join(c.Conn.Close(), c.out.Close()) }
func (c *twoWay) SetDeadline(t time.Time) error {
	return errors.Join(c.Conn.SetReadDeadline(t), c.out.SetWriteDeadline(t))
}
func (c *twoWay) SetWriteDeadline(t time.Time) error { return c.out.SetWriteDeadline(t) }

// When the owner has ended his side, the agent may still say much, but not be silent without end: with its connections it would keep their
// places from everybody.
func TestAnAgentThatStaysAfterTheOwner(t *testing.T) {
	work(t, nil, func(d *desk) {
		stand := d.signIn(d.agents["win-2"], wantStand)
		// carried is a way between an owner and an agent that both do nothing by themselves.
		n := 0
		carried := func() (owner *twoWay, said *peer, agent *tls.Conn) {
			t.Helper()
			here, owner := newTwoWay()
			d.owner.conns <- here
			said = d.peer(owner)
			io.WriteString(owner, carryTo("win-2"))
			n++
			agent = d.tls(d.agents["win-2"])
			io.WriteString(agent, wantCarry(d.called(stand, n)))
			go io.Copy(io.Discard, agent) // it hears that the owner has ended, and does nothing about it
			if got := said.text(); got != ownerOK {
				t.Fatalf("the owner gets %q", got)
			}
			return owner, said, agent
		}
		carries := func() int { return d.answers(`{"want":"who"}` + "\n").Machines[0].Carries }

		// While the owner is there, silence is no fault.
		owner, said, agent := carried()
		for range 100 {
			time.Sleep(80 * time.Second)
			stand.say(ping)
		}
		must(t, owner.CloseWrite())
		want := ownerOK
		for range 100 { // much longer than the limit, but never silent for so long
			time.Sleep(80 * time.Second)
			stand.say(ping)
			if _, err := io.WriteString(agent, "more\n"); err != nil {
				t.Fatal(err)
			}
			want += "more\n"
		}
		if got := said.text(); got != want || said.ended() {
			t.Errorf("the owner has got %d bytes, want %d; it has ended: %v", len(got), len(want), said.ended())
		}
		at := time.Now()
		for time.Since(at) < 85*time.Second {
			time.Sleep(5 * time.Second)
		}
		if said.ended() || carries() != 1 {
			t.Error("it was cut too early")
		}
		stand.say(ping)
		time.Sleep(6 * time.Second)
		if !said.ended() || carries() != 0 {
			t.Error("the silent agent keeps its place")
		}
		agent.Close()

		// All places, and all owners gone.
		var agents []*tls.Conn
		for range 8 {
			owner, _, agent := carried()
			owner.Close()
			agents = append(agents, agent)
		}
		if n := carries(); n != 8 {
			t.Errorf("%d connections", n)
		}
		time.Sleep(80 * time.Second)
		stand.say(ping)
		time.Sleep(11 * time.Second)
		if n := carries(); n != 0 {
			t.Errorf("%d places are still taken", n)
		}
		for _, a := range agents {
			a.Close()
		}
	})
}

// An owner who has gone is not seen while the door waits for the agent to take what he has sent. So that wait has an end.
func TestAnAgentThatTakesNothing(t *testing.T) {
	work(t, nil, func(d *desk) {
		stand := d.signIn(d.agents["win-2"], wantStand)
		here, owner := newTwoWay()
		d.owner.conns <- here
		d.peer(owner)
		io.WriteString(owner, carryTo("win-2"))
		agent := d.tls(d.agents["win-2"])
		defer agent.Close()
		io.WriteString(agent, wantCarry(d.called(stand, 1)))
		if _, err := io.ReadFull(agent, make([]byte, len(welcome))); err != nil {
			t.Fatal(err)
		}
		go func() {
			for err := error(nil); err == nil; {
				_, err = owner.Write(make([]byte, 4<<10))
			}
		}()
		time.Sleep(time.Second)
		owner.Close()
		carries := func() int { return d.answers(`{"want":"who"}` + "\n").Machines[0].Carries }
		time.Sleep(80 * time.Second)
		if carries() != 1 {
			t.Error("it was cut too early")
		}
		time.Sleep(10 * time.Second)
		if carries() != 0 {
			t.Error("the owner is gone, and the place is still taken")
		}
	})
}

// Somebody may pause his ssh for as long as he likes.
func TestAnOwnerWhoPauses(t *testing.T) {
	work(t, nil, func(d *desk) {
		stand := d.signIn(d.agents["win-2"], wantStand)
		here, owner := net.Pipe()
		defer owner.Close()
		d.owner.conns <- here
		io.WriteString(owner, carryTo("win-2"))
		agent := d.signIn(d.agents["win-2"], wantCarry(d.called(stand, 1))+"much\n")
		b := make([]byte, len(ownerOK))
		if _, err := io.ReadFull(owner, b); err != nil || string(b) != ownerOK {
			t.Fatalf("the owner gets %q, %v", b, err)
		}
		time.Sleep(time.Hour)
		if _, err := io.ReadFull(owner, b[:5]); err != nil || string(b[:5]) != "much\n" || agent.ended() {
			t.Errorf("after an hour the owner gets %q, %v; the agent was cut: %v", b[:5], err, agent.ended())
		}
	})
}

// An agent that takes nothing on its waiting path holds nobody up but itself.
func TestAnAgentThatDoesNotListen(t *testing.T) {
	work(t, nil, func(d *desk) {
		conn := d.tls(d.agents["win-2"])
		io.WriteString(conn, wantStand)
		if _, err := io.ReadFull(conn, make([]byte, len(welcome))); err != nil {
			t.Fatal(err)
		}
		at := time.Now()
		owner := d.ask(carryTo("win-2"))
		<-owner.over
		owner.refused("within 10s")
		if took := owner.at.Sub(at); took > 11*time.Second {
			t.Errorf("the owner waits %s", took)
		}
		time.Sleep(15 * time.Second)
		if a := d.answers(`{"want":"who"}` + "\n"); a.Machines[0].Stands {
			t.Error("the door still counts on it")
		}
		conn.Close()
	})
}

func TestStopWithCarries(t *testing.T) {
	work(t, nil, func(d *desk) {
		stand := d.signIn(d.agents["win-2"], wantStand)
		owner, agent := d.carried(stand)
		waits := d.ask(carryTo("win-2"))
		d.called(stand, 2)
		at := time.Now()
		d.stop()
		<-d.ended
		if took := time.Since(at); took > 2*lastWords {
			t.Errorf("it took %s", took)
		}
		for i, p := range []*peer{stand, owner, agent, waits} {
			if !p.ended() {
				t.Errorf("connection %d is still open", i)
			}
		}
	})
}

// With real sockets, as pipes have no half: each side can end what it says and still hear all of the other. The socket of the owner
// works before the door has an address.
func TestHalfClose(t *testing.T) {
	short, err := os.MkdirTemp("", "dmc-test-") // the path of a socket has little room
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(short) })
	path := filepath.Join(short, "run", SocketName)
	owner, err := link.Listen(path)
	must(t, err)
	outside, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer outside.Close()
	dir, k := t.TempDir(), newKey(t)
	_, p, err := openFolder(dir)
	must(t, err)
	must(t, p.set("win-2", k.Fingerprint(), "anna", time.Now()))
	open := make(chan struct{})
	d, err := New(Options{Folder: dir, Address: outside.Addr().String(), Owner: owner, Limits: DefaultLimits(), Log: func(string) {},
		Listen: func() (net.Listener, error) { <-open; return outside, nil }})
	must(t, err)
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { d.Serve(ctx); close(ended) }()
	defer func() {
		stop()
		<-ended
		if _, err := os.Lstat(path); err == nil {
			t.Error("the socket is still there")
		}
	}()
	ask := func(text string) (*net.UnixConn, *bufio.Reader, Answer) {
		t.Helper()
		conn, err := net.Dial("unix", path)
		must(t, err)
		t.Cleanup(func() { conn.Close() })
		conn.SetDeadline(time.Now().Add(20 * time.Second))
		_, err = io.WriteString(conn, text)
		must(t, err)
		r := bufio.NewReader(conn)
		line, err := r.ReadBytes('\n')
		must(t, err)
		var a Answer
		must(t, json.Unmarshal(line, &a))
		return conn.(*net.UnixConn), r, a
	}
	if _, _, a := ask(`{"want":"who"}` + "\n"); !a.OK || len(a.Machines) != 1 {
		t.Errorf("before it listens: %+v", a)
	}
	close(open)

	dial := func(first string) (io.ReadWriteCloser, *bufio.Reader, func() error) {
		conn, err := net.Dial("tcp", outside.Addr().String())
		if err != nil {
			t.Error(err)
			return nil, nil, nil
		}
		conn.SetDeadline(time.Now().Add(20 * time.Second))
		c, err := k.Connect(ctx, conn, []pin.Fingerprint{d.Fingerprint()})
		if err != nil {
			t.Error(err)
			return nil, nil, nil
		}
		io.WriteString(c, first)
		r := bufio.NewReader(c)
		if line, err := r.ReadString('\n'); line != welcome {
			t.Errorf("the agent gets %q, %v", line, err)
		}
		return c, r, c.CloseWrite
	}
	_, calls, _ := dial(wantStand)
	const size = 8 << 20
	for _, ownerFirst := range []bool{true, false} {
		// The agent reads to the end, then answers; or the other way round.
		agentGot := make(chan string, 1)
		go func() {
			line, err := calls.ReadBytes('\n')
			var l wire.DoorLine
			if err != nil || json.Unmarshal(line, &l) != nil {
				t.Errorf("the call: %q, %v", line, err)
			}
			c, r, end := dial(wantCarry(l.Token))
			defer c.Close()
			read := func() {
				b, err := io.ReadAll(r)
				agentGot <- fmt.Sprint(len(b), err)
			}
			if ownerFirst {
				read()
			}
			io.WriteString(c, strings.Repeat("a", size))
			if err := end(); err != nil {
				t.Error(err)
			}
			if !ownerFirst {
				read()
			}
		}()
		conn, r, a := ask(carryTo("win-2"))
		if !a.OK {
			t.Fatalf("%+v", a)
		}
		ownerGot := ""
		read := func() {
			b, err := io.ReadAll(r)
			ownerGot = fmt.Sprint(len(b), err)
		}
		if !ownerFirst {
			read()
		}
		io.WriteString(conn, strings.Repeat("o", size))
		must(t, conn.CloseWrite())
		if ownerFirst {
			read()
		}
		want := fmt.Sprint(size, nil)
		if got := <-agentGot; got != want || ownerGot != want {
			t.Errorf("the owner first %v: the agent has got %s, the owner %s, want %s", ownerFirst, got, ownerGot, want)
		}
		conn.Close()
	}
}
