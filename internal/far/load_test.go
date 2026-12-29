package far

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

func offer(file []byte) wire.Offer {
	sum := sha256.Sum256(file)
	return wire.Offer{Version: "0.4.0", Size: int64(len(file)), Sum: hex.EncodeToString(sum[:])}
}

// The real door gives each system its own file, and a file that has changed since the offer is not taken for it.
func TestLoadFromTheDoor(t *testing.T) {
	windows, linux := bytes.Repeat([]byte("windows\n"), 30_000), bytes.Repeat([]byte("linux\n"), 30_000)
	dir := ""
	work(t, func(d *desk) {
		w := d.way(d.key)
		// The door gives one file at a time to one address, and may not have seen yet that the last one is through.
		load := func(system string, o wire.Offer, to io.Writer) (err error) {
			for range 100 {
				if err = w.load(d.Context(), system, o, to); err == nil || !strings.Contains(err.Error(), "to others just now") {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			return err
		}
		for system, want := range map[string][]byte{"windows": windows, "linux": linux} {
			var got bytes.Buffer
			if err := load(system, offer(want), &got); err != nil || !bytes.Equal(got.Bytes(), want) {
				t.Errorf("%s: %v, %d bytes", system, err, got.Len())
			}
		}
		if err := load("plan9", offer(linux), io.Discard); err == nil {
			t.Error("a system for which the door has nothing")
		}
		other := bytes.Repeat([]byte("Linux\n"), 30_000)
		if err := os.WriteFile(filepath.Join(dir, door.AgentLinux), other, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := load("linux", offer(linux), io.Discard); err == nil || !strings.Contains(err.Error(), "not the one that was offered") {
			t.Errorf("the file is another one now: %v", err)
		}
		gone := os.Remove(filepath.Join(dir, door.AgentLinux))
		for i := 0; i < 100 && gone != nil; i++ { // on Windows not while the door still has it open
			time.Sleep(50 * time.Millisecond)
			gone = os.Remove(filepath.Join(dir, door.AgentLinux))
		}
		if gone != nil {
			t.Fatal(gone)
		}
		if err := load("linux", offer(linux), io.Discard); err == nil || !strings.Contains(err.Error(), "any more") {
			t.Errorf("the file is gone: %v", err)
		}
	}, func(o *door.Options) {
		dir = filepath.Join(o.Folder, door.AgentsFolder)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, file := range map[string][]byte{door.AgentLinux: linux, door.AgentWindows: windows} {
			if err := os.WriteFile(filepath.Join(dir, name), file, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// Somebody in the network answers in place of the door. Nothing that he says is taken, and nobody else is asked because of it.
func TestLoadFromSomebodyElse(t *testing.T) {
	file := bytes.Repeat([]byte("dmc-agent\n"), 1000)
	o := offer(file)
	head := func(size int) string {
		return fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", size)
	}
	wrong := bytes.Clone(file)
	wrong[4321] ^= 1
	for _, c := range []struct {
		title, says string
		stays       bool // it then says nothing, and does not close
		want        string
		most        time.Duration // until this side gives up
	}{
		{"right", head(len(file)) + string(file), false, "", 0},
		{"right, and it does not close", head(len(file)) + string(file), true, "", 0},
		{"another byte", head(len(file)) + string(wrong), false, "not the one that was offered", 0},
		{"more than was offered", head(len(file)+1) + string(file) + "x", false, "another size", 0},
		{"less", head(len(file)-1) + string(file[1:]), false, "another size", 0},
		{"it says no size", "HTTP/1.1 200 OK\r\n\r\n" + string(file), false, "another size", 0},
		{"in pieces of its own size", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n" + fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", len(file), file), false, "another size", 0},
		{"half of it", head(len(file)) + string(file[:5000]), false, "cannot be loaded", 0},
		{"half of it, and then nothing", head(len(file)) + string(file[:5000]), true, "nothing has come from the door for 1 min", loadStill},
		{"nothing at all", "", true, "nothing has come from the door for 1 min", loadStill},
		{"it closes at once", "", false, "cannot be loaded", 0},
		{"to this computer", "HTTP/1.1 302 Found\r\nLocation: http://127.0.0.1:80/w\r\nContent-Length: 0\r\n\r\n", false, "the answer 302", 0},
		{"to another one", "HTTP/1.1 301 Moved\r\nLocation: http://192.0.2.66/w\r\nContent-Length: " + fmt.Sprint(len(file)) + "\r\n\r\n" + string(file), false, "the answer 301", 0},
		{"wait first", "HTTP/1.1 100 Continue\r\n\r\n" + head(len(file)) + string(file), false, "the answer 100", 0},
		{"busy", "HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\n\r\n", false, "to others just now", 0},
		{"a head without an end", "HTTP/1.1 200 OK\r\nX: " + strings.Repeat("x", 100_000), true, "no door", 0},
		{"no HTTP", "SSH-2.0-x\r\n", false, "cannot be loaded", 0},
	} {
		t.Run(c.title, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var asked []string
				w := Way{Address: "192.0.2.10:7443", Times: DefaultTimes(), dial: func(_ context.Context, _, address string) (net.Conn, error) {
					asked = append(asked, address)
					here, there := net.Pipe()
					go func() {
						b := make([]byte, 1000)
						n, _ := there.Read(b)
						if got := string(b[:n]); got != "GET /w HTTP/1.1\r\nHost: 192.0.2.10:7443\r\nConnection: close\r\n\r\n" {
							t.Errorf("it asks for %q", got)
						}
						io.WriteString(there, c.says)
						if !c.stays {
							there.Close()
						}
					}()
					return here, nil
				}}
				began := time.Now()
				var got bytes.Buffer
				err := w.load(t.Context(), "windows", o, &got)
				if c.want == "" && (err != nil || !bytes.Equal(got.Bytes(), file)) || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
					t.Errorf("%v, want %q", err, c.want)
				}
				if int64(got.Len()) > o.Size {
					t.Errorf("%d bytes were taken", got.Len())
				}
				if len(asked) != 1 || asked[0] != w.Address {
					t.Errorf("it has asked %q", asked)
				}
				if took := time.Since(began); took != c.most {
					t.Errorf("it took %s, want %s", took, c.most)
				}
			})
		})
	}
}

// One who gives a byte now and then would hold it for days.
func TestALoadThatNeverEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := offer(make([]byte, 100_000))
		w := Way{Address: "192.0.2.10:7443", Times: DefaultTimes(), dial: func(context.Context, string, string) (net.Conn, error) {
			here, there := net.Pipe()
			go func() {
				there.Read(make([]byte, 1000))
				fmt.Fprintf(there, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n", o.Size)
				for {
					if _, err := there.Write([]byte{0}); err != nil {
						return
					}
					time.Sleep(30 * time.Second)
				}
			}()
			return here, nil
		}}
		began := time.Now()
		if err := w.load(t.Context(), "linux", o, io.Discard); err == nil || !strings.Contains(err.Error(), "not here after 10 min") || time.Since(began) != loadMost {
			t.Errorf("%v after %s", err, time.Since(began))
		}
		ctx, stop := context.WithCancel(t.Context())
		time.AfterFunc(time.Minute, stop)
		began = time.Now()
		if err := w.load(ctx, "linux", o, io.Discard); err == nil || time.Since(began) != time.Minute {
			t.Errorf("stopped: %v after %s", err, time.Since(began))
		}
		time.Sleep(time.Minute) // those who give the bytes find out
	})
}

// A proxy in the environment is for people who look at the web. It would be one more who can say what this computer runs.
func TestALoadUsesNoProxy(t *testing.T) {
	listen := func(what func(net.Conn)) string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				what(c)
				c.Close()
			}
		}()
		return l.Addr().String()
	}
	var proxied atomic.Int32
	proxy := "http://" + listen(func(net.Conn) { proxied.Add(1) })
	for _, name := range []string{"HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(name, proxy)
	}
	for _, name := range []string{"NO_PROXY", "no_proxy"} {
		t.Setenv(name, "")
	}
	file := []byte("dmc-agent")
	at := listen(func(c net.Conn) {
		c.Read(make([]byte, 1000))
		fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(file), file)
	})
	if err := (Way{Address: at, Times: DefaultTimes()}).load(t.Context(), "linux", offer(file), io.Discard); err != nil || proxied.Load() != 0 {
		t.Errorf("%v, and the proxy was asked %d times", err, proxied.Load())
	}
}

// What is no offer is not even asked for.
func TestLoadOfNoOffer(t *testing.T) {
	w := Way{Address: "192.0.2.10:7443", Times: DefaultTimes(), dial: func(context.Context, string, string) (net.Conn, error) {
		t.Error("it asks the door")
		return nil, net.ErrClosed
	}}
	good := offer([]byte("x"))
	for _, change := range []func(*wire.Offer){
		func(o *wire.Offer) { o.Size = 0 }, func(o *wire.Offer) { o.Size = -1 }, func(o *wire.Offer) { o.Size = wire.MostProgram + 1 },
		func(o *wire.Offer) { o.Sum = "" }, func(o *wire.Offer) { o.Sum = strings.ToUpper(o.Sum) }, func(o *wire.Offer) { o.Sum += "0" }, func(o *wire.Offer) { o.Sum = strings.Repeat("g", 64) },
	} {
		o := good
		if change(&o); o == good {
			continue // it has no letter
		}
		if err := w.load(t.Context(), "linux", o, io.Discard); err == nil {
			t.Errorf("%+v", o)
		}
	}
}
