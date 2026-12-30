package host

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/agent"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/far"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

func offer(version string, file []byte) wire.Offer {
	sum := sha256.Sum256(file)
	return wire.Offer{Version: version, Size: int64(len(file)), Sum: hex.EncodeToString(sum[:])}
}

// The controller is not believed: what is no newer version for this computer is no offer.
func TestWhichOfferCounts(t *testing.T) {
	good := offer("0.4.0", []byte("x"))
	for _, c := range []struct {
		version, arch string
		change        func(*wire.Offer)
		counts        bool
	}{
		{"0.3.1", "amd64", func(*wire.Offer) {}, true},
		{"0.4.0-pre", "amd64", func(*wire.Offer) {}, true},
		{"0.4.0", "amd64", func(*wire.Offer) {}, false}, // the same version, and maybe another file
		{"0.4.1", "amd64", func(*wire.Offer) {}, false},
		{"dev", "amd64", func(*wire.Offer) {}, false},
		{"0.3.1", "arm64", func(*wire.Offer) {}, false},
		{"0.3.1", "amd64", func(o *wire.Offer) { o.Version = "9.9.9; rm" }, false},
		{"0.3.1", "amd64", func(o *wire.Offer) { o.Version = "\x1b[2J9.9.9" }, false},
		{"0.3.1", "amd64", func(o *wire.Offer) { o.Version = "" }, false},
		{"0.3.1", "amd64", func(o *wire.Offer) { o.Size = 0 }, false},
		{"0.3.1", "amd64", func(o *wire.Offer) { o.Size = wire.MostProgram + 1 }, false},
		{"0.3.1", "amd64", func(o *wire.Offer) { o.Sum = "../../x" }, false},
	} {
		o := good
		c.change(&o)
		if got := offered(&o, c.version, c.arch); (got != nil) != c.counts {
			t.Errorf("%+v for %s on %s: %v", o, c.version, c.arch, got)
		}
	}
	if offered(nil, "0.3.1", "amd64") != nil {
		t.Error("none is one")
	}
}

// The status speaks of the offer only while the connection is there: without it nobody can load anything, and the controller may be another one.
func TestTheOfferInTheStatus(t *testing.T) {
	version := Version
	Version = "0.3.1"
	defer func() { Version = version }()
	o := offer("0.4.0", []byte("x"))
	l := &line{shown: agent.Shown{Offer: &o}}
	var n Status
	if l.into(&n); n.Offer != nil {
		t.Errorf("without a connection: %+v", n.Offer)
	}
}

// loads is a Bringer whose door is a function of the test. The clock is that of synctest.
type loads struct {
	*Bringer
	to    string
	mu    sync.Mutex
	calls []time.Duration // when it was asked. Guarded by mu
	says  func(ctx context.Context, to io.Writer) error
}

func newLoads(t *testing.T) *loads {
	l := &loads{to: filepath.Join(t.TempDir(), "dmc-agent.new.exe")}
	began := time.Now()
	l.Bringer = &Bringer{Load: func(ctx context.Context, _ wire.Offer, to io.Writer) error {
		l.mu.Lock()
		l.calls = append(l.calls, time.Since(began).Round(time.Second))
		l.mu.Unlock()
		return l.says(ctx, to)
	}}
	return l
}

// asked is when the door was asked so far.
func (l *loads) asked() []time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.calls)
}

func (l *loads) files(t *testing.T) (list string) {
	t.Helper()
	all, err := os.ReadDir(filepath.Dir(l.to))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		list += e.Name() + " "
	}
	return strings.TrimSpace(list)
}

