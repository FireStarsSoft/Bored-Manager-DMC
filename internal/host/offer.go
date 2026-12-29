package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// offered is an offer that counts here; nil: none does. The controller may have been captured, so it is looked at once more on this side: it never
// leads back to an older program, and nothing of it is shown that is no version. The door has one file for each system, and it is for amd64.
func offered(o *wire.Offer, version, arch string) *wire.Offer {
	if o == nil || !o.Right() || !view.Older(version, o.Version) || arch != "amd64" {
		return nil
	}
	return o
}

// Offer is a newer dmc-agent at the door, as the status has it.
type Offer struct {
	wire.Offer
	Agreed bool `json:"agreed,omitempty"` // somebody here has said yes to exactly this one, and that still counts
	Broken bool `json:"broken,omitempty"` // it did not work here before. Nobody is asked again; who wants it names it
}

// Program is the offer as a yes has it.
func (o Offer) Program() conf.Program { return conf.Program{Version: o.Version, SHA256: o.Sum} }

// Loads is a program from the door that cannot take its place yet.
type Loads struct {
	Version string     `json:"version"`
	Why     string     `json:"why,omitempty"`  // the last try has failed
	Next    *time.Time `json:"next,omitempty"` // when the next one begins; absent: one goes on
	Held    bool       `json:"held,omitempty"` // it does not take its place, whether its file is here or not. Why says the reason
}

// Arrives is where the program from the door goes. Package setup has it.
type Arrives struct {
	To   string                                          // the file
	Room func() error                                    // see Bringer
	Turn func() (free func(), err error)                 // likewise
	Try  func(ctx context.Context, version string) error // likewise
}

// fetch is what the server knows of the program that somebody here has said yes to. Only its goroutine uses it.
type fetch struct {
	Bringer
	address string    // of the door that Load asks
	at      time.Time // of the yes that it loads for
	looked  bool      // once in the life of this agent
	old     time.Time // of a yes that is older than this agent. A new start ends it
	unsaid  time.Time // since when the controller answers and does not offer the program; zero: it does, or does not answer

	ended time.Time // of the yes that has ended here last. It does not count any more, whatever update.json says
	why   string    // it has ended
	again time.Time // when that is written into update.json once more; zero: it was not tried yet
}

// mostUnsaid is how long a controller may answer without the offer before a yes to that ends. After its start it has to read the file at the
// door first, and that takes some seconds.
const mostUnsaid = 2 * time.Minute

// writeAgain is between two tries to write down how a yes has ended.
const writeAgain = time.Minute

// load looks whether somebody has said yes to the offer, brings the file, and puts into the status how that stands. It never puts a file in its
// place: for that it has to be here and still offered, and that is when there is no Loads.
func (s *server) load(ctx context.Context, n *Status) {
	at, f := s.o.Arrives, &s.fetch
	if at == nil {
		return
	}
	u, err := conf.LoadUpdate(s.o.Files.Update) // with a wrong file nobody has said yes
	yes := u.Agreed
	if !f.looked {
		if f.looked = true; yes != nil {
			f.old = yes.At
		}
		os.Remove(PartName(at.To)) // of an agent that was ended by force
	}
	if n.Offer != nil {
		n.Offer.Broken = slices.Contains(u.Broken, n.Offer.Program())
	}
	switch {
	case yes == nil && err == nil: // a cancel has taken away what was there at that moment, and the file can have come after that
		f.drop()
	case yes != nil && !yes.Begun.IsZero(): // its file is in use now. The yes may come back and wait again, and then the file is still here
	case yes == nil || yes.Over(time.Now()) || yes.At.Equal(f.old) || !s.conf.HasJoined():
		f.End()
	default:
		s.loadFor(ctx, *yes, n)
		return
	}
	f.unsaid = time.Time{}
}

