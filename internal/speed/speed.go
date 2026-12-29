// Package speed measures how fast bytes get from one computer to another, one way at a time, over a connection that is there already and
// carries nothing else.
//
// One side gives and the other takes. Only who takes can count what has arrived, so that side does: it leaves out the beginning, in which
// a connection finds its speed, counts for some seconds, sends one line, a [Count], and reads on until the other side has closed. Each
// side has its own limits, whatever the other one does.
package speed

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

const (
	skip   = 2 * time.Second // left out at the beginning
	counts = 6 * time.Second

	// Time and Bytes are the most for one way, with what is left out. Up to a line of 1 Gbit/s the time is over first.
	Time  = 13 * time.Second
	Bytes = 1_000_000_000

	trips     = 10
	tripsTime = 10 * time.Second // for all of them

	// linger is how long the line with what was counted has to arrive when the other side gives on and no more may be taken: the half of a
	// long round trip, and once more when it was lost. The next way waits for its place no longer than a second.
	linger = 500 * time.Millisecond

	piece    = 64 << 10
	mostLine = 200
)

// Conn is what is measured over, such as a *tls.Conn.
type Conn interface {
	io.ReadWriter
	SetReadDeadline(time.Time) error
	SetDeadline(time.Time) error
	CloseWrite() error
	NetConn() net.Conn // closed when the time is over
}

// Count is what one side has counted.
type Count struct {
	Bytes     int64  `json:"bytes"`
	Micros    int64  `json:"us"`
	LimitedBy string `json:"limited_by"` // what has ended it: see ByTime
}

// The words of Count.LimitedBy.
const (
	ByTime  = "time"
	ByBytes = "bytes"
)

// Rate is a Count with what it means.
type Rate struct {
	Bits int64 `json:"bits_per_s"`
	Count
}

// Rate returns the speed.
func (n Count) Rate() Rate { return Rate{int64(float64(n.Bytes) * 8e6 / float64(n.Micros)), n} }

// Result is a whole measurement, as dmc speedtest --json prints it. A new field does not change Format.
type Result struct {
	Format    int       `json:"format"`
	Machine   string    `json:"machine"`
	At        time.Time `json:"at"` // when it began
	RoundTrip int64     `json:"round_trip_us"`
	Streams   int       `json:"streams"` // connections at a time
	To        Rate      `json:"to_agent"`
	From      Rate      `json:"from_agent"`
}

// Format is the number of [Result].
const Format = 1

var (
	errEnded  = errors.New("the connection ended before the speed could be counted. It was cut, or speed_gb_per_day over there is used up")
	errSilent = errors.New("nothing has arrived while it was counted")
	errLate   = fmt.Errorf("the other side did not end within %s", view.Lasts(Time))
	errWrong  = errors.New("what the other side says that it has counted cannot be right")
)

// Ask sends a byte and waits until it is back, several times, and returns the time in the middle. The other side calls [Echo].
func Ask(c Conn) (time.Duration, error) {
	c.SetDeadline(time.Now().Add(tripsTime))
	defer c.SetDeadline(time.Time{})
	var took []time.Duration
	b := make([]byte, 1)
	for range trips {
		at := time.Now()
		if _, err := c.Write(b); err != nil {
			return 0, fmt.Errorf("the round trips: %w", bare(err))
		}
		if _, err := io.ReadFull(c, b); err != nil {
			return 0, fmt.Errorf("the round trips: %w", bare(err))
		}
		took = append(took, time.Since(at))
	}
	slices.Sort(took)
	return (took[trips/2-1] + took[trips/2]) / 2, nil
}

// Echo is the other side of [Ask].
func Echo(c Conn) error {
	c.SetDeadline(time.Now().Add(tripsTime))
	defer c.SetDeadline(time.Time{})
	b := make([]byte, 1)
	for range trips {
		if _, err := io.ReadFull(c, b); err != nil {
			return bare(err)
		}
		if _, err := c.Write(b); err != nil {
			return bare(err)
		}
	}
	return nil
}