func TestBringTheProgram(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		file := []byte("the program")
		o := offer("0.4.0", file)
		l := newLoads(t)
		if err := os.WriteFile(l.to, []byte("one from before"), 0o600); err != nil {
			t.Fatal(err)
		}
		l.says = func(_ context.Context, to io.Writer) error {
			to.Write(file[:5])
			time.Sleep(10 * time.Second)
			if got := l.files(t); got != "dmc-agent.new.exe dmc-agent.new.exe.part" {
				t.Errorf("while it loads there is %q", got)
			}
			_, err := to.Write(file[5:])
			return err
		}
		if got := l.Bring(t.Context(), o, &o, l.to); got != (Brought{}) {
			t.Errorf("it begins: %+v", got)
		}
		time.Sleep(5 * time.Second)
		if got := l.Bring(t.Context(), o, nil, l.to); got != (Brought{}) || len(l.asked()) != 1 {
			t.Errorf("half way, and the controller is away: %+v, %v", got, l.asked())
		}
		time.Sleep(6 * time.Second)
		for range 3 {
			if got := l.Bring(t.Context(), o, &o, l.to); got != (Brought{Here: true}) || len(l.asked()) != 1 {
				t.Errorf("it is here: %+v, %v", got, l.asked())
			}
		}
		if b, err := os.ReadFile(l.to); err != nil || !bytes.Equal(b, file) || l.files(t) != "dmc-agent.new.exe" {
			t.Errorf("%q, %v; there is %q", b, err, l.files(t))
		}
		if i, err := os.Stat(l.to); err != nil || runtime.GOOS != "windows" && i.Mode().Perm() != 0o755 {
			t.Errorf("%v, %v", i, err)
		}
		// Something takes it away again.
		os.Remove(l.to)
		if got := l.Bring(t.Context(), o, &o, l.to); got.Here || !strings.Contains(got.Why, "taken it away") || got.Next.Sub(time.Now()) != time.Minute {
			t.Errorf("it is gone: %+v", got)
		}
		l.End()
	})
}

// A line that is cut, or somebody in the network who changes a byte, does not end the yes, and says nothing against the program. It is tried
// again, but not all the time.
func TestALoadThatFailsIsTriedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := offer("0.4.0", []byte("the program"))
		l := newLoads(t)
		l.says = func(_ context.Context, to io.Writer) error {
			to.Write([]byte("half"))
			return errors.New("the file from the door is not\x1b[2J the one that was offered")
		}
		var last Brought
		for range int(2 * time.Hour / (2 * time.Second)) {
			last = l.Bring(t.Context(), o, &o, l.to)
			time.Sleep(2 * time.Second)
			synctest.Wait()
		}
		want := []time.Duration{0, time.Minute, 6 * time.Minute, 36 * time.Minute, 66 * time.Minute, 96 * time.Minute}
		if len(l.asked()) != len(want) {
			t.Fatalf("tried at %v, want %v", l.asked(), want)
		}
		for i := range want {
			if d := l.asked()[i] - want[i]; d < 0 || d > 15*time.Second {
				t.Errorf("tried at %v, want %v", l.asked(), want)
			}
		}
		if last.Here || last.Changed || last.Why != "the file from the door is not the one that was offered" || last.Next.IsZero() {
			t.Errorf("%+v", last)
		}
		if got := l.files(t); got != "" {
			t.Errorf("it leaves %q", got)
		}
		// Another yes begins at once.
		n := len(l.asked())
		l.End()
		l.Bring(t.Context(), o, &o, l.to)
		synctest.Wait()
		if len(l.asked()) != n+1 {
			t.Error("after End it still waits")
		}
	})
}

// What was loaded is not what the right one is, whatever Load says of it.
func TestWhatLiesOnTheDiskCounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := offer("0.4.0", []byte("the program"))
		for _, text := range []string{"", "the progra", "the pr0gram", "the program and more"} {
			l := newLoads(t)
			l.says = func(_ context.Context, to io.Writer) error { _, err := io.WriteString(to, text); return err }
			l.Bring(t.Context(), o, &o, l.to)
			synctest.Wait()
			if got := l.Bring(t.Context(), o, &o, l.to); got.Here || !strings.Contains(got.Why, "not the file that was offered") || l.files(t) != "" {
				t.Errorf("%q: %+v, there is %q", text, got, l.files(t))
			}
		}
	})
}

