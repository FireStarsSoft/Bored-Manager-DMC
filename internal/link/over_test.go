package link

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

func TestGaugeOf(t *testing.T) {
	for there, want := range map[string]string{
		wire.ThereDmc:     `~/.local/bin/dmc gauge`,
		wire.ThereAgent:   `~/.local/bin/dmc-agent gauge`,
		wire.ThereWindows: `"%LocalAppData%\dmc-agent\dmc-agent.exe" gauge`,
		"":                "", "calc.exe": "", "dmc; rm -r x": "",
	} {
		if got, ok := GaugeOf(there); got != want || ok != (want != "") {
			t.Errorf("%q: %q, %v", there, got, ok)
		}
	}
}

// hasEnded tells whether the program behind a connection has ended, while the connection still waits for that itself.
func (p *process) hasEnded() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gone
}

// overThere starts a stand-in and measures with it, as dmc does over ssh.
func overThere(t *testing.T, ctx context.Context, args ...string) (b speed.Both, err error) {
	t.Helper()
	conn, err := standInFor(t, args...)(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := Ready(ctx, conn); err != nil {
		return b, err
	}
	b, err = GaugeOver(ctx, conn)
	p := conn.(*process)
	until(t, "the program there has ended", p.hasEnded)
	return b, err
}

func TestTheLineToAProgramOverThere(t *testing.T) {
	var b speed.Both
	var err error
	tries(t, func() (still bool) {
		b, err = overThere(t, t.Context(), "gauge")
		return errors.Is(err, speed.ErrStill)
	})
	if to, back := b.To.Rate().Bits, b.Back.Rate().Bits; err != nil || to < 1e6 || back < 1e6 {
		t.Errorf("%d bit/s there, %d back: %v", to, back, err)
	}
	for args, want := range map[string]string{
		"gauge the day's amount is used":   "the day's amount is used",
		"exit 2 there is no command gauge": "the dmc there is too old",
		"exit 127 dmc: not found":          "no dmc was found there",
		"exit 1 it is not recognized":      "no dmc was found there",
		"exit 255 Host key verification":   "ssh does not get there",
		"exit 0 nothing to say":            "ssh does not get there",
	} {
		words := strings.SplitN(args, " ", 3)
		if words[0] == "gauge" {
			words = strings.SplitN(args, " ", 2)
		}
		_, err := overThere(t, t.Context(), words...)
		no := (*NoGauge)(nil)
		if err == nil || err.Error() != want || errors.As(err, &no) != (want != ErrNoWay.Error()) || len(want) > 25 {
			t.Errorf("%s: %v, want %s", args, err, want)
		}
	}
}

// The reason stays as short as the others, and what the ssh has said is there for a person.
func TestWhatTheSSHHasSaid(t *testing.T) {
	for code, want := range map[string]string{"255": "shop@win-2: Permission denied (publickey).", "0": ""} {
		_, err := overThere(t, t.Context(), "exit", code, "shop@win-2: Permission denied (publickey).\r\n")
		var no *NoWay
		if !errors.As(err, &no) || !errors.Is(err, ErrNoWay) || err.Error() != ErrNoWay.Error() || no.Said != want {
			t.Errorf("code %s: %#v, want %q", code, err, want)
		}
	}
}

// One that says nothing is ended with its time, and at once when somebody else needs the line.
func TestAnEndWhileNothingComes(t *testing.T) {
	for want, end := range map[error]func() (context.Context, context.CancelFunc){
		speed.ErrSlow: func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(t.Context(), 200*time.Millisecond)
		},
		speed.ErrCut: func() (context.Context, context.CancelFunc) {
			ctx, stop := context.WithCancel(t.Context())
			time.AfterFunc(200*time.Millisecond, stop)
			return ctx, stop
		},
	} {
		ctx, stop := end()
		conn, err := standInFor(t, "sleep")(ctx)
		if err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		if err := Ready(ctx, conn); err != want || time.Since(began) > 2*time.Second {
			t.Errorf("%v after %s, want %v", err, time.Since(began), want)
		}
		stop()
		p := conn.(*process)
		until(t, "it is killed", p.hasEnded)
	}
}

// The command ends by itself when nothing comes, also when nobody tells it that the ssh is gone.
func TestGaugeHereEndsByItself(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "stand-in", "gauge")
	if _, err := cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	began := time.Now()
	err = cmd.Run()
	if took := time.Since(began); err == nil || took < 4*time.Second || took > 8*time.Second || !strings.Contains(out.String(), `{"gauge":1,"version":"9.9.9"}`+"\n") {
		t.Errorf("%v after %s, it has said %q", err, took, out.String())
	}
	// With a reason not one byte more is said, and none is read.
	out.Reset()
	if used, err := GaugeHere(t.Context(), iotestFails{t}, &out, "9.9.9", "speed_gb_per_day is 0"); used != 0 || err != nil || out.String() != `{"gauge":1,"version":"9.9.9","why":"speed_gb_per_day is 0"}`+"\n" {
		t.Errorf("%d, %v, %q", used, err, out.String())
	}
}

type iotestFails struct{ *testing.T }

func (f iotestFails) Read([]byte) (int, error) { f.Error("it is read"); return 0, io.EOF }
