package door

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// agents puts the two files into the folder of the door.
func agents(t *testing.T, size int) (linux, windows []byte, change func(*Options)) {
	linux, windows = bytes.Repeat([]byte("linux\n"), size/6), bytes.Repeat([]byte("windows\n"), size/8)
	return linux, windows, func(o *Options) {
		dir := filepath.Join(o.Folder, AgentsFolder)
		must(t, os.Mkdir(dir, 0o700))
		must(t, os.WriteFile(filepath.Join(dir, AgentLinux), linux, 0o600))
		must(t, os.WriteFile(filepath.Join(dir, AgentWindows), windows, 0o600))
		must(t, os.WriteFile(filepath.Join(dir, "other"), windows, 0o600))
	}
}

func TestTheFilesOfTheAgent(t *testing.T) {
	linux, windows, change := agents(t, 200<<10)
	work(t, change, func(d *desk) {
		for text, want := range map[string][]byte{
			"GET /l HTTP/1.1\r\nHost: 192.0.2.10:7443\r\nAccept: */*\r\n\r\n": linux,
			"GET /w HTTP/1.1\r\n\r\n": windows,
			"GET /w HTTP/1.0\r\n\r\n": windows,
			"GET /l HTTP/1.1\n":       linux,
		} {
			p := d.dial()
			p.say(text)
			head, body, _ := strings.Cut(p.text(), "\r\n\r\n")
			if !strings.HasPrefix(head, "HTTP/1.1 200 OK\r\n") || !strings.Contains(head, fmt.Sprintf("\r\nContent-Length: %d\r\n", len(want))) || body != string(want) {
				t.Errorf("%.30q: %q and %d bytes", text, head, len(body))
			}
			p.conn.Close()
			synctest.Wait()
		}
		must(t, os.Remove(filepath.Join(d.o.Folder, AgentsFolder, AgentLinux)))
		must(t, os.Mkdir(filepath.Join(d.o.Folder, AgentsFolder, AgentLinux), 0o700)) // a folder is no file
		for _, line := range []string{"GET /l HTTP/1.1", "GET /l", "GET /l?x HTTP/1.1", "GET /agents/agent-linux HTTP/1.1", "GET /other HTTP/1.1", "HEAD /l HTTP/1.1", "GET //l HTTP/1.1", "get /l HTTP/1.1", "GET /../door-key HTTP/1.1", "GET /l HTTP/2.0"} {
			p := d.dial()
			p.say(line + "\r\n")
			if got := p.text(); !strings.HasPrefix(got, "HTTP/1.1 404 ") {
				t.Errorf("%q: %.60q", line, got)
			}
		}
		time.Sleep(time.Minute)
		if text := strings.Join(d.said(), "\n"); !strings.Contains(text, "4 times dmc-agent was downloaded") {
			t.Errorf("the log says %q", text)
		}
	})
}

// A program for downloads sends more than the door reads, and keeps the connection until the door ends it. The door must not cut it: the system
// would take back what is still on its way.
func TestTheEndOfADownload(t *testing.T) {
	linux, _, change := agents(t, 60<<10)
	for name, c := range map[string]struct {
		files int
		want  string
	}{"a file": {4, string(linux)}, "too many": {0, busy}} {
		t.Run(name, func(t *testing.T) {
			outside, err := net.Listen("tcp", "127.0.0.1:0")
			must(t, err)
			o := Options{Folder: t.TempDir(), Address: outside.Addr().String(), Version: "9.9.9", Owner: newPort(), Listen: func() (net.Listener, error) { return outside, nil }, Limits: DefaultLimits(), Log: func(string) {}}
			change(&o)
			o.Limits.Files = c.files
			d, err := New(o)
			must(t, err)
			ctx, stop := context.WithCancel(t.Context())
			ended := make(chan struct{})
			go func() { d.Serve(ctx); close(ended) }()
			defer func() { stop(); <-ended }()
			conn, err := net.Dial("tcp", o.Address)
			must(t, err)
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(20 * time.Second))
			must(t, conn.(*net.TCPConn).SetReadBuffer(4<<10)) // so the end of a file waits at the door until somebody reads
			fmt.Fprintf(conn, "GET /l HTTP/1.1\r\nHost: x\r\nCookie: %s\r\n\r\n", strings.Repeat("x", 6000))
			time.Sleep(300 * time.Millisecond) // the door has sent all by now
			got, err := io.ReadAll(conn)
			if err != nil || !strings.HasSuffix(string(got), c.want) {
				t.Errorf("%v after %d bytes: %.40q", err, len(got), got)
			}
		})
	}
}

// Who downloads does not hold a place of those that sign in, and only some do it at a time, for some minutes.
func TestManyDownloads(t *testing.T) {
	_, _, change := agents(t, slowFile)
	work(t, change, func(d *desk) {
		began := time.Now()
		var slow []*halfway
		for range 4 {
			c := d.raw()
			fmt.Fprint(c, "GET /l HTTP/1.1\r\n")
			b := make([]byte, 100)
			if _, err := c.Read(b); err != nil {
				t.Fatal(err)
			}
			slow = append(slow, &halfway{c: c})
		}
		p := d.dial()
		p.say("GET /l HTTP/1.1\r\n")
		if got := p.text(); !strings.HasPrefix(got, "HTTP/1.1 503 ") {
			t.Errorf("the fifth gets %.60q", got)
		}
		for range 40 {
			d.dial() // they push each other out, and not who downloads
		}
		for time.Since(began) < 5*time.Minute-15*time.Second { // each takes one piece, a little sooner than it has to
			time.Sleep(15 * time.Second)
			for i, h := range slow {
				if _, err := io.ReadFull(h, make([]byte, onePiece)); err != nil {
					t.Fatalf("download %d after %s: %v", i+1, time.Since(began), err)
				}
			}
		}
		time.Sleep(16 * time.Second) // less than one may take nothing: what is over now is their time
		synctest.Wait()
		for i, h := range slow {
			if h.over() {
				continue
			}
			t.Errorf("download %d goes on after %s", i+1, time.Since(began))
		}
		p = d.dial()
		p.say("GET /w HTTP/1.1\r\n")
		if got := p.text(); !strings.HasPrefix(got, "HTTP/1.1 200 ") {
			t.Errorf("when they have ended: %.60q", got)
		}
	})
}