// The yes was for one file. When the door has another one, also one with the same version, somebody has to be asked again: before the load, in the
// middle of it, and when the file is here and waits.
func TestTheFileAtTheDoorIsAnotherOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		file := []byte("the program")
		o, other := offer("0.4.0", file), offer("0.4.0", []byte("the Program"))
		l := newLoads(t)
		l.says = func(ctx context.Context, to io.Writer) error {
			select {
			case <-time.After(10 * time.Second):
				_, err := to.Write(file)
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if got := l.Bring(t.Context(), o, &other, l.to); !got.Changed || len(l.asked()) != 0 {
			t.Errorf("before: %+v, %v", got, l.asked())
		}
		l.Bring(t.Context(), o, &o, l.to)
		time.Sleep(5 * time.Second)
		if got := l.Bring(t.Context(), o, &other, l.to); !got.Changed || got.Here || l.files(t) != "" {
			t.Errorf("in the middle: %+v, there is %q", got, l.files(t))
		}
		l.Bring(t.Context(), o, &o, l.to)
		time.Sleep(11 * time.Second)
		if got := l.Bring(t.Context(), o, &o, l.to); !got.Here {
			t.Fatalf("%+v", got)
		}
		if got := l.Bring(t.Context(), o, &other, l.to); !got.Changed || got.Here || l.files(t) != "" {
			t.Errorf("while it waits: %+v, there is %q", got, l.files(t))
		}
		// A yes to the other one while the load of the first is still on its way out: only one of them writes.
		l.Bring(t.Context(), o, nil, l.to)
		time.Sleep(time.Second)
		file = []byte("the Program")
		l.Bring(t.Context(), other, &other, l.to)
		time.Sleep(11 * time.Second)
		if got := l.Bring(t.Context(), other, &other, l.to); !got.Here {
			t.Errorf("the other one: %+v", got)
		}
		l.End() // the agent ends, and maybe because this file takes its place
		if b, _ := os.ReadFile(l.to); string(b) != "the Program" || l.files(t) != "dmc-agent.new.exe" {
			t.Errorf("%q, there is %q", b, l.files(t))
		}
	})
}

// The end of the agent ends the load too, and leaves no half of it.
func TestTheAgentEndsWhileItLoads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := offer("0.4.0", []byte("the program"))
		l := newLoads(t)
		l.says = func(ctx context.Context, _ io.Writer) error { <-ctx.Done(); return ctx.Err() }
		ctx, stop := context.WithCancel(t.Context())
		l.Bring(ctx, o, &o, l.to)
		synctest.Wait()
		stop()
		l.End()
		if got := l.files(t); got != "" {
			t.Errorf("there is %q", got)
		}
	})
}

func TestNoRoomForTheProgram(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := offer("0.4.0", []byte("the program"))
		l := newLoads(t)
		l.Room = func() error { return errors.New("5 MB are free") }
		l.Bring(t.Context(), o, &o, l.to)
		synctest.Wait()
		if got := l.Bring(t.Context(), o, &o, l.to); got.Why != "5 MB are free" || len(l.asked()) != 0 {
			t.Errorf("%+v, %v", got, l.asked())
		}
	})
}

// An install that works here has the same name for its file. The file of the door does not come in between: it is tried again.
func TestAnInstallHasTheTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := offer("0.4.0", []byte("the program"))
		l := newLoads(t)
		l.says = func(_ context.Context, to io.Writer) error { _, err := io.WriteString(to, "the program"); return err }
		busy, held := true, 0
		l.Turn = func() (func(), error) {
			if busy {
				return nil, errors.New("another install works here")
			}
			held++
			return func() { held-- }, nil
		}
		os.WriteFile(l.to, []byte("of the install"), 0o600)
		l.Bring(t.Context(), o, &o, l.to)
		synctest.Wait()
		got := l.Bring(t.Context(), o, &o, l.to)
		if b, _ := os.ReadFile(l.to); got.Why != "another install works here" || string(b) != "of the install" || l.files(t) != "dmc-agent.new.exe" {
			t.Errorf("%+v, %q, there is %q", got, b, l.files(t))
		}
		busy = false
		time.Sleep(time.Minute)
		l.Bring(t.Context(), o, &o, l.to)
		synctest.Wait()
		if got := l.Bring(t.Context(), o, &o, l.to); !got.Here || held != 0 {
			t.Errorf("%+v, held %d", got, held)
		}
	})
}

// yard is an agent with a door that only has a file. It has no connection: a test says what the controller offers.
type yard struct {
	*testing.T
	*server
	to, update string
	asked      chan string // what the door was asked for
	said       []string
}

func newYard(t *testing.T, file []byte) *yard {
	dir := t.TempDir()
	y := &yard{T: t, to: filepath.Join(dir, "dmc-agent.new"), update: filepath.Join(dir, "update.json"), asked: make(chan string, 10)}
	door := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		y.asked <- r.URL.Path
		w.Header().Set("Content-Length", fmt.Sprint(len(file)))
		w.Write(file)
	}))
	t.Cleanup(door.Close)
	y.again(door.Listener.Addr().String())
	t.Cleanup(func() { y.fetch.End() })
	return y
}

