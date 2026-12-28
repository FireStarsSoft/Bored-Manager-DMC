// Package page is the page that connects this computer to a controller. The icon opens it, in the browser of its user.
//
// It is served on 127.0.0.1 only, on a port that is free, and only as long as somebody needs it: until the computer is connected, the
// page is opened anew, or its time is over. Three things keep others out. The address has a token that is good for one time, because others
// on this computer may see the words with which a browser is started. The page has a secret of its own, without which nothing is done, and
// Host and Origin have to be right to the letter: so no page of somebody else can speak for the user. And where the system says whose a
// connection is, only those of this account get an answer.
//
// page.go is the server and its rules, words.go what it says. How a computer is checked and connected is not known here.
package page

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
)

// Options are what the program gives to the page.
type Options struct {
	// Open shows an address in the browser of this user. It must write it down nowhere.
	Open func(address string) error
	// Now is the connection of this computer when the page opens.
	Now func() Now
	// Look looks at an address without a code, and Check whether this computer could join with one. Both change nothing.
	Look  func(ctx context.Context, address string) Answer
	Check func(ctx context.Context, code pin.Join) Answer
	// Connect joins as machine. It calls begin before the code is used up. When that says no, or ctx has ended before, nothing may change;
	// after it, ctx does not count any more: a code that is used up has to be written down.
	Connect func(ctx context.Context, code pin.Join, machine string, begin func() bool) Answer

	times times                    // zero: the usual ones
	mine  func(conn net.Conn) bool // the other side is a program of this account; nil: ask the system
}

// Now is what the page says of this computer before anything is typed.
type Now struct {
	Machine string // empty: it is not connected
	Address string // of the door
	Command string // that connects this computer without a page
}

// Answer is what came of a press on a button. Its texts are fit for a terminal, and never have the code in them.
type Answer struct {
	Error   string
	Steps   []host.Step
	Machine string // the name with which this computer could join now; empty: it cannot
	Notes   []Note
	Done    string // what has come about. Nothing is left to do then, and the page ends
}

// Note is a line below the steps. Code is something to type, with After behind it.
type Note struct {
	Kind  string `json:"kind,omitempty"` // empty, or one of those below
	Text  string `json:"text"`
	Code  string `json:"code,omitempty"`
	After string `json:"after,omitempty"`
}

// The kinds of a Note.
const (
	Set    = "set"    // how this computer is set up
	Advice = "advice" // what to look at when something is wrong
)

type times struct {
	life  time.Duration // of a page. A code lives as long
	most  time.Duration // for an answer, with some room: connect waits for a minute, after it has checked anew
	read  time.Duration // for a request to arrive
	write time.Duration // for an answer that needs no work
}

var usualTimes = times{life: 15 * time.Minute, most: 3 * time.Minute, read: 10 * time.Second, write: 10 * time.Second}

const (
	mostGuests = 16       // connections at once. A browser uses two or three
	mostHead   = 32 << 10 // a browser also sends the cookies that other programs on 127.0.0.1 have left
	mostBody   = 40 << 10 // the longest line that somebody may paste, as JSON
	mostIdle   = time.Minute
)

// Page opens the page. There is only one at a time.
type Page struct {
	o Options

	mu  sync.Mutex
	now *visit // nil: none was opened
}

// New makes one. Nothing is served before Show.
func New(o Options) *Page {
	if o.times == (times{}) {
		o.times = usualTimes
	}
	if o.mine == nil {
		o.mine = mine
	}
	return &Page{o: o}
}

// Show opens the page anew. The one before ends.
func (p *Page) Show() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.now != nil {
		p.now.end()
		p.now = nil
	}
	v, err := p.serve()
	if err != nil {
		return fmt.Errorf("the page cannot be served: %w", err)
	}
	if err := p.o.Open("http://" + v.host + "/" + v.token); err != nil {
		v.end()
		return fmt.Errorf("no browser has opened the page: %w", err)
	}
	p.now = v
	return nil
}

// Close ends the page that is open.
func (p *Page) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.now != nil {
		p.now.end()
		p.now = nil
	}
}

// visit is one page, from its opening to its end.
type visit struct {
	o      Options
	host   string // as Host has to be
	token  string // in the address, good for one time
	secret string // in the page
	server *http.Server
	ctx    context.Context // ends with the visit
	stop   context.CancelFunc
	old    *time.Timer // its time is over

	mu      sync.Mutex // guards all below
	opened  bool
	over    bool
	work    context.CancelFunc // ends the check that goes on; nil: none does
	turn    int                // the number of that check
	joining bool               // Connect works
	begun   bool               // and the code may be used up
	good    *checked
}

