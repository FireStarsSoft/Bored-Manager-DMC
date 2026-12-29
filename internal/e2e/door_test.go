package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/door"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// way is what an agent knows of a door, and the door of the agent.
type way struct {
	address string
	door    pin.Fingerprint
	keys    map[string]pin.Key // by machine
}

// way makes the folder of a door that knows a key for each of these machines, and door.toml with a port that is free.
func (d *desk) way(machines ...string) *way {
	d.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		d.Fatal(err)
	}
	l.Close()
	w := &way{address: l.Addr().String(), keys: map[string]pin.Key{}}
	key, err := pin.OpenKey(filepath.Join(d.dir, "door", "door-key"))
	if err != nil {
		d.Fatal(err)
	}
	w.door = key.Fingerprint()
	var pins []string
	for _, m := range machines {
		w.keys[m] = d.key()
		pins = append(pins, fmt.Sprintf(`{"machine":%q,"role":"agent","key":%q,"since":"2026-12-28T10:00:00Z"}`, m, w.keys[m].Fingerprint()))
	}
	d.write("door/pins.json", `{"format":1,"pins":[`+strings.Join(pins, ",")+`]}`)
	d.write("door.toml", fmt.Sprintf("listen = %q\n", w.address))
	return w
}

func (d *desk) key() pin.Key {
	d.Helper()
	k, err := pin.NewKey()
	if err != nil {
		d.Fatal(err)
	}
	return k
}

// listens waits until a door does.
func (d *desk) listens(p *process, w *way) *process {
	d.Helper()
	d.until("the door listens", func() string {
		if strings.Contains(p.text(), "the door listens on "+w.address) {
			return ""
		}
		return "it has said: " + p.text()
	})
	return p
}

// dial opens a connection with a key, up to the first line.
func (w *way) dial(ctx context.Context, k pin.Key) (*tls.Conn, error) {
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", w.address)
	if err != nil {
		return nil, err
	}
	t, err := k.Connect(ctx, conn, []pin.Fingerprint{w.door})
	if err != nil {
		conn.Close()
	}
	return t, err
}

// outside is a connection to the door after its answer.
type outside struct {
	net.Conn
	r *bufio.Reader // has what came with the answer
}

func (o outside) Read(b []byte) (int, error) { return o.r.Read(b) }

// dialer is what an agent has in place of ssh.
func (w *way) dialer(k pin.Key) link.Dialer {
	return func(ctx context.Context) (io.ReadWriteCloser, error) {
		ctx, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		t, err := w.dial(ctx, k)
		if err != nil {
			return nil, err
		}
		o, err := first(t, `{"want":"report"}`+"\n")
		if err != nil {
			t.Close()
			return nil, err
		}
		return o, nil
	}
}

// first sends this and reads the answer of the door. An answer without ok is an error.
func first(t *tls.Conn, text string) (o outside, err error) {
	t.SetDeadline(time.Now().Add(20 * time.Second))
	defer t.SetDeadline(time.Time{})
	_, sent := io.WriteString(t, text) // the door may have answered before it has taken all of it
	o = outside{Conn: t, r: bufio.NewReader(t)}
	line, err := o.r.ReadBytes('\n')
	if err != nil {
		return o, errors.Join(sent, err)
	}
	var a wire.DoorAnswer
	if err := json.Unmarshal(line, &a); err != nil {
		return o, err
	}
	if !a.OK {
		return o, errors.New("the door says: " + a.Why)
	}
	return o, nil
}

// owner asks the door over its own socket. When it has said yes to a carry, the connection goes on.
func (d *desk) owner(ask door.Ask) (outside, door.Answer) {
	d.Helper()
	c, err := net.Dial("unix", filepath.Join(filepath.Dir(d.socket), door.SocketName))
	if err != nil {
		d.Fatal(err)
	}
	d.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(20 * time.Second))
	o, a, err := asks(c, ask)
	if err != nil {
		d.Fatal(err)
	}
	return o, a
}

func asks(c net.Conn, ask door.Ask) (o outside, a door.Answer, err error) {
	b, err := json.Marshal(ask)
	if err != nil {
		return o, a, err
	}
	if _, err := c.Write(append(b, '\n')); err != nil {
		return o, a, err
	}
	o = outside{Conn: c, r: bufio.NewReader(c)}
	line, err := o.r.ReadBytes('\n')
	if err != nil {
		return o, a, err
	}
	return o, a, json.Unmarshal(line, &a)
}

