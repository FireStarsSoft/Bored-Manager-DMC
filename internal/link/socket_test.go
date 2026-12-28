package link

import (
	"bufio"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// folder is a new one with a short name: the path of a socket must not be long.
func folder(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dmc-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func listen(t *testing.T, path string) net.Listener {
	t.Helper()
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func TestListen(t *testing.T) {
	path := filepath.Join(folder(t), "dmc", "control.sock")
	l := listen(t, path)
	if runtime.GOOS == "linux" {
		for name, want := range map[string]os.FileMode{filepath.Dir(path): 0o700 | os.ModeDir, path: 0o600 | os.ModeSocket} {
			if f, err := os.Lstat(name); err != nil || f.Mode() != want {
				t.Errorf("%s: %v, %v, want %v", name, f.Mode(), err, want)
			}
		}
	}

	_, err := Listen(path)
	contains(t, err, "another dmc answers")
	c, err := net.Dial("unix", path) // it did no harm to the first one
	if err != nil {
		t.Fatal(err)
	}
	c.Close()

	// A controller that was killed leaves the file behind.
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	l.Close()
	if _, err := os.Lstat(path); err != nil {
		t.Fatal(err)
	}
	listen(t, path).Close()
	if _, err := os.Lstat(path); err == nil {
		t.Error("one that ends leaves the file behind")
	}

	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Listen(path)
	contains(t, err, "is no socket")
	if b, _ := os.ReadFile(path); string(b) != "x" {
		t.Error("the file was changed")
	}

	_, err = Listen(filepath.Join(filepath.Dir(path), strings.Repeat("x", 100)))
	contains(t, err, "only 100 are possible")
}

// serve answers one connection of a Client and returns its first line.
func serve(t *testing.T, l net.Listener) <-chan string {
	first := make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		gate, _ := r.ReadString('\n')
		first <- gate
		r.ReadString('\n') // hello
		wire.Write(conn, wire.KindWelcome, 0, welcome)
		r.ReadString('\n')
		wire.Write(conn, wire.KindAnswer, 1, wire.Answer{Code: 5})
		io.Copy(io.Discard, r)
	}()
	return first
}

func TestLocal(t *testing.T) {
	dir := folder(t)
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("LocalAppData", dir) // Windows
	path, err := SocketPath()
	if err != nil || path != filepath.Join(dir, "dmc", "control.sock") {
		t.Fatalf("%s, %v", path, err)
	}
	local := To(conf.Link{Controller: "local"})
	_, err = local(t.Context())
	contains(t, err, "start dmc controller")

	first := serve(t, listen(t, path))
	c := Start(t.Context(), local, hello)
	defer c.Close()
	if a, err := c.Ask(t.Context(), wire.KindRead, nil); err != nil || a.Code != 5 {
		t.Errorf("%+v, %v", a, err)
	}
	if got := <-first; got != `{"t":"gate","b":{"role":"owner"}}`+"\n" {
		t.Errorf("the first line is %s", got)
	}
}

func TestDialDoor(t *testing.T) {
	path := filepath.Join(folder(t), "dmc", "door.sock")
	_, err := DialDoor(t.Context(), path)
	contains(t, err, "start dmc door")
	l := listen(t, path)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		b, _ := io.ReadAll(c) // until the other side has ended its half
		c.Write(append(b, '!'))
		c.Close()
	}()
	c, err := DialDoor(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.(net.Conn).SetDeadline(time.Now().Add(30 * time.Second))
	io.WriteString(c, "over")
	// Windows now and then loses the end of a half that comes at once after the last write. Doors run on Linux.
	time.Sleep(50 * time.Millisecond)
	c.CloseWrite()
	if b, err := io.ReadAll(c); string(b) != "over!" || err != nil {
		t.Errorf("%q, %v", b, err)
	}
}

func TestLocalAgent(t *testing.T) {
	dir := folder(t)
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("LocalAppData", dir) // Windows
	first := serve(t, listen(t, filepath.Join(dir, "dmc", "control.sock")))
	c := Start(t.Context(), ToAgent(conf.Link{Controller: "local"}, "linux-1"), hello)
	defer c.Close()
	if got := <-first; got != `{"t":"gate","b":{"role":"agent","machine":"linux-1"}}`+"\n" {
		t.Errorf("the first line is %s", got)
	}
}

// gateway is one that runs. The test is the program behind it, and the controller.
type gateway struct {
	in         *io.PipeWriter
	out        *bufio.Reader
	controller net.Conn
	said       *bufio.Reader // by the gateway to the controller
	ended      chan error
}

func openGateway(t *testing.T, ctx context.Context, g wire.Gate, before string) *gateway {
	t.Helper()
	path := filepath.Join(folder(t), "dmc", "control.sock")
	l := listen(t, path)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	t.Cleanup(func() { inW.Close(); outR.Close() })
	w := &gateway{in: inW, out: bufio.NewReader(outR), ended: make(chan error, 1)}
	if before != "" {
		go io.WriteString(inW, before)
	}
	go func() {
		w.ended <- Gateway(ctx, path, g, inR, outW)
		outW.Close()
	}()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	w.controller, w.said = conn, bufio.NewReader(conn)
	return w
}

// hang makes the gateway write something that nobody reads. The first byte tells that it is at it.
func (w *gateway) hang(t *testing.T) {
	t.Helper()
	io.WriteString(w.controller, strings.Repeat("x", 8<<10))
	if _, err := w.out.ReadByte(); err != nil {
		t.Fatal(err)
	}
}

func (w *gateway) end(t *testing.T) error {
	t.Helper()
	select {
	case err := <-w.ended:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the gateway does not end")
		return nil
	}
}

// missesTheEnd: now and then, once in some thousand times, Windows does not tell a Read that waits on a socket that the other side
// has closed. The controller runs there only in tests, and both sides also end a connection that is silent.
const missesTheEnd = runtime.GOOS == "windows"

func reads(t *testing.T, r *bufio.Reader, want string) {
	t.Helper()
	if got, err := r.ReadString('\n'); got != want {
		t.Errorf("%q, %v, want %q", got, err, want)
	}
}

func TestGateway(t *testing.T) {
	agent := wire.Gate{Role: wire.Agent, Machine: "linux-1"}
	const gate = `{"t":"gate","b":{"role":"agent","machine":"linux-1"}}` + "\n"
	t.Run("the gate comes first", func(t *testing.T) {
		// The program is there before the controller, and says that it is the owner.
		forged := `{"t":"gate","b":{"role":"owner"}}` + "\n"
		w := openGateway(t, t.Context(), agent, forged+"not even a line")
		reads(t, w.said, gate)
		reads(t, w.said, forged)
		io.WriteString(w.in, "\n")
		reads(t, w.said, "not even a line\n")
		io.WriteString(w.controller, "one\ntwo\n")
		reads(t, w.out, "one\n")
		reads(t, w.out, "two\n")
		w.in.Close() // ssh has gone
		if err := <-w.ended; err != nil {
			t.Error(err)
		}
		if !missesTheEnd {
			if b, err := w.said.ReadByte(); err != io.EOF {
				t.Errorf("the controller still reads %q, %v", b, err)
			}
		}
	})
	t.Run("a gate that takes long still comes first", func(t *testing.T) {
		slow := wire.Gate{Role: wire.Agent, Machine: strings.Repeat("x", 4<<20)}
		w := openGateway(t, t.Context(), slow, "from the program\n")
		if s, err := w.said.ReadString('\n'); !strings.HasPrefix(s, `{"t":"gate"`) || len(s) < 4<<20 {
			t.Errorf("the first line has %d bytes, %v", len(s), err)
		}
		reads(t, w.said, "from the program\n")
	})
	t.Run("what was said before the end arrives", func(t *testing.T) {
		w := openGateway(t, t.Context(), agent, "")
		go func() {
			io.WriteString(w.in, strings.Repeat("x", 100<<10)+"\n")
			w.in.Close()
		}()
		reads(t, w.said, gate)
		if s, err := w.said.ReadString('\n'); len(s) != 100<<10+1 {
			t.Errorf("%d bytes, %v", len(s), err)
		}
	})
	t.Run("the controller ends it", func(t *testing.T) {
		w := openGateway(t, t.Context(), agent, "")
		reads(t, w.said, gate)
		// A beat that nobody takes must not stop the last words, here more than one copy takes at once. Windows itself throws them
		// away then, so there it is not tried.
		last := strings.Repeat("x", 100<<10) + "\n"
		if runtime.GOOS == "windows" {
			last = "bye\n"
		}
		io.WriteString(w.controller, last)
		w.controller.Close()
		if runtime.GOOS != "windows" {
			io.WriteString(w.in, "a beat\n")
		}
		if got, err := w.out.ReadString('\n'); got != last {
			t.Errorf("%d bytes of the last words, %v", len(got), err)
		}
		if missesTheEnd {
			w.in.Close()
		}
		if err := <-w.ended; err != nil {
			t.Error(err)
		}
	})
	t.Run("the end of ctx", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		w := openGateway(t, ctx, agent, "")
		reads(t, w.said, gate)
		cancel()
		if err := <-w.ended; err != context.Canceled {
			t.Error(err)
		}
	})
	// Nobody takes what the gateway writes: ssh is stopped or its network is gone.
	t.Run("the end of ctx while a write hangs", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		w := openGateway(t, ctx, agent, "")
		reads(t, w.said, gate)
		w.hang(t)
		cancel()
		if err := w.end(t); err != context.Canceled {
			t.Error(err)
		}
	})
	t.Run("the end of ssh while a write hangs", func(t *testing.T) {
		defer func(d time.Duration) { lastWords = d }(lastWords)
		lastWords = 50 * time.Millisecond
		w := openGateway(t, t.Context(), agent, "")
		reads(t, w.said, gate)
		w.hang(t)
		w.in.Close()
		if err := w.end(t); err != nil {
			t.Error(err)
		}
	})
	t.Run("no controller", func(t *testing.T) {
		err := Gateway(t.Context(), filepath.Join(folder(t), "x.sock"), agent, strings.NewReader(""), io.Discard)
		contains(t, err, "start dmc controller")
	})
}

