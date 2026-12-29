package far

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

const (
	loadMost  = 10 * time.Minute // for all of a file. The door gives it less
	loadStill = time.Minute      // so long nothing may come of it
	mostHead  = 4 << 10          // of the answer before the file
)

// places are where the door has its programs, by the system of an agent.
var places = map[string]string{"windows": "/w", "linux": "/l"}

// Load fetches the dmc-agent of an offer from the door. The file comes without a lock on it, as for a new computer, and anybody in the network
// could change it on its way: what makes it the right one is its hash, which has come over the connection to the door that is known. So nothing of
// it may be used before this has returned without an error, and to can have got a part of a wrong one.
//
// It goes to the address of the way and nowhere else. It is not http.Get: that follows whoever answers to another address, and goes through the proxy
// that the environment names. An error says nothing about that program: a line that is cut, or somebody in the network, does the same.
func (w Way) Load(ctx context.Context, o wire.Offer, to io.Writer) error {
	return w.load(ctx, runtime.GOOS, o, to)
}

func (w Way) load(ctx context.Context, system string, o wire.Offer, to io.Writer) error {
	place := places[system]
	if place == "" || !o.Right() {
		return errors.New("the door has offered something that is no dmc-agent for this computer")
	}
	ctx, stop := context.WithTimeout(ctx, loadMost)
	defer stop()
	dial := w.dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: w.Times.Dial}).DialContext
	}
	c, err := dial(ctx, "tcp", w.Address)
	if err != nil {
		return w.atPort(ctx, err)
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	came := &io.LimitedReader{R: &lively{c}, N: mostHead}
	r := bufio.NewReader(came)
	c.SetWriteDeadline(time.Now().Add(w.Times.Stuck))
	if _, err := fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", place, w.Address); err != nil {
		return loading(ctx, err)
	}
	a, err := http.ReadResponse(r, &http.Request{Method: http.MethodGet})
	if err != nil {
		if came.N <= 0 {
			err = errors.New("what answers there is no door")
		}
		return loading(ctx, err)
	}
	switch {
	case a.StatusCode == http.StatusNotFound:
		return errors.New("the door has no dmc-agent for this system any more")
	case a.StatusCode == http.StatusTooManyRequests || a.StatusCode == http.StatusServiceUnavailable:
		return errors.New("the door gives its programs to others just now")
	case a.StatusCode != http.StatusOK:
		return fmt.Errorf("the door gives no program, but the answer %d", a.StatusCode)
	case a.ContentLength != o.Size: // also when it does not say how long the file is
		return errors.New("the door has a file of another size than the one that was offered")
	}
	came.N = o.Size // a part of it can be here already, so this is enough
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(to, h), a.Body)
	switch {
	case err != nil:
		return loading(ctx, err)
	case n != o.Size:
		return errors.New("the file from the door has ended too soon")
	case hex.EncodeToString(h.Sum(nil)) != o.Sum:
		return errors.New("the file from the door is not the one that was offered")
	}
	return nil
}

func loading(ctx context.Context, err error) error {
	switch {
	case errors.Is(context.Cause(ctx), context.DeadlineExceeded):
		return fmt.Errorf("the file from the door was not here after %s", view.Lasts(loadMost))
	case ctx.Err() != nil:
		return ctx.Err()
	case late(ctx, err):
		return fmt.Errorf("nothing has come from the door for %s", view.Lasts(loadStill))
	}
	return fmt.Errorf("the file from the door cannot be loaded: %w", bare(err))
}

// lively is a connection on which something has to come again and again.
type lively struct{ net.Conn }

func (l *lively) Read(b []byte) (int, error) {
	l.SetReadDeadline(time.Now().Add(loadStill))
	return l.Conn.Read(b)
}