// code asks for a join code, and returns the text of its secret.
func (d *desk) code(w *way, machine string) string {
	d.Helper()
	_, a := d.owner(door.Ask{Want: door.AskCode, Machine: machine})
	j, err := pin.ReadJoin(a.Code)
	if err != nil || j.Address != w.address || j.Door != w.door || a.LeftS != 900 {
		d.Fatalf("%v; the code says %v, for %d s; %s", err, j, a.LeftS, a.Why)
	}
	return j.Secret.Text()
}

func joins(secret string) string {
	return fmt.Sprintf(`{"want":"join","secret":%q,"user":"anna"}`+"\n", secret)
}

// The agent as it is, with the real computer below it and the real door before the real controller. It lives through a controller that goes.
func TestAnAgentThroughTheDoor(t *testing.T) {
	d := newDesk(t)
	d.patient()
	w := d.way("linux-1")
	controller := d.controller()
	p := d.listens(d.start("door", "--config", filepath.Join(d.dir, "door.toml"), "--dir", filepath.Join(d.dir, "door"), "--socket", d.socket), w)
	if !strings.Contains(p.text(), w.door.String()) {
		t.Errorf("it does not say its key: %s", p.text())
	}
	var said text
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() {
		ended <- host.Run(ctx, "linux-1", conf.Agent{}, w.dialer(w.keys["linux-1"]), func(s string) { fmt.Fprintln(&said, s) })
	}()
	defer func() {
		stop()
		if err := <-ended; err != nil {
			t.Error(err)
		}
	}()
	d.measured()

	// The owner finds the door beside the controller, and a second one does not start there.
	if _, a := d.owner(door.Ask{Want: door.AskWho}); !a.OK || len(a.Machines) != 1 || a.Machines[0].Machine != "linux-1" || a.Machines[0].Reports != 1 {
		t.Errorf("who is there: %+v", a)
	}
	conn, err := w.dial(t.Context(), w.keys["linux-1"])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, fmt.Sprintf(`{"want":"check","secret":%q}`+"\n", d.code(w, "linux-1")))
	conn.SetDeadline(time.Now().Add(20 * time.Second))
	var check wire.DoorCheck
	if err := json.NewDecoder(conn).Decode(&check); err != nil || !check.OK || check.Version != release || !check.Controller {
		t.Errorf("check: %+v, %v", check, err)
	}
	if _, errs, code := d.run("door", "--config", filepath.Join(d.dir, "door.toml"), "--dir", filepath.Join(d.dir, "door"), "--socket", d.socket); code != 69 || !strings.Contains(errs, "another dmc answers") {
		t.Errorf("a second door: code %d, %s", code, errs)
	}

	if said := controller.text(); strings.Contains(said, "is gone") {
		t.Errorf("the controller has cut the agent: %s", said)
	}
	controller.kill()
	d.until("the door says that there is no controller", func() string {
		_, err := w.dialer(w.keys["linux-1"])(t.Context())
		if err == nil || !strings.Contains(err.Error(), "the controller does not answer") {
			return fmt.Sprint(err)
		}
		return ""
	})
	before := time.Now()
	d.controller()
	d.until("this computer is measured again", func() string {
		if m := d.queue().Machines[0]; !m.Read.After(before) {
			return fmt.Sprintf("%+v; the agent has said %s", m, said.String())
		}
		return ""
	})
	if runtime.GOOS != "windows" { // where a process can be asked to end
		p.terminate()
		if code := p.code(); code != 0 {
			t.Errorf("the door ends with code %d", code)
		}
	}
}