// loadFor is load for a yes that counts and waits.
func (s *server) loadFor(ctx context.Context, yes conf.Agreed, n *Status) {
	at, f := s.o.Arrives, &s.fetch
	if yes.At.Equal(f.ended) {
		s.over(ctx, yes, n)
		return
	}
	var now *wire.Offer
	if n.Offer != nil {
		now, n.Offer.Agreed = &n.Offer.Offer, yes.Program == n.Offer.Program()
	}
	if yes.Load == 0 {
		f.End()
		return
	}
	if address := s.conf.Address; address != f.address || !yes.At.Equal(f.at) { // after a cancel the file of the yes before is gone
		f.End()
		f.address, f.at, f.Load, f.Room, f.Turn, f.Try = address, yes.At, far.Way{Address: address, Times: s.o.Times.Door}.Load, at.Room, at.Turn, at.Try
	}
	switch {
	case n.State != Up || now != nil:
		f.unsaid = time.Time{}
	case f.unsaid.IsZero():
		f.unsaid = time.Now()
	}
	is := f.Bring(ctx, wire.Offer{Version: yes.Version, Size: yes.Load, Sum: yes.SHA256}, now, at.To)
	why := is.Bad
	switch {
	case is.Changed:
		why = fmt.Sprintf("the door has another file now, of dmc-agent %s. Whoever wants that one says yes to it", now.Version)
	case !f.unsaid.IsZero() && time.Since(f.unsaid) >= mostUnsaid:
		f.drop()
		why = "the controller does not offer it any more"
	}
	switch {
	case why != "":
		f.ended, f.why, f.again = yes.At, why, time.Time{}
		s.o.Say(fmt.Sprintf("dmc-agent %s does not come from the door: %s", view.Clean(yes.Version, 100), why))
		s.over(ctx, yes, n)
	case !f.unsaid.IsZero(): // it may have been taken back
		n.Loads = &Loads{Version: view.Clean(yes.Version, 100), Why: "the controller does not offer it just now", Held: true}
	case !is.Here:
		n.Loads = &Loads{Version: view.Clean(yes.Version, 100), Why: is.Why}
		if !is.Next.IsZero() {
			next := is.Next.UTC().Truncate(time.Second)
			n.Loads.Next = &next
		}
	}
}

// over writes down that nothing comes of a yes. Until that has worked, the status says that the program does not take its place: update.json
// still has the yes then, and the file can still be there too.
func (s *server) over(ctx context.Context, yes conf.Agreed, n *Status) {
	f := &s.fetch
	if n.Offer != nil {
		n.Offer.Agreed = false
	}
	if !time.Now().Before(f.again) {
		ctx, stop := context.WithTimeout(ctx, 3*time.Second) // an agent that waits says nothing
		defer stop()
		_, err := conf.ChangeUpdate(ctx, s.o.Files.Update, func(u *conf.Update) bool {
			mine := u.Agreed != nil && u.Agreed.Program == yes.Program && u.Agreed.At.Equal(yes.At)
			if mine {
				u.End(time.Now(), f.why, false)
			}
			return mine
		})
		if err == nil {
			return
		}
		if f.again.IsZero() {
			s.o.Say("cannot write how the update has ended, and tries it again: " + err.Error())
		}
		f.again = time.Now().Add(writeAgain)
	}
	n.Loads = &Loads{Version: view.Clean(yes.Version, 100), Why: f.why, Held: true}
}

// Bringer loads the program that somebody at this computer has said yes to. The one who puts it in its place calls Bring again and again, and
// does all the rest.
type Bringer struct {
	// Load writes the file of an offer, see Load of far.Way. When it returns no error, all of it has the right size and hash.
	Load func(ctx context.Context, o wire.Offer, to io.Writer) error
	// Room says when the drive for it is too full. nil: nobody looks.
	Room func() error
	// Turn keeps every install away from the file for a moment. nil: there is none.
	Turn func() (free func(), err error)
	// Try runs the file that has come, and says why it is of no use. nil: nobody tries it.
	Try func(ctx context.Context, version string) error

	all   sync.WaitGroup
	turn  sync.Mutex // held by the goroutine that loads: all files have the same names. It is taken before mu
	mu    sync.Mutex // guards all below
	want  wire.Offer
	to    string
	stop  context.CancelFunc // of the load that goes on; nil: none does
	tries int                // that have failed
	next  time.Time          // of the next one
	why   string             // the last one has failed
	here  bool               // the file was loaded
	bad   string             // it is the right one, and of no use
}

// Brought is how far it is.
type Brought struct {
	Here bool // the file is in its place
	// Changed: the door has another file by now. The yes was not for that one, so somebody has to say it again.
	Changed bool
	Bad     string    // the file has come as it was offered, and is of no use: why. It is gone
	Why     string    // the last try has failed. That says nothing against the program
	Next    time.Time // when the next one begins; zero: one goes on
}

// waits are those after a try that has failed. The last one is for all others too, for as long as the yes counts.
var waits = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute}