// again is a new start of the agent.
func (y *yard) again(address string) {
	y.server = &server{conf: &conf.OwnAgent{Machine: "win-2", Address: address, Door: []pin.Fingerprint{{}}},
		o: Serving{Files: Files{Update: y.update}, Times: Times{Door: far.DefaultTimes()}, Say: func(text string) { y.said = append(y.said, text) }, Arrives: &Arrives{To: y.to}}}
	if !y.conf.HasJoined() {
		y.Fatal("it has not joined")
	}
}

// looks is one look of the agent, while its controller answers. o is what that offers; nil: nothing.
func (y *yard) looks(o *wire.Offer) Status {
	n := Status{State: Up}
	if o != nil {
		n.Offer = &Offer{Offer: *o}
	}
	y.load(y.Context(), &n)
	return n
}

// agrees is the yes of somebody here.
func (y *yard) agrees(o wire.Offer, load int64) {
	y.Helper()
	if _, err := conf.ChangeUpdate(y.Context(), y.update, func(u *conf.Update) bool {
		u.Agreed = &conf.Agreed{Program: Offer{Offer: o}.Program(), At: time.Now(), Load: load}
		return true
	}); err != nil {
		y.Fatal(err)
	}
}

// comes waits until the file is here.
func (y *yard) comes(o wire.Offer) {
	y.Helper()
	for end := time.Now().Add(10 * time.Second); y.looks(&o).Loads != nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			y.Fatalf("it does not come: %+v", y.looks(&o).Loads)
		}
	}
	if i, err := os.Stat(y.to); err != nil || i.Size() != o.Size {
		y.Fatalf("%+v, %v", i, err)
	}
}

// ended looks into update.json for how the yes has ended.
func (y *yard) ended(why string) {
	y.Helper()
	u, err := conf.LoadUpdate(y.update)
	if err != nil || u.Agreed != nil || u.Last == nil || u.Last.Done || u.Last.Broken || !strings.Contains(u.Last.Why, why) || len(u.Broken) != 0 {
		y.Errorf("%+v, %+v, %v; want %q", u, u.Last, err, why)
	}
}