// The key alone says which machine this is and what it may do.
func TestAnAgentCannotBeSomebodyElse(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	w := d.way("linux-1")
	d.controller()
	d.listens(d.start("door", "--config", filepath.Join(d.dir, "door.toml"), "--dir", filepath.Join(d.dir, "door"), "--socket", d.socket), w)
	report, err := json.Marshal(windows())
	if err != nil {
		t.Fatal(err)
	}
	gate, hello := `{"t":"gate","b":{"role":"owner"}}`+"\n", `{"t":"hello","b":{"proto":1,"version":"0.2.0","machine":%q}}`+"\n"
	asReport := `{"t":"report","n":1,"b":` + string(report) + "}\n"
	for name, c := range map[string]struct {
		text, want string
		n          int // of the line that has it
	}{
		"a Gate as the owner":              {gate + fmt.Sprintf(hello, "win-1") + asReport, "the program has to begin with hello", 1},
		"the name of another machine":      {fmt.Sprintf(hello, "win-1") + asReport, `this key is for the machine \"linux-1\"`, 1},
		"a command of the owner":           {fmt.Sprintf(hello, "linux-1") + `{"t":"pause","n":1,"b":{"machine":"win-1","paused":true}}` + "\n", "the role agent may not send", 3},
		"a report about another machine":   {fmt.Sprintf(hello, "linux-1") + asReport, `"code":2`, 3},
		"a Gate behind a hello that fits":  {fmt.Sprintf(hello, "linux-1") + gate, "the role agent may not send", 3},
		"a Gate as the owner, again later": {fmt.Sprintf(hello, "linux-1") + gate + `{"t":"pause","n":2,"b":{"machine":"win-1","paused":true}}` + "\n", "the role agent may not send", 4},
	} {
		var o outside
		d.until("the door lets the agent in", func() string { // it may still have the two connections before this one
			conn, err := w.dial(t.Context(), w.keys["linux-1"])
			if err != nil {
				return err.Error()
			}
			if o, err = first(conn, `{"want":"report"}`+"\n"+c.text); err != nil {
				conn.Close()
				return err.Error()
			}
			return ""
		})
		o.SetDeadline(time.Now().Add(20 * time.Second))
		var got string
		var err error
		for range c.n {
			if got, err = o.r.ReadString('\n'); err != nil {
				break
			}
		}
		if err != nil || !strings.Contains(got, c.want) {
			t.Errorf("%s: %v, %q, want %q", name, err, got, c.want)
		}
		o.Close()
		for _, m := range d.queue().Machines {
			if m.Name == "win-1" && (!m.Read.IsZero() || m.Paused) {
				t.Errorf("%s: win-1 was changed: %+v", name, m)
			}
		}
	}
}

// ---- strangers, and an agent that is not one ----

// standDoor is a door as dmc door is one, with less time for those who say nothing. A fourth word is how long a code is good for; that one
// also gives more signs of life.
func standDoor(args []string) int {
	limits := door.DefaultLimits()
	limits.Handshake, limits.First = 2*time.Second, 4*time.Second
	limits.Pair = 2 * time.Second
	if len(args) > 3 {
		limits.Code, _ = time.ParseDuration(args[3])
		limits.Ping, limits.Silent = 500*time.Millisecond, 3*time.Second
	}
	say := func(text string) { fmt.Fprintln(os.Stderr, text) }
	owner, err := link.Listen(filepath.Join(filepath.Dir(args[1]), door.SocketName))
	if err != nil {
		say(err.Error())
		return 1
	}
	d, err := door.New(door.Options{Folder: args[0], Socket: args[1], Owner: owner, Address: args[2], Version: "9.9.9", Limits: limits, Log: say,
		Listen: func() (net.Listener, error) { return net.Listen("tcp", args[2]) }})
	if err != nil {
		say(err.Error())
		return 1
	}
	d.Serve(context.Background())
	return 0
}

// standDoor starts one and waits until it listens.
func (d *desk) standDoor(w *way, more ...string) *process {
	d.Helper()
	p := &process{d: d, ended: make(chan struct{})}
	p.cmd = d.command(context.Background(), "client.toml")
	p.cmd.Path, p.cmd.Args = d.self(), []string{"dmc", "stand-door", filepath.Join(d.dir, "door"), d.socket, w.address}
	p.cmd.Args = append(p.cmd.Args, more...)
	p.cmd.Env = append(p.cmd.Env, "GOMEMLIMIT=48MiB")
	return d.listens(d.watch(p), w)
}

// mostMemory is MemoryMax in dmc-door.service.
const mostMemory = 128 << 20

