package speed

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sync/atomic"
	"time"
)

// A gauge is the short measurement that dmc makes by itself: both ways one after the other over one connection, in about a second. It is
// not as exact as [Give] and [Take], which count for seconds. In exchange it is short enough to be made before a job begins.
//
// These are its times and amounts, all of them. When and how often it is made is not decided here.
const (
	gaugeGives  = 500 * time.Millisecond // so long one side gives
	gaugeSkips  = 250 * time.Millisecond // of it are left out, from the first byte that arrives
	gaugeCounts = 250 * time.Millisecond // or longer is counted: all that comes after that

	// gaugeStill is how long nothing may arrive while it is counted. Over Wi-Fi a good line has paused for up to 231 ms, and one that is no
	// good for a second. An ssh gives on what it gets in pieces of 32 KiB, so one of them has to fit into it on a slow line too.
	gaugeStill = 300 * time.Millisecond

	// GaugeBytes is the most for one way, and GaugeTime for all of it. Each side keeps both by itself, whatever the other one does.
	GaugeBytes = 120_000_000
	GaugeTime  = 5 * time.Second

	block = 1 << 20 // is given again and again
)

// Why there is no speed. These are told to others and shown in a narrow place, so they are short and always the same.
var (
	ErrStill = errors.New("the line stood still")
	ErrSlow  = errors.New("it took too long")
	ErrWrong = errors.New("the other side was wrong")
	ErrCut   = errors.New("the line was cut")
)

// byStill is what stands in Count.LimitedBy instead of a speed.
const byStill = "still"

// Both is a gauge, as both sides know it at the end.
type Both struct {
	To   Count // from the side that called Gauge
	Back Count
}

// Gauge gives first and then takes. The other side calls [Gauged]. most is the most for one way. used is what has gone both ways, also when
// it failed.
//
// Not everything that is measured over has deadlines: a pipe to a program has none. So at the end of the time, or of ctx, it calls cut,
// which closes c, and comes back without waiting for that. In any other case the caller closes it.
func Gauge(ctx context.Context, c io.ReadWriter, cut func(), most int64) (b Both, used int64, err error) {
	return gauge(ctx, c, cut, most, func(g *gauging) (b Both, err error) {
		if b.To, err = g.give(); err == nil {
			b.Back, err = g.take()
		}
		return b, err
	})
}

// Gauged is the other side of [Gauge]. Its result is that one's.
func Gauged(ctx context.Context, c io.ReadWriter, cut func(), most int64) (b Both, used int64, err error) {
	return gauge(ctx, c, cut, most, func(g *gauging) (b Both, err error) {
		if b.To, err = g.take(); err == nil {
			b.Back, err = g.give()
		}
		return b, err
	})
}

func gauge(ctx context.Context, c io.ReadWriter, cut func(), most int64, do func(*gauging) (Both, error)) (Both, int64, error) {
	ctx, stop := context.WithTimeout(ctx, GaugeTime)
	defer stop()
	g := &gauging{r: bufio.NewReader(c), w: c, most: most}
	type result struct {
		b   Both
		err error
	}
	over := make(chan result, 1)
	go func() {
		b, err := do(g)
		over <- result{b, err}
	}()
	select {
	case r := <-over:
		if r.err != nil {
			return Both{}, g.used.Load(), r.err
		}
		return r.b, g.used.Load(), nil
	case <-ctx.Done():
	}
	cut()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Both{}, g.used.Load(), ErrSlow
	}
	return Both{}, g.used.Load(), ErrCut
}

// gauging is one side. Both ways share the connection, so what is given is in pieces, each with its length before it; the length 0 is the
// end. After that comes the line of the side that has counted.
type gauging struct {
	r    *bufio.Reader
	w    io.Writer
	most int64
	used atomic.Int64
}

const pieceHead = 4

// newBlock is random, so that an ssh that makes everything shorter finds nothing. Its pieces are ready to be sent.
func newBlock() []byte {
	b := make([]byte, block)
	rand.Read(b)
	for at := 0; at < block; at += piece {
		binary.BigEndian.PutUint32(b[at:], piece-pieceHead)
	}
	return b
}