func TestUsableGates(t *testing.T) {
	for _, x := range []struct {
		g    wire.Gate
		want string // in the error; empty: none
	}{
		{wire.Gate{Role: wire.Owner}, ""},
		{wire.Gate{Role: wire.View}, ""},
		{wire.Gate{Role: wire.CI, Machine: "linux-1"}, ""},
		{wire.Gate{Role: wire.Agent, Machine: "win-1"}, ""},
		{wire.Gate{Role: wire.CI}, "--machine"},
		{wire.Gate{Role: wire.Agent}, "--machine"},
		{wire.Gate{Role: "Agent", Machine: "win-1"}, "no role"},
		{wire.Gate{}, "no role"},
	} {
		err := Gateway(t.Context(), filepath.Join(folder(t), "x.sock"), x.g, strings.NewReader(""), io.Discard)
		if x.want == "" {
			x.want = "start dmc controller" // it went on to the socket
		}
		contains(t, err, x.want)
	}
}

// Many lines both ways at once, through everything: a Client, a gateway, the socket.
func TestThroughAGateway(t *testing.T) {
	path := filepath.Join(folder(t), "dmc", "control.sock")
	l := listen(t, path)
	first := serve(t, l)
	dial := func(ctx context.Context) (io.ReadWriteCloser, error) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		go func() {
			Gateway(ctx, path, wire.Gate{Role: wire.CI, Machine: "linux-1"}, inR, outW)
			outW.Close()
			inR.Close()
		}()
		return struct {
			io.Reader
			io.Writer
			io.Closer
		}{outR, inW, both{inW, outR}}, nil
	}
	c := Start(t.Context(), dial, hello)
	defer c.Close()
	if a, err := c.Ask(t.Context(), wire.KindRead, nil); err != nil || a.Code != 5 {
		t.Errorf("%+v, %v", a, err)
	}
	contains(t, <-first, `"role":"ci"`)
}

type both [2]io.Closer

func (b both) Close() error {
	b[0].Close()
	return b[1].Close()
}