// What strangers and a broken agent can do to the door. After each of them the queue still answers, the agent that was there before has
// noticed nothing, and the door has neither filled the memory nor the log.
func TestHostilePeers(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	w := d.way("linux-1", "win-1")
	controller := d.controller()
	p := d.standDoor(w)

	good := link.Start(context.Background(), w.dialer(w.keys["linux-1"]), wire.Hello{Proto: wire.Proto, Version: "0.2.0", Machine: "linux-1"})
	defer good.Close()
	d.report(good, linux())
	since := good.State().Since
	bad := w.keys["win-1"] // the agent of win-1 is the broken one

	open := func(t *testing.T) net.Conn {
		t.Helper()
		c, err := net.Dial("tcp", w.address)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	sign := func(t *testing.T, k pin.Key) *tls.Conn {
		t.Helper()
		c, err := w.dial(t.Context(), k)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	// over waits until the door has ended a connection, and returns all that came from it.
	over := func(t *testing.T, c net.Conn, within time.Duration) string {
		t.Helper()
		c.SetReadDeadline(time.Now().Add(within))
		b, err := io.ReadAll(c)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("after %s the connection is still open, with %.100q", within, b)
		}
		return string(b)
	}
	refuses := func(t *testing.T, c *tls.Conn, text, why string) {
		t.Helper()
		if _, err := first(c, text); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%.40q: %v, want %q", text, err, why)
		}
		c.Close()
	}
	const (
		silence = 3500 * time.Millisecond // for a handshake that does not come
		first1  = 5500 * time.Millisecond // for a first line that does not
		hello   = `{"t":"hello","b":{"proto":1,"version":"0.2.0","machine":"win-1"}}` + "\n"
	)
	drip := func(c net.Conn, text string) {
		for i := range text {
			if _, err := io.WriteString(c, text[i:i+1]); err != nil {
				return
			}
			time.Sleep(time.Second)
		}
	}

	for _, c := range []struct {
		name string
		do   func(t *testing.T)
	}{
		{"silent from the start", func(t *testing.T) {
			var all []net.Conn
			for range 20 {
				all = append(all, open(t))
			}
			for _, c := range all {
				over(t, c, silence)
			}
		}},
		{"a byte each second", func(t *testing.T) {
			shake, web, line := open(t), open(t), sign(t, bad)
			go drip(shake, "\x16\x03\x01\x02\x00\x01\x00\x01\xfc")
			go drip(web, "GET /index.html")
			go drip(line, `{"want":"report"}`)
			over(t, shake, silence)
			over(t, web, first1)
			over(t, line, first1)
		}},
		{"two hundred at once", func(t *testing.T) {
			for range 200 {
				open(t)
			}
			// They all wait. An agent that comes now gets in all the same.
			if _, err := first(sign(t, bad), `{"want":"report"}`+"\n"); err != nil {
				t.Error(err)
			}
		}},
		{"unknown keys", func(t *testing.T) {
			for range 50 {
				c, err := w.dial(t.Context(), d.key())
				if err != nil {
					continue // it can hear of it at once
				}
				io.WriteString(c, `{"want":"report"}`+"\n"+hello)
				if got := over(t, c, silence); got != "" {
					t.Errorf("a stranger gets %q", got)
				}
				c.Close()
			}
		}},
		{"noise in place of a handshake", func(t *testing.T) {
			for _, text := range []string{"\x16", "\x16\x03\x01\xff\xff", "\x16\x03\x01\x40\x00\x01\xff\xff\xff", "\x16\x03\x03\x00\x01\x00"} {
				c := open(t)
				c.SetWriteDeadline(time.Now().Add(silence))
				io.WriteString(c, text+strings.Repeat("x", 1<<20))
				over(t, c, silence)
			}
		}},
		{"a first line of a megabyte", func(t *testing.T) {
			_, err := first(sign(t, bad), `{"want":"`+strings.Repeat("x", 1<<20))
			if err == nil || !strings.Contains(err.Error(), "longer than 1024 bytes") {
				t.Errorf("the answer is %v", err)
			}
		}},
		{"a report right behind the first line", func(t *testing.T) {
			b, err := json.Marshal(windows())
			if err != nil {
				t.Fatal(err)
			}
			o, err := first(sign(t, bad), `{"want":"report"}`+"\n"+hello+`{"t":"report","n":7,"b":`+string(b)+"}\n")
			if err != nil {
				t.Fatal(err)
			}
			o.SetReadDeadline(time.Now().Add(20 * time.Second))
			for {
				line, err := o.r.ReadString('\n')
				if err != nil {
					t.Fatal(err)
				}
				if strings.HasPrefix(line, `{"t":"answer","n":7,`) {
					if !strings.Contains(line, `"code":0`) {
						t.Errorf("the answer is %s", line)
					}
					return
				}
			}
		}},
		{"words of the owner", func(t *testing.T) {
			const owner = `{"t":"gate","b":{"role":"owner"}}` + "\n" + `{"t":"hello","b":{"proto":1,"machine":"win-1"}}` + "\n" + `{"t":"pause","n":1,"b":{"machine":"win-1","paused":true}}` + "\n"
			c := open(t)
			io.WriteString(c, owner)
			if got := over(t, c, first1); !strings.HasPrefix(got, "HTTP/1.1 404 ") || strings.Contains(got, `"t":`) {
				t.Errorf("without TLS: %q", got)
			}
			if _, err := first(sign(t, bad), owner); err == nil || !strings.Contains(err.Error(), "does not know what") {
				t.Errorf("with the key of an agent: %v", err)
			}
			for _, m := range d.queue().Machines {
				if m.Paused {
					t.Errorf("%s is paused", m.Name)
				}
			}
		}},
		{"strange HTTP", func(t *testing.T) {
			for _, text := range []string{"GET / HTTP/1.1\r\nHost: x\r\n\r\n", "GET /l HTTP/1.1\r\n\r\n", "GET /../../door-key HTTP/1.1\r\n\r\n",
				"PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n", "\r\n\r\n", "\x00\n", "GET / HTTP/1.1\r\n" + strings.Repeat("X: y\r\n", 100_000)} {
				c := open(t)
				go io.WriteString(c, text)
				if got := over(t, c, first1); !strings.HasPrefix(got, "HTTP/1.1 404 ") {
					t.Errorf("%.30q gets %q", text, got)
				}
			}
			half := open(t)
			io.WriteString(half, "GET /w")
			over(t, half, first1)
		}},
		{"ten thousand lines a second", func(t *testing.T) {
			o, err := first(sign(t, bad), `{"want":"report"}`+"\n"+hello)
			if err != nil {
				t.Fatal(err)
			}
			end := time.Now().Add(4 * time.Second)
			go func() {
				o.SetWriteDeadline(end)
				many := bytes.Repeat([]byte("{}\n"), 100)
				for time.Now().Before(end) {
					if _, err := o.Write(many); err != nil {
						return // the door does not take so many
					}
					time.Sleep(10 * time.Millisecond)
				}
			}()
			o.SetReadDeadline(end)
			b, _ := io.ReadAll(o)
			if n := bytes.Count(b, []byte("not a message")); n < 30 || n > 30*6 {
				t.Errorf("the controller has got %d lines in 4 seconds", n)
			}
		}},
		{"signing in again and again", func(t *testing.T) {
			in := 0
			for range 60 {
				conn, err := w.dial(t.Context(), bad)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := first(conn, `{"want":"report"}`+"\n"+hello); err == nil {
					in++
				} else if !strings.Contains(err.Error(), "6 times within a minute") && !strings.Contains(err.Error(), "connections here already") {
					t.Error(err)
				}
				conn.Close()
			}
			if in > 6 {
				t.Errorf("it was let in %d times", in)
			}
		}},
		{"codes that are wrong, or were used", func(t *testing.T) {
			secret, k := d.code(w, "win-2"), d.key()
			wrong := pin.Secret{1}.Text()
			for range 50 {
				refuses(t, sign(t, k), joins(wrong), "this code is not valid")
			}
			refuses(t, sign(t, k), joins(strings.Repeat("x", 100)), "not the secret")
			if _, err := first(sign(t, k), joins(secret)); err != nil {
				t.Fatal(err)
			}
			refuses(t, sign(t, k), joins(secret), "this code was used")
			late := d.key() // it hears that somebody was faster, and nothing else
			refuses(t, sign(t, late), joins(secret), "this code was used")
			refuses(t, sign(t, late), joins(wrong), "this code is not valid")
			refuses(t, sign(t, late), `{"want":"report"}`+"\n"+hello, "does not know this key")
		}},
		{"many sides with one code at once", func(t *testing.T) {
			secret := joins(d.code(w, "win-2"))
			var conns []*tls.Conn
			for range 20 {
				conns = append(conns, sign(t, d.key()))
			}
			said := make(chan error, len(conns))
			for _, c := range conns {
				go func() {
					_, err := first(c, secret)
					said <- err
				}()
			}
			in := 0
			for range conns {
				if err := <-said; err == nil {
					in++
				} else if !strings.Contains(err.Error(), "this code was used") {
					t.Error(err)
				}
			}
			if in != 1 {
				t.Errorf("%d were let in", in)
			}
		}},
		{"an unknown key while a code is open", func(t *testing.T) {
			secret := d.code(w, "win-2")
			k := d.key()
			for _, want := range []string{"report", "stand", "carry", "speed", "test", "code", "who", "remove", ""} {
				text := fmt.Sprintf(`{"want":%q,"secret":%q,"token":"x","machine":"linux-1"}`+"\n", want, secret)
				refuses(t, sign(t, k), text+hello, "does not know this key")
			}
		}},
		{"tokens that are not good", func(t *testing.T) {
			calls, err := first(sign(t, bad), `{"want":"stand"}`+"\n")
			if err != nil {
				t.Fatal(err)
			}
			carry := func(token string) string { return fmt.Sprintf(`{"want":"carry","token":%q}`+"\n", token) }
			// call is the owner, who asks for win-1. It returns the token that the agent gets.
			type called struct {
				outside
				a   door.Answer
				err error
			}
			call := func() (string, <-chan called) {
				t.Helper()
				c, err := net.Dial("unix", filepath.Join(filepath.Dir(d.socket), door.SocketName))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { c.Close() })
				c.SetDeadline(time.Now().Add(20 * time.Second))
				back := make(chan called, 1)
				go func() {
					o, a, err := asks(c, door.Ask{Want: door.AskCarry, Machine: "win-1"})
					back <- called{o, a, err}
				}()
				var l wire.DoorLine
				calls.SetReadDeadline(time.Now().Add(20 * time.Second))
				line, err := calls.r.ReadBytes('\n')
				if err != nil || json.Unmarshal(line, &l) != nil || l.Do != wire.DoCarry || l.Machine != "win-1" {
					t.Fatalf("the call is %q, %v", line, err)
				}
				return l.Token, back
			}

			const none = "nobody waits for this token"
			var ends []outside
			for i := range 8 {
				token, back := call()
				if i == 0 {
					refuses(t, sign(t, bad), carry("AAAAAAAAAAAAAAAAAAAAAAAAAA"), none)
					refuses(t, sign(t, w.keys["linux-1"]), carry(token), none)
				}
				agent, err := first(sign(t, bad), carry(token)+"there\n")
				if err != nil {
					t.Fatal(err)
				}
				if i == 0 {
					refuses(t, sign(t, bad), carry(token), none)
				}
				owner := <-back
				if owner.err != nil || !owner.a.OK {
					t.Fatalf("%v, %+v", owner.err, owner.a)
				}
				if line, err := owner.r.ReadString('\n'); line != "there\n" {
					t.Errorf("the owner gets %q, %v", line, err)
				}
				agent.SetReadDeadline(time.Now().Add(20 * time.Second))
				ends = append(ends, owner.outside, agent)
			}
			if _, a := d.owner(door.Ask{Want: door.AskCarry, Machine: "win-1"}); a.OK || !strings.Contains(a.Why, "8 connections") {
				t.Errorf("the ninth: %+v", a)
			}
			for i := 0; i < len(ends); i += 2 {
				io.WriteString(ends[i], "here\n")
				if line, err := ends[i+1].r.ReadString('\n'); line != "here\n" {
					t.Errorf("connection %d: %q, %v", i/2, line, err)
				}
			}
			for _, e := range ends {
				e.Close()
			}
			d.until("the places are free again", func() string {
				_, a := d.owner(door.Ask{Want: door.AskWho})
				for _, m := range a.Machines {
					if m.Machine == "win-1" && m.Carries == 0 {
						return ""
					}
				}
				return fmt.Sprintf("%+v", a)
			})
			token, back := call() // one for which nobody comes in time
			if owner := <-back; owner.a.OK || !strings.Contains(owner.a.Why, "has not come") {
				t.Errorf("%v, %+v", owner.err, owner.a)
			}
			refuses(t, sign(t, bad), carry(token), none)
		}},
		{"a machine that joins again with a new key", func(t *testing.T) {
			standing, err := first(sign(t, bad), `{"want":"stand"}`+"\n")
			if err != nil {
				t.Fatal(err)
			}
			k := d.key()
			if _, err := first(sign(t, k), joins(d.code(w, "win-1"))); err != nil {
				t.Fatal(err)
			}
			over(t, standing, silence)
			refuses(t, sign(t, bad), `{"want":"stand"}`+"\n", "does not know this key")
			if _, err := first(sign(t, k), `{"want":"report"}`+"\n"+hello); err != nil {
				t.Error(err)
			}
			bad = k
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			lines, others := strings.Count(p.text(), "\n"), strings.Count(controller.text(), "\n")
			c.do(t)
			d.queue()
			d.report(good, linux())
			if s := good.State(); !s.Up || s.Since != since {
				t.Errorf("the agent that was there before was cut: %+v", s)
			}
			if n := strings.Count(p.text(), "\n") - lines; n > 2 {
				t.Errorf("the door has written %d lines more: %s", n, p.text())
			}
			if n := strings.Count(controller.text(), "\n") - others; n > 15 {
				t.Errorf("the controller has written %d lines more: %s", n, controller.text())
			}
			n, err := peak(p.cmd.Process.Pid)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("the door has had %d MiB at most", n>>20)
			if n > mostMemory {
				t.Errorf("the door has had %d bytes", n)
			}
		})
	}
}