// checked is what could be connected just now.
type checked struct {
	code    pin.Join
	machine string
}

func (p *Page) serve() (*visit, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	v := &visit{o: p.o, host: l.Addr().String(), token: rand.Text(), secret: rand.Text()} // 128 bits or more each
	v.ctx, v.stop = context.WithCancel(context.Background())
	v.server = &http.Server{
		Handler: v, DisableGeneralOptionsHandler: true, MaxHeaderBytes: mostHead,
		ReadTimeout: p.o.times.read, WriteTimeout: p.o.times.write, IdleTimeout: mostIdle,
		ErrorLog: log.New(io.Discard, "", 0), // it would repeat what others send
	}
	v.old = time.AfterFunc(p.o.times.life, v.end)
	go v.server.Serve(&gate{Listener: l, mine: p.o.mine, places: make(chan struct{}, mostGuests)})
	return v, nil
}

// end lets nobody in any more, and nothing begins. What has to come to its end may do so.
func (v *visit) end() {
	v.mu.Lock()
	before := v.over
	v.over, v.good = true, nil
	v.mu.Unlock()
	if before {
		return
	}
	v.stop()
	v.old.Stop()
	go func() {
		ctx, stop := context.WithTimeout(context.Background(), v.o.times.most)
		defer stop()
		if v.server.Shutdown(ctx) != nil {
			v.server.Close()
		}
	}()
}

// gate lets only connections of this account in, and not too many.
type gate struct {
	net.Listener
	mine   func(net.Conn) bool
	places chan struct{}
}

func (g *gate) Accept() (net.Conn, error) {
	for {
		c, err := g.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if g.mine(c) { // first: nobody else may take the places
			select {
			case g.places <- struct{}{}:
				return &guest{Conn: c, leave: sync.OnceFunc(func() { <-g.places })}, nil
			default:
			}
		}
		c.Close()
	}
}

type guest struct {
	net.Conn
	leave func()
}

func (g *guest) Close() error {
	defer g.leave()
	return g.Conn.Close()
}

func (v *visit) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	for name, value := range map[string]string{
		"Content-Security-Policy": policy(), "X-Frame-Options": "DENY", "X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer",
		"Cache-Control": "no-store", "Cross-Origin-Opener-Policy": "same-origin", "Cross-Origin-Resource-Policy": "same-origin",
	} {
		h.Set(name, value)
	}
	origin, only := r.Header["Origin"], "http://"+v.host
	switch act := r.URL.Path == "/check" || r.URL.Path == "/connect"; {
	case r.Host != v.host, len(origin) > 1, len(origin) == 1 && origin[0] != only, act && len(origin) == 0 && r.Method == http.MethodPost:
		http.Error(w, "refused", http.StatusForbidden)
	case act && r.Method == http.MethodPost:
		v.act(w, r)
	case same(r.URL.Path, "/"+v.token) && r.Method == http.MethodGet:
		v.first(w)
	case act, same(r.URL.Path, "/"+v.token):
		http.Error(w, "refused", http.StatusMethodNotAllowed)
	default:
		http.Error(w, "there is no such page", http.StatusNotFound)
	}
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// first gives the page to the first who comes with the token. A second one means that somebody else may have been the first: then that page
// ends, whatever it does.
func (v *visit) first(w http.ResponseWriter) {
	v.mu.Lock()
	fresh := !v.opened && !v.over
	twice, begun := v.opened, v.begun
	v.opened = true
	v.mu.Unlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if fresh {
		io.WriteString(w, blank(v.o.Now(), v.secret, v.o.times.life))
		return
	}
	v.end()
	w.WriteHeader(http.StatusGone)
	io.WriteString(w, refusal(twice, begun))
}

type request struct {
	Secret  string `json:"secret"`
	Code    string `json:"code"`
	Address string `json:"address"`
}