// Give sends until the other side says what it has counted, and no more than most. sent is never less than what has left. Afterwards
// the caller closes the connection.
func Give(c Conn, most int64) (n Count, sent int64, err error) {
	began := time.Now()
	defer time.AfterFunc(Time, func() { c.NetConn().Close() }).Stop()
	c.SetDeadline(time.Time{})
	type told struct {
		n   Count
		err error
	}
	heard := make(chan told, 1)
	go func() {
		n, err := hear(c)
		c.SetDeadline(time.Now()) // it waits in a Write, for bytes that nobody needs any more
		heard <- told{n, err}
	}()
	b := make([]byte, piece)
	for err == nil && sent < most {
		part := b[:min(piece, most-sent)]
		sent += int64(len(part))
		_, err = c.Write(part)
	}
	if err == nil {
		c.CloseWrite() // the other side may be ready to take more
	}
	t := <-heard
	// What the system still has to send would only be in the way of what comes next.
	if l, ok := c.NetConn().(interface{ SetLinger(int) error }); ok {
		l.SetLinger(0)
	}
	switch {
	case t.err != nil && time.Since(began) >= Time:
		return n, sent, errLate
	case t.err != nil:
		return n, sent, t.err
	case t.n.Bytes <= 0 || t.n.Bytes > sent || t.n.Micros <= 0 || t.n.Micros > Time.Microseconds() || t.n.LimitedBy != ByTime && t.n.LimitedBy != ByBytes:
		return n, sent, errWrong
	}
	return t.n, sent, nil
}

// hear reads the line of the side that has counted.
func hear(r io.Reader) (n Count, err error) {
	b := make([]byte, 0, mostLine)
	for len(b) < mostLine {
		k, err := r.Read(b[len(b):mostLine])
		b = b[:len(b)+k]
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			if json.Unmarshal(b[:i], &n) != nil {
				return n, errWrong
			}
			return n, nil
		}
		if errors.Is(err, io.EOF) {
			return n, errEnded
		}
		if err != nil {
			return n, bare(err)
		}
	}
	return n, errWrong
}

// Take counts what comes, says so to the other side, and waits until that one has closed. It takes no more than most. got is all that
// has come, also what was not counted, but for one byte too many, which shows that the other side gives on. Afterwards the caller closes
// the connection.
//
// A line can be so fast that most is there before the beginning is over. So what is left out is never more than a quarter of it.
func Take(c Conn, most int64) (n Count, got int64, err error) {
	began := time.Now()
	defer time.AfterFunc(Time, func() { c.NetConn().Close() }).Stop()
	c.SetDeadline(time.Time{})
	c.SetReadDeadline(began.Add(skip))
	b := make([]byte, piece)
	var from time.Time // since when it counts
	before := int64(0) // came until then
	for n.LimitedBy == "" {
		k, err := c.Read(b[:min(piece, most-got)])
		now := time.Now()
		got += int64(k)
		late, over := errors.Is(err, os.ErrDeadlineExceeded), errors.Is(err, io.EOF)
		switch {
		case err != nil && !late && !over:
			return Count{}, got, fmt.Errorf("the connection was cut: %w", bare(err))
		case from.IsZero() && over:
			return Count{}, got, errEnded
		case from.IsZero() && (late || got >= most/4):
			from, before = now, got
			c.SetReadDeadline(from.Add(counts))
		case late:
			n.LimitedBy = ByTime
		case over || got >= most:
			n.LimitedBy = ByBytes
		}
		n.Bytes, n.Micros = got-before, now.Sub(from).Microseconds()
	}
	if n.Bytes <= 0 || n.Micros <= 0 {
		return Count{}, got, errSilent
	}
	line, err := json.Marshal(n)
	if err == nil {
		_, err = c.Write(append(line, '\n'))
	}
	if err != nil {
		return Count{}, got, fmt.Errorf("the connection was cut: %w", bare(err))
	}
	// A connection that is closed while something in it is unread takes back what was sent last, and that is the line. So it reads on, and
	// when it may not, it leaves the other side the time to close first.
	c.SetReadDeadline(time.Time{})
	for err == nil && got <= most {
		var k int
		k, err = c.Read(b[:min(piece, max(most-got, 1))])
		got += int64(k)
	}
	if err == nil {
		time.Sleep(min(linger, Time-time.Since(began)))
	}
	return n, min(got, most), nil
}

// bare is an error of the network without the addresses in it: it is told to the other computer.
func bare(err error) error {
	var op *net.OpError
	if errors.As(err, &op) {
		return op.Err
	}
	return err
}
