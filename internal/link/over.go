package link

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// The line between two computers is measured by dmc on the one that can open an ssh to the other, with the hidden command gauge there. That
// one says a line first, and then does what package speed says. Only the one that has the place of the controller does this.

// GaugeOf is the command that measures over there, by the word of the controller for what is there. ok is false for a word that nobody knows
// here: nothing is made of it.
func GaugeOf(there string) (command string, ok bool) {
	switch there {
	case wire.ThereDmc:
		return "~/.local/bin/dmc gauge", true
	case wire.ThereAgent:
		return Agent(false) + " gauge", true
	case wire.ThereWindows:
		return Agent(true) + " gauge", true
	}
	return "", false
}

// overReady is the first line of the command gauge.
type overReady struct {
	Gauge   int    `json:"gauge"` // gaugeLanguage
	Version string `json:"version"`
	Why     string `json:"why,omitempty"` // it does not measure, in a fixed sentence as those of package speed
}

const gaugeLanguage = 1

// GaugeHere is the command gauge, which some ssh has started. It ends in speed.GaugeTime, whatever becomes of that ssh: on Windows nothing
// tells it that this one is gone. After an error a Read of in or a Write to out can still wait, so the program has to end too. why: it
// does not measure.
func GaugeHere(ctx context.Context, in io.Reader, out io.Writer, version, why string) (used int64, err error) {
	ctx, stop := context.WithTimeout(ctx, speed.GaugeTime)
	defer stop()
	b, err := json.Marshal(overReady{gaugeLanguage, version, why})
	if err != nil {
		return 0, err
	}
	said := make(chan error, 1)
	go func() { _, err := out.Write(append(b, '\n')); said <- err }()
	select {
	case err = <-said:
	case <-ctx.Done():
		err = speed.ErrSlow
	}
	if err != nil || why != "" {
		return 0, err
	}
	_, used, err = speed.Gauged(ctx, inOut{in, out}, func() {}, speed.GaugeBytes)
	return used, err
}

// NoGauge is an answer from over there: the way is right, and nothing is measured. Another way would lead to the same.
type NoGauge struct{ Why string }

func (n *NoGauge) Error() string { return n.Why }

// Why the ssh has not got to the command gauge, as short as those of package speed.
var (
	ErrNoWay  = errors.New("ssh does not get there")
	errOldDmc = &NoGauge{"the dmc there is too old"} // or dmc-agent
	errNoDmc  = &NoGauge{"no dmc was found there"}
)

// NoWay is ErrNoWay with what the ssh has said about it, which is for a person and can be long: whoever only passes the reason on keeps it short.
type NoWay struct{ Said string }

func (n *NoWay) Error() string { return ErrNoWay.Error() }

func (n *NoWay) Unwrap() error { return ErrNoWay }

// mostNoise is how much a shell over there may say before that line, as from its start files.
const mostNoise = 64 << 10

// Ready waits for the first line of the command gauge over a connection of [ThereWith] or [Command]. After an error conn is closed. An error
// is a *NoGauge, a *NoWay, or one of package speed when ctx has ended.
func Ready(ctx context.Context, conn io.ReadWriteCloser) error {
	cut := context.AfterFunc(ctx, func() { Kill(conn) })
	r, err := readyLine(conn)
	if !cut() || ctx.Err() != nil {
		Kill(conn)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return speed.ErrSlow
		}
		return speed.ErrCut
	}
	if err == nil && r.Why == "" {
		return nil
	}
	ended := conn.Close()
	code, _ := Exit(ended)
	switch {
	case err == nil:
		return &NoGauge{r.Why}
	case code == codeWrong: // there is no such command
		return errOldDmc
	case code != 0 && code != codeOfSSH:
		return errNoDmc
	}
	return &NoWay{Said(ended)}
}

const (
	codeWrong = 2
	codeOfSSH = 255
)

func readyLine(conn io.Reader) (r overReady, err error) {
	in := bufio.NewReader(io.LimitReader(conn, mostNoise))
	for {
		b, err := in.ReadSlice('\n')
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return r, err
		}
		if json.Unmarshal(b, &r) == nil && r.Gauge > 0 {
			return r, nil
		}
		r = overReady{}
	}
}

// GaugeOver measures over a connection that is [Ready]. Afterwards conn is closed, and its ssh is killed: it would first send what it still has.
func GaugeOver(ctx context.Context, conn io.ReadWriteCloser) (b speed.Both, err error) {
	defer Kill(conn)
	b, _, err = speed.Gauge(ctx, conn, func() { Kill(conn) }, speed.GaugeBytes)
	return b, err
}

// Kill ends the program behind a connection at once, with what it has started: an ssh can have a shell and another ssh. It does not wait for that.
func Kill(conn io.Closer) {
	if p, ok := conn.(*process); ok {
		p.kill()
	}
	go conn.Close()
}
