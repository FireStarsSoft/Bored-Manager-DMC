package far

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/speed"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// captive is an agent that may measure so many bytes in a day, and stands at a door that somebody has captured. Such a door gives, and
// takes, for ever: 64 KiB in each millisecond, which is some 500 Mbit/s.
type captive struct {
	*testing.T
	file  string
	calls net.Conn   // on which the door calls
	bytes chan int64 // how much each way was, for the door
	stop  func()     // returns when Stand does
}

func (d *desk) captive(perDay int64) *captive {
	d.Helper()
	k, port := newKey(d.T), newPort()
	c := &captive{T: d.T, file: filepath.Join(d.TempDir(), "speed.json"), bytes: make(chan int64, 10)}
	stands := make(chan net.Conn, 1)
	go func() {
		for {
			conn, err := port.Accept()
			if err != nil {
				return
			}
			go func() {
				s, _, err := k.Accept(context.Background(), conn, nil, true)
				if err != nil {
					conn.Close()
					return
				}
				r := bufio.NewReader(s)
				line, _ := r.ReadString('\n')
				var ask wire.DoorAsk
				json.Unmarshal([]byte(line), &ask)
				io.WriteString(s, `{"ok":true,"machine":"win-2"}`+"\n")
				if ask.Want == wire.WantStand {
					stands <- s
					io.Copy(io.Discard, r)
					conn.Close()
					return
				}
				all := int64(0)
				b := make([]byte, 64<<10)
				if ask.Token == wire.WayTo {
					go io.Copy(io.Discard, r)
					s.Write(b[:10]) // for the round trips
				}
				for err := error(nil); err == nil; time.Sleep(time.Millisecond) {
					n := 0
					if ask.Token == wire.WayTo {
						n, err = s.Write(b)
					} else {
						n, err = io.ReadFull(r, b)
					}
					all += int64(n)
				}
				conn.Close()
				c.bytes <- all
			}()
		}
	}()
	w := d.way(d.key)
	w.Doors[0] = k.Fingerprint()
	w.dial = func(ctx context.Context, _, _ string) (net.Conn, error) { return port.dial(ctx) }
	of := noSSH()
	of.Meter = NewMeter(func() int64 { return perDay }, speed.NewDay(c.file))
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { w.Stand(ctx, of, func(string) {}); close(ended) }()
	c.stop = func() { stop(); <-ended }
	d.Cleanup(func() { c.stop(); port.Close() })
	c.calls = <-stands
	return c
}

// call is for one way. The token says which, so that the door knows it again.
func (c *captive) call(way string) {
	c.Helper()
	if _, err := fmt.Fprintf(c.calls, `{"do":"speed","way":%q,"token":%q}`+"\n", way, way); err != nil {
		c.Fatal(err)
	}
}

// passed waits until a way has ended for the door, and returns how much it was.
func (c *captive) passed() int64 {
	c.Helper()
	select {
	case n := <-c.bytes:
		return n
	case <-time.After(time.Minute):
		c.Fatal("nothing was measured")
		return 0
	}
}

// used is what the file of the agent says.
func (c *captive) used() int64 {
	c.Helper()
	b, err := os.ReadFile(c.file)
	var u struct{ Bytes int64 }
	if err != nil || json.Unmarshal(b, &u) != nil {
		c.Fatalf("%s, %v", b, err)
	}
	return u.Bytes
}

// The limit of the day ends a way long before its time does, whatever the door would like.
func TestADoorThatGivesMoreThanTheDayHas(t *testing.T) {
	work(t, func(d *desk) {
		c := d.captive(300e6)
		for n, way := range []string{wire.WayTo, wire.WayFrom} {
			began := time.Now()
			c.call(way)
			got := c.passed()
			if got < 149e6 || got > 151e6 || time.Since(began) > 4*time.Second {
				t.Errorf("%s the agent: %d bytes in %s", way, got, time.Since(began))
			}
			time.Sleep(time.Second)
			if used, want := c.used(), int64(n+1)*150e6; used != want {
				t.Errorf("%s the agent: the file says %d, want %d", way, used, want)
			}
		}
	})
}

// An agent that is stopped, or gets another door, does not wait for the end of a measurement, and what was sent until then counts.
func TestTheAgentStopsInAMeasurement(t *testing.T) {
	for _, way := range []string{wire.WayTo, wire.WayFrom} {
		work(t, func(d *desk) {
			c := d.captive(10e9)
			c.call(way)
			time.Sleep(time.Second)
			began := time.Now()
			c.stop()
			if took := time.Since(began); took > 100*time.Millisecond {
				t.Errorf("%s the agent: it stopped after %s", way, took)
			}
			got := c.passed()
			if used := c.used(); got < 50e6 || used < got-200e3 || used > got+200e3 {
				t.Errorf("%s the agent: %d bytes, and the file says %d", way, got, used)
			}
		})
	}
}