// From the yes in update.json to the file beside the agent, with a door that only has files. The agent asks for nothing before the yes, and
// a yes that is older than the agent is none.
func TestTheServerLoadsAfterAYes(t *testing.T) {
	file := []byte("the program")
	y := newYard(t, file)
	to, update, asked, agrees := y.to, y.update, y.asked, y.agrees
	dir := filepath.Dir(to)
	o := offer("0.4.0", file)
	look := func() Status { return y.looks(&o) }
	nothing := func(what string) {
		t.Helper()
		time.Sleep(100 * time.Millisecond)
		if list, _ := filepath.Glob(filepath.Join(dir, "dmc-agent*")); len(asked) != 0 || len(list) != 0 {
			t.Fatalf("%s: the door was asked %d times, there is %q", what, len(asked), list)
		}
	}
	if n := look(); n.Loads != nil || n.Offer.Agreed {
		t.Errorf("before a yes: %+v", n)
	}
	nothing("before a yes")
	os.WriteFile(update, []byte("{"), 0o600)
	look()
	nothing("a file that is wrong")
	agrees(o, 0)
	if n := look(); n.Loads != nil || !n.Offer.Agreed {
		t.Errorf("a yes to a file that is here: %+v", n)
	}
	nothing("a yes to a file that is here")
	agrees(o, o.Size)
	y.again(y.conf.Address)
	os.WriteFile(PartName(to), []byte("half"), 0o600) // the agent before was ended by force
	if n := look(); n.Loads != nil || n.Offer.Agreed {
		t.Errorf("the agent was started again: %+v", n)
	}
	nothing("a yes that is older than the agent")

	agrees(o, o.Size)
	if n := look(); n.Loads == nil || n.Loads.Version != "0.4.0" || n.Loads.Why != "" || n.Loads.Next != nil || !n.Offer.Agreed {
		t.Errorf("after the yes: %+v, %+v", n.Loads, n.Offer)
	}
	y.comes(o)
	if b, err := os.ReadFile(to); string(b) != string(file) || len(asked) != 1 {
		t.Errorf("%q, %v, asked %d times", b, err, len(asked))
	}
	if path := <-asked; path != map[string]string{"windows": "/w", "linux": "/l"}[runtime.GOOS] {
		t.Errorf("asked for %s", path)
	}

	o = offer("0.4.0", []byte("another one"))
	if n := look(); n.Loads != nil || n.Offer.Agreed {
		t.Errorf("the door has another file: %+v", n)
	}
	y.ended("the door has another file now")
	if !slices.ContainsFunc(y.said, func(text string) bool {
		return strings.Contains(text, "does not come from the door: the door has another file now")
	}) {
		t.Errorf("said %q", y.said)
	}
	nothing("the yes is over")

	if _, err := conf.ChangeUpdate(t.Context(), update, func(u *conf.Update) bool {
		u.Broken = []conf.Program{{Version: "0.4.0", SHA256: strings.Repeat("0", 64)}, Offer{Offer: o}.Program()}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if n := look(); !n.Offer.Broken {
		t.Error("it did not work here before, and nobody says it")
	}
}

// A file that has come whole and is another version, or does not run here, is no reason to load it again and again. The yes ends, and says why.
func TestAFileThatIsOfNoUse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := offer("0.4.0", []byte("the program"))
		l := newLoads(t)
		l.says = func(_ context.Context, to io.Writer) error { _, err := io.WriteString(to, "the program"); return err }
		why := errors.New("the door still has 0.3.9")
		l.Try = func(_ context.Context, version string) error {
			if version != "0.4.0" || l.files(t) != "dmc-agent.new.exe" {
				t.Errorf("it tries %s, and there is %q", version, l.files(t))
			}
			return why
		}
		l.Bring(t.Context(), o, &o, l.to)
		synctest.Wait()
		for range 2 {
			if got := l.Bring(t.Context(), o, &o, l.to); got != (Brought{Bad: "the door still has 0.3.9"}) || l.files(t) != "" || len(l.asked()) != 1 {
				t.Errorf("%+v, there is %q, %v", got, l.files(t), l.asked())
			}
			time.Sleep(time.Hour)
		}
		l.End()
		why = nil // the door has got the right one
		l.Bring(t.Context(), o, &o, l.to)
		synctest.Wait()
		if got := l.Bring(t.Context(), o, &o, l.to); !got.Here {
			t.Errorf("after another yes: %+v", got)
		}
	})
}

