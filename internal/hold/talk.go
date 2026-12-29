package hold

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// Language is the number of what stands in this file and in [record]. A new field, word or kind of frame does not change it: who does not
// know one leaves it out, or refuses a word with a reason. Only from a command that should be started nothing is left out: with a field
// that a dmc-agent does not know it is refused. A newer dmc sees in the greeting, which comes first, what it can ask for.
//
// Over a connection comes first a [Greeting], then a [Request], each a line of JSON, and then frames in both directions: a byte for the
// kind, four for the length, and so many bytes. Every byte of stdin, stdout and stderr counts from the start of the command: the request
// says how many of the output are there already, the first [State] how many of the input. So the next connection goes on where the last
// one ended.
const Language = 1

// Greeting is the first line of dmc-agent job. It comes before anything is asked for.
type Greeting struct {
	Hold    int    `json:"hold"` // Language
	Version string `json:"version"`
}

// What a request can want.
const (
	wantRun  = "run"  // start it, unless it was started before
	wantBack = "back" // only go on with it

	// These three have a key of their own: whoever may start programs as this user here may also do this.
	wantAttach = "attach" // go on with it in place of the caller, who is gone. With Again: it was let in before
	wantStop   = "stop"   // a message: end it. The caller stays the caller
	wantList   = "list"   // tell what is kept of a job; without a Project: of each job with this ID
)

// Request is what the one who sent the command says, once in each connection.
type Request struct {
	Want string `json:"want"`
	Name
	Key     string `json:"key"`
	Machine string `json:"machine"` // of the seat

	Args  []string `json:"args,omitempty"`  // these seven only to run
	Env   []string `json:"env,omitempty"`   // on top of what a program has over there
	CPU   int64    `json:"cpu,omitempty"`   // thousandths of a thread, that it may use; 0: no limit
	Mem   int64    `json:"mem,omitempty"`   // bytes
	Drive string   `json:"drive,omitempty"` // the name of one over there, or a kind; empty: the first one with room
	Disk  int64    `json:"disk,omitempty"`  // bytes that the command needs there
	Spare int64    `json:"spare,omitempty"` // bytes that have to stay free besides

	Out int64 `json:"out"` // so many bytes of stdout have come
	Err int64 `json:"err"`

	Again bool `json:"again,omitempty"` // the same may have been sent before, and may still be on its way

	strange string // a field of a command to run that this version does not know, in words
}

// readRequest reads what stands in one line.
func readRequest(line []byte) (q Request, err error) {
	if err = json.Unmarshal(line, &q); err != nil || q.Want != wantRun {
		return q, err
	}
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if err := d.Decode(new(Request)); err != nil {
		q.strange = strings.TrimPrefix(err.Error(), "json: ")
	}
	return q, nil
}

// environ is the line that dmc-agent job puts in front of a request: the environment of a program that ssh starts. It does not go over the
// disk or into the settings of a unit, because there can be secrets in it.
type environ struct {
	Environ []string `json:"environ"`
	Umask   *int     `json:"umask,omitempty"` // Linux
}

// The words for how a command stands.
const (
	running   = "running"
	suspended = "suspended" // only on the disk: who connects wakes it
	Ended     = "ended"
	Lost      = "lost"    // it was started, and its holder is gone
	Refused   = "refused" // see State.Code and Why
	Listed    = "listed"  // the end of what wantList gets
)

// State is what the holder says about its command: when somebody has connected, when something changes, and at the end, behind all output.
type State struct {
	What  string `json:"what"`
	In    int64  `json:"in"`                // so many bytes of stdin have come, when this connection was made
	Stops int    `json:"stops,omitempty"`   // so often its callers told it to end
	Asked int    `json:"asked,omitempty"`   // so often others did: wantStop, or the limit
	Held  bool   `json:"held,omitempty"`    // somebody is connected to it; only said to wantAttach and wantStop
	Bare  bool   `json:"bare,omitempty"`    // its caller was gone before anything of stdin had come, so that counts as empty
	Full  string `json:"full,omitempty"`    // there is no room for the output here, in words; the command waits
	Firm  string `json:"firm,omitempty"`    // it would have been suspended, and why this computer cannot do that
	Times string `json:"times,omitempty"`   // what is wrong in agent.toml with the times for this
	Slept int64  `json:"slept_s,omitempty"` // it was suspended for so long, until this connection
	Among string `json:"among,omitempty"`   // other jobs were at work in its folder when it started, in words

	Exit   int64  `json:"exit"`              // of one that has ended
	Unable int    `json:"unable,omitempty"`  // 126 or 127: it could not be started, see Why
	Limit  int64  `json:"limit_s,omitempty"` // it was ended because it had been suspended for so long
	Short  bool   `json:"short,omitempty"`   // the end of the output is missing: there was no room for it
	Code   int    `json:"code,omitempty"`    // of dmc, for one that is refused
	Why    string `json:"why,omitempty"`
	Never  bool   `json:"never,omitempty"` // of one that is refused: it is certain that it does not run, and that it will not
	Else   bool   `json:"else,omitempty"`  // of one that is refused: somebody else goes on with it now
	Past   bool   `json:"past,omitempty"`  // of one that is lost: only its output is, because somebody has fetched that
}

