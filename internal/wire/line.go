package wire

import (
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"
)

// Reader reads lines. It belongs to one goroutine.
type Reader struct {
	in   io.Reader
	most int
	buf  []byte // buf[from:to] was read and not given out yet
	from int
	to   int
	seen int   // so many bytes from from on have no end of a line
	err  error // nothing more comes, and why
}

// NewReader takes lines of at most so many bytes, without their end.
func NewReader(r io.Reader, most int) *Reader { return &Reader{in: r, most: most} }

// Limit changes how long the lines from the next one on may be. The first line of a connection says who is there, and only then it
// is known how much that one may send.
func (r *Reader) Limit(most int) { r.most = most }

// line returns the bytes of the next line. They are good until the next call. A line counts only with its end: what a cut connection
// leaves behind has not arrived.
func (r *Reader) line() ([]byte, error) {
	for {
		i := bytes.IndexByte(r.buf[r.from+r.seen:r.to], '\n')
		if i >= 0 {
			r.seen += i
		} else {
			r.seen = r.to - r.from
		}
		switch {
		case r.seen > r.most:
			return nil, ErrLong // from stays, so the next call says the same
		case i >= 0:
			line := r.buf[r.from : r.from+r.seen]
			r.from, r.seen = r.from+r.seen+1, 0
			return line, nil
		case r.err == io.EOF && r.seen > 0:
			return nil, io.ErrUnexpectedEOF
		case r.err != nil:
			return nil, r.err
		}
		r.fill()
	}
}

// fill reads once. The buffer grows up to most and never further; 1 is for the end of the line.
func (r *Reader) fill() {
	if r.from > 0 && (r.from == r.to || r.to == len(r.buf)) {
		r.to = copy(r.buf, r.buf[r.from:r.to])
		r.from = 0
	}
	if r.to == len(r.buf) {
		grown := make([]byte, min(max(2*len(r.buf), 4<<10), r.most+1))
		copy(grown, r.buf[:r.to])
		r.buf = grown
	}
	for range 100 { // a reader may give nothing now and then, but not for ever
		n, err := r.in.Read(r.buf[r.to:])
		r.to += n
		r.err = err
		if n > 0 || err != nil {
			return
		}
	}
	r.err = io.ErrNoProgress
}

// First is Next for the side that has dialed, until it has a message. What a login script prints may stand before the first message,
// even on the same line.
func (r *Reader) First() (Line, error) {
	raw, err := r.line()
	if err != nil {
		return Line{}, err
	}
	return r.message(raw[max(bytes.Index(raw, []byte(`{"t":`)), 0):]) // Write begins every line like that
}

// Next returns the next line. After [ErrLong] nothing more can be read; after [ErrForm] the next line can, and the Line has the
// number for the answer if there was one. At the end it returns io.EOF, or io.ErrUnexpectedEOF inside a line.
func (r *Reader) Next() (Line, error) {
	raw, err := r.line()
	if err != nil {
		return Line{}, err
	}
	return r.message(raw)
}

func (r *Reader) message(raw []byte) (Line, error) {
	var l Line // Body is a copy, so it stays when the next line is read
	if json.Unmarshal(raw, &l) != nil || l.Kind == "" || !utf8.Valid(raw) {
		return Line{N: l.N}, ErrForm
	}
	if items(raw) > MostItems {
		r.from, r.to, r.err = 0, 0, ErrLong // so the next call says the same
		return Line{}, ErrLong
	}
	return l, nil
}

// items counts the elements of all lists in a line that is JSON. An empty list counts as one.
func items(raw []byte) int {
	n, text := 0, false
	var in []byte // the brackets that are open
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case text && c == '\\':
			i++
		case c == '"':
			text = !text
		case text:
		case c == '[' || c == '{':
			in = append(in, c)
			if c == '[' {
				n++
			}
		case c == ']' || c == '}':
			in = in[:len(in)-1]
		case c == ',' && in[len(in)-1] == '[':
			n++
		}
	}
	return n
}

// Write sends one line in one Write, so lines of several goroutines do not mix on a connection. n is 0 for what answers no
// request, body nil for a line without one. It does not look at the length: see [MostAnswer].
func Write(w io.Writer, kind string, n int64, body any) error {
	line := struct {
		Kind string `json:"t"` // as in Line
		N    int64  `json:"n,omitempty"`
		Body any    `json:"b,omitempty"`
	}{kind, n, body}
	b, err := json.Marshal(line) // it never has an end of a line inside
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}
