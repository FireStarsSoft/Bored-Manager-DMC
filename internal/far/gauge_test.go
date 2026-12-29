package far

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// gauging is an agent at a door that only measures. The real one is in package door, and both together are in package e2e.
type gauging struct {
	*measuring
	meter *Meter
}

// gauges gives f such an agent behind a line of 200 Mbit/s each way. The door says so, and cuts after so long; 0: never.
func gauges(t *testing.T, says string, cuts time.Duration, f func(g *gauging)) {
	work(t, func(d *desk) {
		t := d.T // that of the bubble
		k := newKey(t)
		m := &measuring{desk: &desk{T: t, Door: d.Door, port: newPort(), key: d.key}, perDay: 10e9, file: filepath.Join(t.TempDir(), "speed.json")}
		m.line = &narrow{d: m.desk, up: lane{bits: 200e6}, down: lane{bits: 200e6}, delay: time.Millisecond}
		m.way = d.way(d.key)
		m.way.Doors, m.way.dial = []pin.Fingerprint{k.Fingerprint()}, m.line.dial
		go func() {
			for {
				c, err := m.port.Accept()
				if err != nil {
					return
				}
				go func() {
					defer c.Close()
					s, _, err := k.Accept(context.Background(), c, []pin.Fingerprint{d.key.Fingerprint()}, false)
					if err != nil {
						return
					}
					r := bufio.NewReader(s)
					if line, _ := r.ReadString('\n'); line != `{"want":"gauge","key":"k1"}`+"\n" {
						t.Errorf("the door hears %q", line)
					}
					io.WriteString(s, says+"\n")
					ctx, stop := context.WithCancel(context.Background())
					defer stop()
					if cuts > 0 {
						ctx, stop = context.WithTimeout(ctx, cuts)
						defer stop()
					}
					speed.Gauged(ctx, s, func() { c.Close() }, speed.GaugeBytes)
				}()
			}
		}()
		defer func() {
			m.port.Close()
			time.Sleep(speed.GaugeTime + time.Second) // until all of it has ended
		}()
		f(&gauging{m, NewMeter(func() int64 { return m.perDay }, speed.NewDay(m.file))})
	})
}

const saysYes = `{"ok":true,"machine":"win-2"}`

func (g *gauging) written() int64 {
	b, _ := os.ReadFile(g.file)
	var used struct{ Bytes int64 }
	json.Unmarshal(b, &used)
	return used.Bytes
}

func TestAnAgentMeasuresItsLine(t *testing.T) {
	gauges(t, saysYes, 0, func(m *gauging) {
		m.line.up.bits = 50e6
		to, back, err := m.meter.Gauge(m.Context(), m.way, "k1")
		if err != nil || !near(to, 50e6) || !near(back, 200e6) {
			t.Errorf("%d, %d, %v", to, back, err)
		}
		// What TLS needs beside it is not counted.
		if got, sent := m.written(), m.line.up.sent+m.line.down.sent; got < 12e6 || got > sent || got < sent*9/10 {
			t.Errorf("%d bytes are written down, and %d went over the line", got, sent)
		}
	})
}

func TestWhyAnAgentDoesNotMeasure(t *testing.T) {
	for name, c := range map[string]struct {
		answer string
		set    func(m *gauging)
		why    string
	}{
		"the door says no":    {`{"ok":false,"why":"the controller says: j1 has a seat"}`, func(*gauging) {}, "the door said no"},
		"none is allowed":     {saysYes, func(m *gauging) { m.perDay = 0 }, "speed_gb_per_day is 0"},
		"too little is left":  {saysYes, func(m *gauging) { m.perDay = 239e6 }, "the day's amount is used"},
		"the file is no file": {saysYes, func(m *gauging) { os.Mkdir(m.file, 0o700) }, "no count of the day"},
		"there is no network": {saysYes, func(m *gauging) {
			m.way.dial = func(context.Context, string, string) (net.Conn, error) { return nil, io.ErrUnexpectedEOF }
		}, "no second connection"},
		"no answer in five seconds": {saysYes, func(m *gauging) {
			m.way.dial = func(ctx context.Context, _, _ string) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() }
		}, "it took too long"},
	} {
		gauges(t, c.answer, 0, func(m *gauging) {
			c.set(m)
			began, g := time.Now(), m.meter
			_, _, err := g.Gauge(m.Context(), m.way, "k1")
			if err == nil || err.Error() != c.why || len(c.why) > 25 || time.Since(began) > speed.GaugeTime+time.Second {
				t.Errorf("%s: %v after %s", name, err, time.Since(began))
			}
			if why := g.Ready(); (why != "") != (m.perDay == 0) {
				t.Errorf("%s: before that it says %q", name, why)
			}
			if n := m.written(); n != 0 {
				t.Errorf("%s: %d bytes are written down", name, n)
			}
		})
	}
}

// What was used counts, also when it was cut. And a door that calls for a speedtest meanwhile gets a no.
func TestAMeasurementThatIsCut(t *testing.T) {
	gauges(t, saysYes, 300*time.Millisecond, func(m *gauging) {
		g := m.meter
		began := time.Now()
		_, _, err := g.Gauge(m.Context(), m.way, "k1")
		if took := time.Since(began); err == nil || took > 700*time.Millisecond {
			t.Errorf("%v after %s", err, took)
		}
		if n := m.written(); n < 3e6 || n > 15e6 {
			t.Errorf("%d bytes are written down", n)
		}
		g.place <- struct{}{}
		if _, _, err := g.Gauge(m.Context(), m.way, "k1"); err == nil || err.Error() != "measured just now" {
			t.Error(err)
		}
	})
}

// An older door does not know the word, and says so as this one does with another.
func TestAnOlderDoor(t *testing.T) {
	work(t, func(d *desk) {
		_, err := d.way(d.key).enter(d.Context(), wire.DoorAsk{Want: "tomorrow"})
		if why := gaugeWhy(err); why.Error() != "the door is too old" {
			t.Errorf("%v: %v", err, why)
		}
	})
}