// The controller answers and has nothing newer any more: whoever looks after it has taken the version back. A program that waits for its turn does
// not get it then, and after a while the yes is over. A controller that has just started says nothing of it either, for some seconds.
func TestAVersionThatIsTakenBack(t *testing.T) {
	file := []byte("the program")
	o := offer("0.4.0", file)
	y := newYard(t, file)
	y.looks(&o)
	y.agrees(o, o.Size)
	y.comes(o)
	held := func(what string, n Status) {
		t.Helper()
		if n.Loads == nil || !n.Loads.Held || n.Loads.Why != "the controller does not offer it just now" || n.Loads.Version != "0.4.0" {
			t.Errorf("%s: %+v", what, n.Loads)
		}
		if _, err := os.Stat(y.to); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	long := func() { y.fetch.unsaid = y.fetch.unsaid.Add(-mostUnsaid) }

	held("for a moment", y.looks(nil))
	held("still", y.looks(nil))
	if n := y.looks(&o); n.Loads != nil || !n.Offer.Agreed || !y.fetch.unsaid.IsZero() {
		t.Errorf("it is offered again: %+v", n)
	}
	held("once more", y.looks(nil))
	long()
	away := Status{State: Lost}
	if y.load(t.Context(), &away); away.Loads != nil { // that it is not connected keeps it from its place already
		t.Errorf("without a connection: %+v", away.Loads)
	}
	held("after a connection that was away for long", y.looks(nil))
	long()
	if n := y.looks(nil); n.Loads != nil {
		t.Errorf("after a long time: %+v", n.Loads)
	}
	if _, err := os.Stat(y.to); err == nil {
		t.Error("the file is still there")
	}
	y.ended("the controller does not offer it any more")
	if n := y.looks(&o); n.Loads != nil || n.Offer.Agreed || len(y.asked) != 1 {
		t.Errorf("it is offered again after that: %+v, asked %d times", n, len(y.asked))
	}
	y.fetch.unsaid = time.Now().Add(-time.Hour) // of a time in which nobody had agreed
	y.looks(nil)
	y.agrees(o, o.Size)
	if n := y.looks(nil); n.Loads == nil || !n.Loads.Held {
		t.Errorf("a new yes: %+v", n.Loads)
	}
}

// A yes that has ended stays so when that cannot be written. It is said once and tried again later, and the program does not take its place meanwhile.
func TestTheEndOfAYesCannotBeWritten(t *testing.T) {
	file := []byte("the program")
	o, other := offer("0.4.0", file), offer("0.4.0", []byte("another one"))
	y := newYard(t, file)
	y.looks(&o)
	y.agrees(o, o.Size)
	y.comes(o)
	y.said = nil
	free, err := conf.LockOwnAgent(t.Context(), y.update) // somebody has the file, and does not give it back
	if err != nil {
		t.Fatal(err)
	}
	held := func(what string, n Status) {
		t.Helper()
		if n.Loads == nil || !n.Loads.Held || !strings.Contains(n.Loads.Why, "the door has another file now") || n.Offer.Agreed {
			t.Errorf("%s: %+v, %+v", what, n.Loads, n.Offer)
		}
	}
	held("the first look", y.looks(&other))
	began := time.Now()
	for range 20 {
		held("a look after that", y.looks(&other))
		held("the file of before is there again", y.looks(&o))
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("each look waits for the file: %s", took)
	}
	if len(y.said) != 2 || !strings.Contains(y.said[0], "does not come from the door") || !strings.Contains(y.said[1], "cannot write how the update has ended") {
		t.Errorf("said %q", y.said)
	}
	free()
	y.fetch.again = time.Now()
	if n := y.looks(&o); n.Loads != nil || n.Offer.Agreed || len(y.said) != 2 {
		t.Errorf("it can be written: %+v, said %q", n, y.said)
	}
	y.ended("the door has another file now")
	if len(y.asked) != 1 {
		t.Errorf("the door was asked %d times", len(y.asked))
	}
}

// The way of an offer from the answer of a controller to the door of this agent. Whatever else that controller writes into it, nobody but the door
// in agent.toml is asked, and only for the program of this system.
func TestAnOfferSaysNothingButWhichFile(t *testing.T) {
	version := Version
	Version = "0.3.1"
	defer func() { Version = version }()
	others := make(chan string, 10)
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { others <- r.URL.Path }))
	defer other.Close()
	file := []byte("the program")
	y := newYard(t, file)
	o := offer("0.4.0", file)
	answer := fmt.Sprintf(`{"code":0,"offer":{"version":"0.4.0","size":%d,"sha256":%q,"address":%q,"url":%q,"path":"/other","args":["uninstall"],"command":"calc"}}`,
		o.Size, o.Sum, other.Listener.Addr(), other.URL)
	k := link.Start(t.Context(), func(context.Context) (io.ReadWriteCloser, error) {
		here, there := net.Pipe()
		go func() {
			defer there.Close()
			r := bufio.NewReader(there)
			for {
				text, err := r.ReadBytes('\n')
				var l wire.Line
				if err != nil || json.Unmarshal(text, &l) != nil {
					return
				}
				switch l.Kind {
				case wire.KindHello:
					wire.Write(there, wire.KindWelcome, 0, wire.Welcome{Proto: wire.Proto, Version: "0.4.0", Beat: 5000, Answer: 20000, Round: 5000})
				case wire.KindReport:
					fmt.Fprintf(there, `{"t":"answer","n":%d,"b":%s}`+"\n", l.N, answer)
				}
			}
		}()
		return here, nil
	}, wire.Hello{Proto: wire.Proto, Version: Version, Machine: "win-2"})
	defer k.Close()
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	a, err := k.Ask(ctx, wire.KindReport, wire.Report{})
	if err != nil {
		t.Fatal(err)
	}
	look := func() (n Status) {
		l := &line{link: k, shown: agent.Shown{Report: &wire.Report{}, Used: time.Now(), Offer: a.Offer}}
		l.into(&n)
		y.load(t.Context(), &n)
		return n
	}
	n := look()
	if runtime.GOARCH != "amd64" { // the door has nothing for it
		if n.Offer != nil {
			t.Errorf("%+v", n.Offer)
		}
		return
	}
	if n.State != Up || n.Offer == nil || n.Offer.Offer != o {
		t.Fatalf("the status says %+v of %+v", n.Offer, a.Offer)
	}
	y.agrees(n.Offer.Offer, n.Offer.Size)
	for end := time.Now().Add(10 * time.Second); look().Loads != nil && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if text, err := os.ReadFile(y.to); string(text) != string(file) {
		t.Errorf("%q, %v", text, err)
	}
	if path := <-y.asked; path != map[string]string{"windows": "/w", "linux": "/l"}[runtime.GOOS] || len(y.asked) != 0 || len(others) != 0 {
		t.Errorf("the door was asked for %s and %d times more, and the other one %d times", path, len(y.asked), len(others))
	}
}