// One address has one of the places for downloads, whoever is behind it. The next one from there is told so at once, and gets the file when the
// first has ended, in whatever way.
func TestOneDownloadForAnAddress(t *testing.T) {
	linux, _, change := agents(t, 1<<20)
	work(t, change, func(d *desk) {
		begin := func(address string) net.Conn {
			c := d.rawFrom(address)
			fmt.Fprint(c, "GET /l HTTP/1.1\r\n")
			return c
		}
		first := begin("192.0.2.7")
		if _, err := first.Read(make([]byte, 100)); err != nil {
			t.Fatal(err)
		}
		at := time.Now()
		got, err := io.ReadAll(begin("192.0.2.7"))
		head, body, _ := strings.Cut(string(got), "\r\n\r\n")
		if err != nil || !strings.HasPrefix(head, "HTTP/1.1 429 ") || !strings.Contains(head, fmt.Sprintf("\r\nContent-Length: %d\r\n", len(body))) || !strings.Contains(body, "Wait until that has ended") {
			t.Errorf("another one from there gets %q, %v", got, err)
		}
		if took := time.Since(at); took > 2*lastWords {
			t.Errorf("the answer took %s", took)
		}
		whole := func(address string) {
			t.Helper()
			got, err := io.ReadAll(begin(address))
			if err != nil || !strings.HasSuffix(string(got), "\r\n\r\n"+string(linux)) {
				t.Errorf("%s gets %d bytes, %v", address, len(got), err)
			}
			synctest.Wait()
		}
		whole("192.0.2.8")
		first.Close() // given up in the middle
		synctest.Wait()
		whole("192.0.2.7")
		whole("192.0.2.7") // and after one that was whole
	})
}

// Somebody has lost the network in the middle of a download, and nobody says so to the door. It waits no longer than for anybody who takes
// nothing, so the same address can begin again soon.
func TestADownloadThatStops(t *testing.T) {
	linux, _, change := agents(t, 1<<20)
	work(t, change, func(d *desk) {
		begin := func() net.Conn {
			c := d.rawFrom("192.0.2.7")
			fmt.Fprint(c, "GET /l HTTP/1.1\r\n")
			return c
		}
		first := begin()
		if _, err := io.ReadFull(first, make([]byte, 100_000)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(DefaultLimits().Still + time.Second)
		if got, err := io.ReadAll(begin()); err != nil || !strings.HasSuffix(string(got), "\r\n\r\n"+string(linux)) {
			t.Errorf("the next one gets %.60q, %v", got, err)
		}
	})
}

// The buffer of the system must not make one piece larger than what the door counts: a slow reader would lose the download.
func TestADownloadHasASmallBuffer(t *testing.T) {
	_, _, change := agents(t, 1<<20)
	work(t, change, func(d *desk) {
		here, there := net.Pipe()
		c := &buffered{Conn: here}
		d.port.conns <- c
		fmt.Fprint(there, "GET /l HTTP/1.1\r\n")
		io.Copy(io.Discard, there)
		if c.size == 0 || c.size > 2*onePiece {
			t.Errorf("the buffer is set to %d bytes", c.size)
		}
	})
}

type buffered struct {
	net.Conn
	size int
}

func (b *buffered) SetWriteBuffer(n int) error { b.size = n; return nil }

func TestOrigin(t *testing.T) {
	for address, want := range map[string]string{"192.0.2.7:1": "192.0.2.7", "[::ffff:192.0.2.7]:1": "192.0.2.7", "[2001:db8::7]:1": "2001:db8::7"} {
		if got := origin(from{nil, written(address)}); got != want {
			t.Errorf("%s is from %s", address, got)
		}
	}
}

// written is an address as the system may write it.
type written string

func (written) Network() string  { return "tcp" }
func (w written) String() string { return string(w) }

// slowFile takes longer than the time for a download when somebody takes one piece in 15 s.
const slowFile = 4 << 20

// halfway is somebody who takes a file in small pieces.
type halfway struct {
	c   io.Reader
	got int
}

func (h *halfway) Read(b []byte) (int, error) {
	n, err := h.c.Read(b)
	h.got += n
	return n, err
}

// over reads what is left, which ends early when the door has closed.
func (h *halfway) over() bool {
	io.Copy(io.Discard, h)
	return h.got < slowFile-1000 // the first bytes were not counted, and the file is some bytes shorter
}

// Who comes second with a code hears for which machine it was: he has to remove it.
func TestAUsedCodeNamesItsMachine(t *testing.T) {
	work(t, nil, func(d *desk) {
		secret := d.code("win-2")
		d.signIn(newKey(t), wantJoin(secret, "anna"))
		if got := d.signIn(newKey(t), wantCheck(secret)).text(); !strings.Contains(got, `"used":"win-2"`) {
			t.Errorf("the answer is %s", got)
		}
		if got := d.signIn(newKey(t), wantJoin(secret, "anna")).text(); strings.Contains(got, `"used"`) {
			t.Errorf("the answer to join is %s", got)
		}
	})
}