// The door is killed while machines join, again and again. Whoever was told that he has joined has, nobody else was lost, and it starts.
func TestHostilePeersWhileTheDoorIsKilled(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	w := d.way("linux-1", "win-1")
	last := w.keys["win-1"]
	for n := range 8 {
		p := d.standDoor(w)
		type joined struct{ said, asked pin.Key }
		end := make(chan joined, 1)
		began := make(chan struct{})
		go func() { // until the door is gone
			now := joined{last, last}
			defer func() { end <- now }()
			for i := 0; ; i++ {
				c, err := net.Dial("unix", filepath.Join(filepath.Dir(d.socket), door.SocketName))
				if err != nil {
					return
				}
				_, a, err := asks(c, door.Ask{Want: door.AskCode, Machine: "win-1"})
				c.Close()
				if err != nil {
					return
				}
				j, err := pin.ReadJoin(a.Code)
				k, err2 := pin.NewKey()
				if err != nil || err2 != nil {
					t.Error(err, err2)
					return
				}
				conn, err := w.dial(t.Context(), k)
				if err != nil {
					return
				}
				now.asked = k
				if i == 0 {
					close(began)
				}
				_, err = first(conn, joins(j.Secret.Text()))
				conn.Close()
				if err != nil {
					return
				}
				now.said = k
			}
		}()
		select {
		case <-began:
		case <-time.After(20 * time.Second):
			t.Fatal("nobody joins")
		}
		time.Sleep(time.Duration(n) * 7 * time.Millisecond)
		p.kill()
		now := <-end

		b, err := os.ReadFile(filepath.Join(d.dir, "door", "pins.json"))
		if err != nil {
			t.Fatal(err)
		}
		has := func(k pin.Key) bool { return bytes.Contains(b, []byte(k.Fingerprint().String())) }
		if !has(w.keys["linux-1"]) || has(now.said) == has(now.asked) && now.said != now.asked {
			t.Fatalf("after %d: %s", n, b)
		}
		if last = now.said; has(now.asked) {
			last = now.asked // written, but the answer was lost
		}
	}
	d.standDoor(w)
	if _, a := d.owner(door.Ask{Want: door.AskWho}); len(a.Machines) != 2 {
		t.Errorf("%+v", a)
	}
	c, err := w.dial(t.Context(), last)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := first(c, `{"want":"stand"}`+"\n"); err != nil {
		t.Error(err)
	}
}