// renewed is an agent that also puts the program in its place, or would: what does that only writes down that it was asked.
func renewed(t *testing.T, file []byte) (*yard, *watched) {
	y, w := newYard(t, file), watches(t)
	w.path = y.update
	w.again()
	return y, w
}

// The two halves together: the program at the door takes its place only when its file is here, and only while the controller offers it. One that is
// taken back at the last moment does not.
func TestOnlyWhatIsStillOfferedTakesItsPlace(t *testing.T) {
	file := []byte("the program")
	o := offer("0.4.0", file)
	var y *yard
	var w *watched
	looks := func(o *wire.Offer, step, why string) { // one look of the agent, as tell does it
		t.Helper()
		n := y.looks(o)
		w.now.status = &n
		w.looks(step, why)
	}
	begins := func() { // the moment before the change
		t.Helper()
		y, w = renewed(t, file)
		looks(&o, "", "")
		y.agrees(o, o.Size)
		looks(&o, Waits, "its file has not come from the door yet")
		y.comes(o)
		looks(&o, Closes, "")
		if text := w.r.trouble(); !strings.Contains(text, "dmc-agent 0.4.0 in its place") { // dmc agent update sees by these words that it has begun
			t.Errorf("the controller hears %q", text)
		}
		w.answered()
		looks(&o, Closes, "")
		w.answered()
	}
	program := Offer{Offer: o}.Program()
	begun := func(want int) {
		t.Helper()
		time.Sleep(20 * time.Millisecond)
		w.mu.Lock()
		defer w.mu.Unlock()
		if len(w.began) != want || want > 0 && w.began[0] != program {
			t.Fatalf("it has begun %v, want %d", w.began, want)
		}
	}

	begins()
	looks(&o, Changes, "")
	begun(1)
	looks(&o, Changes, "")
	if b, err := os.ReadFile(y.to); err != nil || string(b) != string(file) {
		t.Errorf("the file that is needed now: %q, %v", b, err)
	}

	begins()
	for range 3 {
		looks(nil, Waits, "the controller does not offer it just now")
		w.answered()
	}
	begun(0)
	looks(&o, Closes, "") // it is offered again, and all begins anew
	looks(nil, Waits, "the controller does not offer it just now")
	y.fetch.unsaid = y.fetch.unsaid.Add(-mostUnsaid)
	looks(nil, "", "")
	y.ended("the controller does not offer it any more")
	if l := w.status.Updated; l == nil || l.Done || l.Why != "the controller does not offer it any more" {
		t.Errorf("the status says %+v", l)
	}
	begun(0)

	begins()
	other := offer("0.4.0", []byte("another one"))
	looks(&other, "", "")
	y.ended("the door has another file now")
	begun(0)
}

// Somebody connects at the last moment: the yes that has begun waits again, and its file is still here.
func TestAYesThatComesBackHasItsFile(t *testing.T) {
	file := []byte("the program")
	o := offer("0.4.0", file)
	y := newYard(t, file)
	begun := func(at time.Time) {
		t.Helper()
		if _, err := conf.ChangeUpdate(t.Context(), y.update, func(u *conf.Update) bool { u.Agreed.Begun = at; return true }); err != nil {
			t.Fatal(err)
		}
	}
	y.looks(&o)
	y.agrees(o, o.Size)
	y.comes(o)
	for range 2 {
		begun(time.Now())
		for range 2 {
			if n := y.looks(&o); n.Loads != nil {
				t.Errorf("it has begun: %+v", n.Loads)
			}
		}
		begun(time.Time{})
		if n := y.looks(&o); n.Loads != nil || !n.Offer.Agreed {
			t.Errorf("it waits again: %+v, %+v", n.Loads, n.Offer)
		}
	}
	if len(y.asked) != 1 {
		t.Errorf("the door was asked %d times", len(y.asked))
	}

	begun(time.Now())
	y.looks(&o)
	y.cancels() // by the program of before, when it could not do its work
	y.looks(&o)
	if got := y.files(); got != "" {
		t.Errorf("nobody waits for it any more, and there is %q", got)
	}
}