func (g *gauging) give() (n Count, err error) {
	b := newBlock()
	sent, at := int64(0), 0
	var until time.Time // it begins with the first piece that has left: what was before is no part of the speed
	for until.IsZero() || time.Now().Before(until) {
		if sent+piece+pieceHead > g.most {
			break
		}
		g.used.Add(piece)
		if _, err := g.w.Write(b[at : at+piece]); err != nil {
			return n, ErrCut
		}
		sent, at = sent+piece, (at+piece)%block
		if until.IsZero() {
			until = time.Now().Add(gaugeGives)
		}
	}
	g.used.Add(pieceHead)
	if _, err := g.w.Write(make([]byte, pieceHead)); err != nil {
		return n, ErrCut
	}
	if n, err = g.hear(); err != nil {
		return n, err
	}
	switch {
	case n.LimitedBy == byStill:
		return n, ErrStill
	case n.Bytes <= 0 || n.Bytes > sent || n.Micros <= 0 || n.Micros > GaugeTime.Microseconds() || n.LimitedBy != ByTime && n.LimitedBy != ByBytes:
		return n, ErrWrong
	}
	return n, nil
}

// hear reads the line of the side that has counted, and nothing after it.
func (g *gauging) hear() (n Count, err error) {
	line := make([]byte, 0, mostLine)
	for len(line) < mostLine {
		c, err := g.r.ReadByte()
		if err != nil {
			return n, ErrCut
		}
		if c == '\n' {
			if json.Unmarshal(line, &n) != nil {
				return n, ErrWrong
			}
			return n, nil
		}
		line = append(line, c)
	}
	return n, ErrWrong
}

func (g *gauging) take() (Count, error) {
	n, err := g.count()
	if err != nil && err != ErrStill {
		return n, err
	}
	line, _ := json.Marshal(n) // two numbers and a word
	if _, failed := g.w.Write(append(line, '\n')); failed != nil {
		return n, ErrCut
	}
	return n, err
}

// count takes all until the end. As with [Take], what is left out is never more than a quarter of what may come. It counts from one arrival
// to another, the first of them the last one that is left out. So a pause between two is always part of the time: what it has held up comes at
// once after it, and without the pause that would be a speed that no line has.
func (g *gauging) count() (n Count, err error) {
	var (
		b      = make([]byte, piece)
		got    int64
		left   uint32    // of this piece
		starts time.Time // from then on it is to be counted
		from   time.Time // since then it is: the last bytes before that
		before int64     // had come until then
		last   time.Time // when something came
		still  bool
	)
	for {
		if left == 0 {
			if _, err := io.ReadFull(g.r, b[:pieceHead]); err != nil {
				return n, ErrCut
			}
			got += pieceHead
			g.used.Add(pieceHead)
			if left = binary.BigEndian.Uint32(b); left > piece {
				return n, ErrWrong
			}
			if left == 0 {
				break
			}
		}
		k, err := g.r.Read(b[:min(int64(left), piece)])
		if err != nil {
			return n, ErrCut
		}
		now, had := time.Now(), got
		got += int64(k)
		g.used.Add(int64(k))
		left -= uint32(k)
		if got > g.most {
			return n, ErrWrong
		}
		if starts.IsZero() {
			starts, last = now.Add(gaugeSkips), now
		}
		if from.IsZero() && got >= g.most/4 && now.Before(starts) {
			starts = now
		}
		if !now.Before(starts) {
			if from.IsZero() {
				from, before = last, had
			}
			still = still || now.Sub(last) > gaugeStill
			n.Bytes, n.Micros = got-before, now.Sub(from).Microseconds()
		}
		last = now
	}
	if n.LimitedBy = ByTime; n.Micros < gaugeCounts.Microseconds() {
		n.LimitedBy = ByBytes
	}
	switch {
	case still:
		return Count{LimitedBy: byStill}, ErrStill
	case n.Bytes <= 0 || n.Micros <= 0:
		return n, ErrWrong
	}
	return n, nil
}