// The kinds of frames.
const (
	sign = 'p' // only a sign of life, in both directions

	input     = 'i' // to the holder: a part of stdin
	inputZ    = 'z' // there is no more
	stop      = 'k' // end the command; the second time by force
	taken     = 'a' // everything has come, and need not be kept
	toldKind  = 's' // from the holder: a State
	output    = 'o' // a part of stdout
	errput    = 'e' // of stderr
	usedKind  = 'u' // the command has taken so many bytes of stdin
	foundKind = 'f' // a Found, for wantList
	mostFrame = 1 << 20
	oneFrame  = 32 << 10
)

// window is how much of stdin may be on its way: it lies in the memory of both sides.
const window = 1 << 20

// mostLine is the longest line. A command line of Linux can have 2 MiB.
const mostLine = 8 << 20

// line is one connection.
type line struct {
	r    *bufio.Reader
	c    io.ReadWriteCloser
	gone chan struct{} // closed when it is over

	silence time.Duration // set only by the goroutine that reads
	mute    bool          // guarded by once: it was cut because nothing came

	mu     sync.Mutex // guards writes
	once   sync.Once
	closed error // what Close has said; to be read after shut
}

func newLine(c io.ReadWriteCloser, silence time.Duration) *line {
	l := &line{c: c, gone: make(chan struct{}), silence: silence}
	l.r = bufio.NewReaderSize(waking{l}, 64<<10)
	return l
}

// waking cuts the connection when a read waits too long. The time between two reads does not count: then it is this side that is slow.
type waking struct{ l *line }

func (w waking) Read(b []byte) (int, error) {
	defer time.AfterFunc(w.l.silence, func() { w.l.shut(true) }).Stop()
	return w.l.c.Read(b)
}

func (l *line) close() { l.shut(false) }

func (l *line) shut(mute bool) {
	l.once.Do(func() {
		l.mute = mute
		close(l.gone) // before the end of a Close that takes its time
		l.closed = l.c.Close()
	})
}

func (l *line) put(kind byte, data []byte) error {
	b := make([]byte, 5+len(data))
	b[0] = kind
	binary.BigEndian.PutUint32(b[1:], uint32(len(data)))
	copy(b[5:], data)
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err := l.c.Write(b)
	return err
}

func (l *line) tell(kind byte, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return l.put(kind, b)
}

func (l *line) get() (kind byte, data []byte, err error) {
	var head [5]byte
	if _, err := io.ReadFull(l.r, head[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(head[1:])
	if n > mostFrame {
		return 0, nil, errors.New("what comes is not from dmc")
	}
	data = make([]byte, n)
	_, err = io.ReadFull(l.r, data)
	return head[0], data, err
}

// writeLine writes one of the first lines.
func writeLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err == nil {
		_, err = w.Write(append(b, '\n'))
	}
	return err
}

// readLine returns one of them as it is, without its end.
func readLine(r *bufio.Reader, most int) ([]byte, error) {
	var all []byte
	for {
		part, err := r.ReadSlice('\n')
		if all = append(all, part...); len(all) > most {
			return nil, errors.New("the line is too long")
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			if err != nil {
				return nil, err
			}
			return all[:len(all)-1], nil
		}
	}
}

// mostNoise is how much a shell over there may say before the greeting, as from its start files.
const mostNoise = 64 << 10

// greeting looks for the first line of dmc-agent job.
func greeting(r *bufio.Reader) (g Greeting, err error) {
	for left := mostNoise; left > 0; {
		b, err := readLine(r, mostNoise)
		if err != nil {
			return g, err
		}
		if json.Unmarshal(b, &g) == nil && g.Hold > 0 {
			return g, nil
		}
		g, left = Greeting{}, left-len(b)-1
	}
	return g, fmt.Errorf("no dmc-agent answers there")
}