// cancels ends the yes as dmc-agent update cancel does, but for the file.
func (y *yard) cancels() {
	y.Helper()
	if _, err := conf.ChangeUpdate(y.Context(), y.update, func(u *conf.Update) bool { u.End(time.Now(), "stopped", false); return true }); err != nil {
		y.Fatal(err)
	}
}

// files are those of a program from the door, whole or not.
func (y *yard) files() string {
	list, _ := filepath.Glob(y.to + "*")
	for i := range list {
		list[i] = filepath.Base(list[i])
	}
	return strings.Join(list, " ")
}

// A cancel takes the file away that is there at that moment. One that comes between the cancel and the next look of the agent goes too, but not what
// somebody has brought meanwhile.
func TestACancelWhileTheFileComes(t *testing.T) {
	file := []byte("the program")
	o := offer("0.4.0", file)
	for name, c := range map[string]struct {
		brings string // somebody, to the same place; empty: nobody
		again  bool   // he says yes to it once more before the agent looks
		wrong  bool   // nobody can read update.json now
		left   string
	}{
		"nobody wants it":                {},
		"somebody has brought a file":    {brings: "The program", left: "dmc-agent.new"},
		"somebody says yes once more":    {again: true, left: "dmc-agent.new"},
		"it is not known who has agreed": {wrong: true, left: "dmc-agent.new"},
	} {
		t.Run(name, func(t *testing.T) {
			y := newYard(t, file)
			y.looks(&o)
			y.agrees(o, o.Size)
			y.comes(o)
			switch y.cancels(); {
			case c.brings != "":
				os.WriteFile(y.to, []byte(c.brings), 0o600)
			case c.wrong:
				os.WriteFile(y.update, []byte("{"), 0o600)
			case c.again:
				os.Remove(y.to) // the cancel was after the file
				y.agrees(o, o.Size)
				if n := y.looks(&o); n.Loads == nil || n.Loads.Why != "" {
					t.Errorf("the new yes does not begin anew: %+v", n.Loads)
				}
				y.comes(o)
			}
			y.looks(&o)
			if got := y.files(); got != c.left {
				t.Errorf("there is %q, want %q", got, c.left)
			}
			if is, _ := os.ReadFile(y.to); c.brings != "" && string(is) != c.brings {
				t.Errorf("the file is %q", is)
			}
		})
	}
}

// Nobody has seen yet that the file is whole, and it is not wanted any more.
func TestALoadThatEndsWhenNobodyWantsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := offer("0.4.0", []byte("the program"))
		for name, end := range map[string]func(*Bringer){"the yes was taken back": (*Bringer).drop, "it does not count any more": (*Bringer).End} {
			l := newLoads(t)
			l.says = func(_ context.Context, to io.Writer) error { _, err := io.WriteString(to, "the program"); return err }
			l.Try = func(context.Context, string) error { // the file has its name now
				time.Sleep(10 * time.Second)
				return nil
			}
			l.Bring(t.Context(), o, &o, l.to)
			time.Sleep(5 * time.Second)
			if got := l.files(t); got != "dmc-agent.new.exe" {
				t.Fatalf("there is %q", got)
			}
			if end(l.Bringer); l.files(t) != "" {
				t.Errorf("%s, and there is %q", name, l.files(t))
			}
		}
	})
}

// In each look the agent first sees how far the file is, and then whether it can take its place.
func TestTheOrderOfALook(t *testing.T) {
	y, w := renewed(t, []byte("the program"))
	s := y.server
	s.o.Files.Status, s.o.Home, s.poke = filepath.Join(t.TempDir(), "status.json"), t.TempDir(), make(chan struct{}, 1)
	s.renewal = renewal{Updater: w.newer, path: y.update, say: s.o.Say, most: time.Minute, poke: func() {}}
	t.Cleanup(s.end)
	s.tell(t.Context())
	o := offer("0.4.0", []byte("the program"))
	y.agrees(o, o.Size)
	if s.tell(t.Context()); s.last.Loads == nil || s.last.Update == nil || s.last.Update.Why != "its file has not come from the door yet" {
		t.Errorf("%+v, %+v", s.last.Loads, s.last.Update)
	}
}