// act is a press on a button.
func (v *visit) act(w http.ResponseWriter, r *http.Request) {
	refuse := func(status int, text string) { send(w, status, reply{Error: text}) }
	if kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || kind != "application/json" {
		refuse(http.StatusUnsupportedMediaType, "refused")
		return
	}
	var in request
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mostBody))
	if large := (*http.MaxBytesError)(nil); errors.As(err, &large) {
		refuse(http.StatusRequestEntityTooLarge, "This text is too long. Paste only the code.")
		return
	}
	if err != nil || json.Unmarshal(b, &in) != nil { // the error may repeat a part of it
		refuse(http.StatusBadRequest, "refused")
		return
	}
	if !same(in.Secret, v.secret) {
		refuse(http.StatusForbidden, "refused")
		return
	}
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(v.o.times.most))
	ctx, stop := context.WithCancel(r.Context()) // it ends when the page is closed
	defer stop()
	defer context.AfterFunc(v.ctx, stop)()
	in.Code, in.Address = strings.TrimSpace(in.Code), strings.TrimSpace(in.Address)
	if r.URL.Path == "/connect" {
		v.connect(ctx, w, in)
	} else {
		v.check(ctx, stop, w, in)
	}
}

// read finds the code in what was sent; nil: there is only an address. The errors repeat nothing that could be a code.
func (in request) read() (code *pin.Join, wrong string) {
	switch {
	case strings.Contains(in.Address, "dmc-join-"):
		return nil, "A code belongs into the field Invite Code, not into that of the address."
	case in.Code == "" && in.Address == "":
		return nil, "Paste the code first, or type the address of a controller."
	case in.Code == "" && !pin.ValidAddress(in.Address):
		return nil, "This is not the address of a controller. Write it as 192.0.2.10:7443, [2001:db8::10]:7443 or name:7443."
	case in.Code == "":
		return nil, ""
	}
	j, err := pin.ReadJoin(in.Code)
	switch {
	case err != nil:
		return nil, err.Error()
	case in.Address != "" && in.Address != j.Address:
		return nil, "This code is for the controller at " + j.Address + ". Empty the field with the other address, or get a code from the controller there."
	}
	return &j, ""
}

func (v *visit) check(ctx context.Context, stop context.CancelFunc, w http.ResponseWriter, in request) {
	v.mu.Lock()
	switch {
	case v.over:
		v.mu.Unlock()
		send(w, http.StatusGone, ended)
		return
	case v.joining:
		v.mu.Unlock()
		send(w, http.StatusConflict, reply{Error: busy})
		return
	}
	if v.work != nil {
		v.work() // it was about something else
	}
	v.turn++
	turn := v.turn
	v.work, v.good = stop, nil
	v.mu.Unlock()

	code, wrong := in.read()
	a := Answer{Error: wrong}
	switch {
	case wrong != "":
	case code == nil:
		a = v.o.Look(ctx, in.Address)
		a.Machine = ""
	default:
		a = v.o.Check(ctx, *code)
	}

	v.mu.Lock()
	current := turn == v.turn && !v.over
	if current {
		if v.work = nil; a.Machine != "" && ctx.Err() == nil {
			v.good = &checked{*code, a.Machine}
		}
	}
	over := v.over
	v.mu.Unlock()
	switch {
	case over:
		send(w, http.StatusGone, ended)
	case !current:
		send(w, http.StatusConflict, reply{Error: busy})
	default:
		send(w, http.StatusOK, written(a))
	}
}

func (v *visit) connect(ctx context.Context, w http.ResponseWriter, in request) {
	code, _ := in.read()
	v.mu.Lock()
	good := v.good
	switch {
	case v.over:
		v.mu.Unlock()
		send(w, http.StatusGone, ended)
		return
	case v.joining:
		v.mu.Unlock()
		send(w, http.StatusConflict, reply{Error: busy})
		return
	case good == nil || code == nil || *code != good.code:
		v.mu.Unlock()
		send(w, http.StatusConflict, reply{Error: "Check first. Only what was checked just now can be connected."})
		return
	}
	v.good, v.joining = nil, true
	v.mu.Unlock()

	a := v.o.Connect(ctx, good.code, good.machine, func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.over || ctx.Err() != nil {
			return false
		}
		v.begun = true
		return true
	})
	a.Machine = "" // whatever has come of it, the next attempt begins with a check
	v.mu.Lock()
	v.joining, v.begun = false, false
	over := v.over
	v.mu.Unlock()
	said := written(a)
	switch {
	case a.Done != "":
		v.end()
	case over:
		said.Over = true
	}
	send(w, http.StatusOK, said)
}

func send(w http.ResponseWriter, status int, r reply) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(r)
}
