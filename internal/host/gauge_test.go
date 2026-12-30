package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/agent"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
)

// An agent on the computer of the controller has no line, and says so. All others can measure.
func TestWhichAgentHasALine(t *testing.T) {
	nowhere := func(context.Context) (io.ReadWriteCloser, error) { return nil, errors.New("no") }
	for name, c := range map[string]struct {
		l   conf.Link
		why string
	}{
		"ssh":                              {conf.Link{Controller: "lab-1-agent"}, ""},
		"a command of its own":             {conf.Link{Connect: []string{"ssh", "lab-1"}}, ""},
		"a command goes before":            {conf.Link{Controller: "local", Connect: []string{"ssh", "lab-1"}}, ""},
		"the socket of this computer":      {conf.Link{Controller: "local"}, "the same computer"},
		"in the program of the controller": {conf.Link{}, "the same computer"},
	} {
		g := gaugeOver(c.l, nowhere)
		if _, _, _, why := g.Last(); why != c.why {
			t.Errorf("%s: %q, want %q", name, why, c.why)
		}
		if c.why != "" {
			continue
		}
		if _, _, err := g.Measure(t.Context(), "k"); !errors.Is(err, link.ErrNoSecond) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// What agent.toml says about a day counts at once, without another agent.
func TestTheDayOfAnAgentOfTheDoor(t *testing.T) {
	perDay := int64(0)
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	g := gaugeBy(newMeter(filesIn(t.TempDir()), func() int64 { return perDay }), far.Way{Machine: "win-2", Address: "192.0.2.10:7443", Key: k})
	if _, _, _, why := g.Last(); why != "speed_gb_per_day is 0" {
		t.Errorf("%q", why)
	}
	perDay = 1
	if _, _, _, why := g.Last(); why != "" {
		t.Errorf("%q", why)
	}
	if _, _, err := g.Measure(t.Context(), "k"); err == nil || err.Error() != "the day's amount is used" {
		t.Error(err)
	}
}

// The agent says what it has measured. One that has not tried yet, and has nothing against it, says nothing.
func TestWhatTheAgentSaysOfItsSpeed(t *testing.T) {
	why, result := "", error(nil)
	g := &agent.Gauge{Ready: func() string { return why }, Measure: func(context.Context, string) (int64, int64, error) { return 299e6, 390e6, result }}
	if s := speedOf(g, "win-2"); s != nil {
		t.Errorf("%+v", s)
	}
	why = "speed_gb_per_day is 0"
	if s := speedOf(g, "win-2"); s == nil || s.Known() || s.Why != why || s.From != "win-2" || s.To != "" {
		t.Errorf("%+v", s)
	}
}

// tries measures again when the line stood still, as it can on a busy computer, but only a few times. Any other reason is a failure at once.
func tries(t *testing.T, once func() (still bool)) {
	t.Helper()
	const most = 4
	for n := 1; once() && !t.Failed(); n++ {
		if n == most {
			t.Fatalf("it was measured %d times, and each time %v", n, speed.ErrStill)
		}
		t.Logf("%v, so it is measured again", speed.ErrStill)
	}
}

// dmc-agent gauge counts for the day of the agent. When it may not measure, not one byte is read.
func TestGaugeHere(t *testing.T) {
	files := filesIn(t.TempDir())
	day := filepath.Join(filepath.Dir(files.Key), "speed.json")
	if err := os.MkdirAll(filepath.Dir(day), 0o700); err != nil {
		t.Fatal(err)
	}
	used := func() int64 {
		b, _ := os.ReadFile(day)
		var u struct{ Bytes int64 }
		json.Unmarshal(b, &u)
		return u.Bytes
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		config string
		used   float64
		why    string
	}{
		{"speed_gb_per_day = 0\n", 0, "speed_gb_per_day is 0"},
		{"speed_gb_per_day = 3\n", 2.9e9, "the day's amount is used"},
		{"", 9.9e9, "the day's amount is used"},
		{"speed_gb_per_day = ?\n", 0, "its agent.toml is wrong"},
	} {
		write(files.Config, c.config)
		write(day, fmt.Sprintf(`{"format":1,"day":%q,"bytes":%.0f}`, time.Now().Format(time.DateOnly), c.used))
		var out bytes.Buffer
		if err := GaugeHere(t.Context(), files, nil, &out); err != nil || !strings.Contains(out.String(), `"why":"`+c.why+`"`) || len(c.why) > 25 {
			t.Errorf("%q: %v, %q", c.config, err, out.String())
		}
		if got := used(); got != int64(c.used) {
			t.Errorf("%q: %d bytes are counted, want %.0f", c.config, got, c.used)
		}
	}

	write(files.Config, "speed_gb_per_day = 10\n")
	tries(t, func() (still bool) {
		os.Remove(day)
		here, there := net.Pipe()
		over := make(chan error, 1)
		go func() { over <- GaugeHere(context.Background(), files, there, there) }()
		if err := link.Ready(t.Context(), here); err != nil {
			t.Fatal(err)
		}
		b, err := link.GaugeOver(t.Context(), here)
		other := <-over
		if still = errors.Is(err, speed.ErrStill) && errors.Is(other, speed.ErrStill); still { // both sides say so
			return true
		}
		if err != nil || b.To.Bytes == 0 || b.Back.Bytes == 0 {
			t.Errorf("%+v, %v", b, err)
		}
		if other != nil {
			t.Error(other)
		}
		if n := used(); n < b.To.Bytes+b.Back.Bytes || n > 240e6 {
			t.Errorf("%d bytes are counted, and %d were measured", n, b.To.Bytes+b.Back.Bytes)
		}
		return false
	})
}