// Bring says how far it is with the file of an offer, which gets the name to, and begins or tries again when it is time. It does not wait. now is what
// the door offers at this moment; nil: that is not known, such as without a connection.
func (b *Bringer) Bring(ctx context.Context, want wire.Offer, now *wire.Offer, to string) Brought {
	if now != nil && *now != want {
		b.drop()
		return Brought{Changed: true}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.want != want || b.to != to {
		b.end()
		b.want, b.to = want, to
	}
	if b.bad != "" {
		return Brought{Bad: b.bad}
	}
	if b.here {
		if i, err := os.Lstat(to); err == nil && i.Mode().IsRegular() && i.Size() == want.Size {
			return Brought{Here: true}
		}
		b.failed(errors.New("the file was loaded, and somebody has taken it away again"))
	}
	if b.stop == nil && !time.Now().Before(b.next) {
		b.begin(ctx)
	}
	n := Brought{Why: b.why}
	if b.stop == nil {
		n.Next = b.next
	}
	return n
}

// begin loads in a goroutine of its own. The caller has mu.
func (b *Bringer) begin(ctx context.Context) {
	ctx, stop := context.WithCancel(ctx)
	b.stop = stop
	want, to := b.want, b.to
	b.all.Go(func() {
		b.turn.Lock() // one that was stopped may still be on its way out
		defer b.turn.Unlock()
		err := b.load(ctx, want, to)
		bad := ""
		if err == nil && b.Try != nil {
			if why := b.Try(ctx, want.Version); why != nil {
				bad = view.Clean(why.Error(), mostText)
				b.alone(func() error { return os.Remove(to) })
			}
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		over := ctx.Err() != nil
		stop()
		switch {
		case over: // End has forgotten it, or the agent ends. Nobody has heard that the file is here, so nobody uses it
			if err == nil && bad == "" {
				b.remove(want, to)
			}
		case err != nil:
			b.stop = nil
			b.failed(err)
		default:
			b.stop, b.here, b.why, b.bad = nil, bad == "", "", bad
		}
	})
}

// failed: the caller has mu.
func (b *Bringer) failed(err error) {
	b.here, b.why = false, view.Clean(err.Error(), mostText)
	b.next = time.Now().Add(waits[min(b.tries, len(waits)-1)])
	b.tries++
}

// drop is End for a file that nobody may use any more.
func (b *Bringer) drop() {
	b.mu.Lock()
	want, to, here := b.want, b.to, b.here
	b.end() // a load that is about to end removes its file itself
	b.mu.Unlock()
	if b.all.Wait(); here {
		b.remove(want, to)
	}
}

// remove takes away the file that was loaded, but not another one that somebody has brought to the same place. When that fails, it stays and is
// never used: whoever puts a file in place looks at its hash.
func (b *Bringer) remove(want wire.Offer, to string) {
	b.alone(func() error {
		f, err := os.Open(to)
		if err != nil {
			return err
		}
		err = is(f, want)
		if f.Close(); err != nil {
			return err
		}
		return os.Remove(to)
	})
}

// alone does something with the file while no install does.
func (b *Bringer) alone(do func() error) error {
	if b.Turn != nil {
		free, err := b.Turn()
		if err != nil {
			return err
		}
		defer free()
	}
	return do()
}

// End forgets the offer. A load that still goes on ends, and leaves nothing. A file whose load has ended well stays: when the agent
// ends, that may be the update which it has waited for, and that one needs the file. The next yes begins anew.
func (b *Bringer) End() {
	b.mu.Lock()
	b.end()
	b.mu.Unlock()
	b.all.Wait()
}

// end: the caller has mu.
func (b *Bringer) end() {
	if b.stop != nil {
		b.stop()
	}
	b.want, b.to, b.stop, b.tries, b.next, b.why, b.here, b.bad = wire.Offer{}, "", nil, 0, time.Time{}, "", false, ""
}

// load writes the file under another name, so that one with the name to is always whole and the right one. It is no program before that.
func (b *Bringer) load(ctx context.Context, want wire.Offer, to string) error {
	if b.Room != nil {
		if err := b.Room(); err != nil {
			return err
		}
	}
	if err := os.Remove(PartName(to)); err != nil && !errors.Is(err, os.ErrNotExist) { // of an agent that was ended by force
		return err
	}
	f, err := os.OpenFile(PartName(to), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err = b.Load(ctx, want, f); err == nil {
		err = f.Sync()
	}
	if err == nil { // what lies on the disk is what will run
		err = is(f, want)
	}
	if err == nil {
		err = f.Chmod(0o755) // Windows has no such thing
	}
	if err = errors.Join(err, f.Close()); err == nil {
		if err = ctx.Err(); err == nil {
			err = b.alone(func() error { return os.Rename(PartName(to), to) })
		}
	}
	if err != nil {
		os.Remove(PartName(to))
	}
	return err
}

// PartName is that of a file which is not whole yet. It does not end in .exe.
func PartName(to string) string { return to + ".part" }

// is tells whether a file has the size and the hash of an offer.
func is(f *os.File, want wire.Offer) error {
	h := sha256.New()
	n, err := io.Copy(h, io.NewSectionReader(f, 0, want.Size+1))
	if err == nil && (n != want.Size || hex.EncodeToString(h.Sum(nil)) != want.Sum) {
		err = fmt.Errorf("%s is not the file that was offered", f.Name())
	}
	return err
}
