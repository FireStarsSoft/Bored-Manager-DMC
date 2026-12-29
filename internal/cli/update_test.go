package cli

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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/site"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// distance is a computer far away with a dmc-agent, the ssh to it, and the controller that sees it. It takes only the words that the real one
// would understand, and puts a new program in its place as that does.
type distance struct {
	*testing.T
	home string

	mu       sync.Mutex // guards all below
	name     string     // as the agent there says
	kind     string
	arch     string
	version  string // of the agent at work; empty: none works
	alias    string // of its runner; empty: it has no runner
	free     string // what it says about its room
	fresh    string // the new program, as it was copied
	yes      *farUpdate
	ended    *farEnd
	lacks    []string
	drives   bool // dmc-agent runs there, and not dmc agent
	jobs     []view.Job
	carried  int
	stage    int             // of the change: 0 not begun, then one more with each look, see pass
	breaks   string          // the new version does not connect: why it says so then
	tried    int             // or it does, for so many looks, and the controller uses no report of it
	lag      int             // so many looks after its return the one before has not yet written that down
	stale    int             // so many looks the new version is connected before the controller has used a report of it
	old      int             // of these are left
	read     time.Time       // the last reading that the controller has used
	closed   *view.Block     // after the change
	says     []string        // the commands that came, in short words
	cut      map[string]bool // ssh is cut before such a command arrives
	late     map[string]bool // or after it was done, so its answer is lost
	fails    map[string]error
	on       func(d *distance, what string) // before each command. With mu
	onLook   func(d *distance)              // before the controller answers. With mu
	version0 string                         // of the controller
	door     string                         // the hash of the file that the controller gives away
}

const (
	oldProgram = "dmc-agent 0.4.0"
	newProgram = "dmc-agent 0.4.1"
)

func sum(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

func newDistance(t *testing.T, kind string) *distance {
	d := &distance{T: t, stale: 3, read: time.Now(), home: t.TempDir(), name: "win-2", kind: kind, arch: "amd64", version: "0.4.0", alias: "win-2", drives: true, version0: "0.4.1",
		free: "300000000000\r\n", cut: map[string]bool{}, late: map[string]bool{}, fails: map[string]error{}}
	if kind == view.KindLinux {
		d.free = "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 100000000 1 90000000 1% /home\n"
	}
	d.release("dmc-agent-windows-amd64.exe", newProgram+" windows/amd64")
	d.release("dmc-agent-linux-amd64", newProgram+" linux/amd64")
	d.release("dmc-agent-linux-arm64", newProgram+" linux/arm64")
	d.door = sum(d.program())

	t.Setenv("USERPROFILE", d.home)
	t.Setenv("HOME", d.home)
	oldReach, oldTimes, looks, most, oldSite := reach, updateTimes, lookPause, openMost, openSite
	reach = hands{d.hear, d.copied}
	lookPause, openMost = time.Millisecond, 100*time.Millisecond
	updateTimes.quiet, updateTimes.again, updateTimes.away = 20*time.Millisecond, 50*time.Millisecond, 100*time.Millisecond
	updateTimes.back, updateTimes.stale = time.Hour, time.Hour
	updateTimes.server, updateTimes.settle = 20*time.Millisecond, time.Millisecond
	openSite = d.half
	t.Cleanup(func() {
		reach, updateTimes, lookPause, openMost, openSite = oldReach, oldTimes, looks, most, oldSite
	})
	with(t, d.controller)
	return d
}

// program is the file for this computer.
func (d *distance) program() string { return newProgram + " " + d.kind + "/" + d.arch }

// release puts a file and its hash beside the others.
func (d *distance) release(name, text string) {
	dir := filepath.Join(d.home, ".config", "dmc", "agents")
	list, _ := os.ReadFile(filepath.Join(dir, sumsFile))
	list = append(list, sum(text)+"  "+name+"\n"...)
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600), os.WriteFile(filepath.Join(dir, sumsFile), list, 0o600)); err != nil {
		d.Fatal(err)
	}
}

func (d *distance) set(change func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	change()
}

// hear is the shell over there.
func (d *distance) hear(ctx context.Context, alias, command string) (string, error) {
	if ctx.Err() != nil {
		return "", &unwell{-1, "", ctx.Err()}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if alias != "win-2" {
		d.Errorf("ssh to %q", alias)
	}
	w := words{d.kind == view.KindWindows}
	of := map[string]string{w.version(): "version", w.status(): "status", w.room(): "room", w.try(): "try", w.drop(): "drop", w.withdraw(): "withdraw"}
	what := of[command]
	version, hash, _ := strings.Cut(strings.TrimPrefix(command, w.agent()+" update "), " ")
	if what == "" && command == w.agree(version, hash) {
		what = "agree"
	}
	if rest, ok := strings.CutPrefix(command, w.agent()+" update --look "); ok {
		version, hash, _ = strings.Cut(rest, " ")
		what = "look"
	}
	if what == "" {
		d.Errorf("a shell gets %q", command)
	}
	if d.on != nil {
		d.on(d, what)
	}
	lost := &unwell{255, "Connection closed by 192.0.2.7 port 22", errors.New("exit status 255")}
	if d.cut[what] || d.away() {
		d.says = append(d.says, what+"?")
		return "", lost
	}
	d.says = append(d.says, what)
	out, err := d.does(what, version, hash)
	if d.late[what] {
		return "", lost
	}
	return out, err
}

func (d *distance) does(what, version, hash string) (string, error) {
	if err := d.fails[what]; err != nil {
		return "", err
	}
	no := func(code int, text string) error {
		return &unwell{code, "dmc-agent: " + text, errors.New("exit status")}
	}
	line := func(version string) string {
		return fmt.Sprintf("Welcome\n%s, protocol 1, %s/%s\r\n", version, d.kind, d.arch)
	}
	switch what {
	case "version":
		return line("dmc-agent " + d.version), nil
	case "status":
		s := farStatus{Status: host.Status{Format: host.StatusFormat, Version: d.version, Machine: d.name, State: host.Up, Carried: d.carried}, Update: d.yes, Updated: d.ended, Lacks: d.lacks}
		b, _ := json.Marshal(s)
		return string(b) + "\n", nil
	case "room":
		return d.free, nil
	case "try":
		if version, _, ok := strings.Cut(d.fresh, " "+d.kind+"/"+d.arch); ok {
			return line(version), nil
		}
		return "", no(1, "cannot execute: another format")
	case "drop":
		d.fresh = ""
	case "look", "agree":
		if d.fresh == "" || sum(d.fresh) != hash || "dmc-agent "+version != strings.Split(d.fresh, " "+d.kind)[0] {
			return "", no(2, "that is another file")
		}
		if what == "look" {
			remark := ""
			if d.version0 != version {
				remark = "dmc-agent " + version + " is newer than the controller, which is " + d.version0 + ".\r\n"
			}
			return remark + "dmc-agent " + version + " runs here and can take the place of " + d.version + ".\r\n", nil
		}
		d.yes = &farUpdate{Version: version, Step: "waits", Until: time.Now().Add(24 * time.Hour)}
	case "withdraw":
		if d.yes != nil && d.yes.Step == farChanges {
			return "", no(1, "It is too late for that.")
		}
		d.yes, d.stage, d.fresh = nil, 0, ""
	}
	return "", nil
}

func (d *distance) copied(ctx context.Context, alias, file, to string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.on != nil {
		d.on(d, "copy")
	}
	if want := (words{d.kind == view.KindWindows}).freshPath(); alias != "win-2" || to != want {
		d.Errorf("scp to %s:%s, want %s", alias, to, want)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		d.Error(err)
	}
	d.says = append(d.says, "copy")
	d.fresh = string(b)
	if d.cut["copy"] || ctx.Err() != nil {
		d.fresh = d.fresh[:5]
		return &unwell{255, "lost connection", errors.New("exit status 255")}
	}
	return nil
}

// controller shows the machine. Each question lets some time pass.
func (d *distance) controller(_ string, body []byte) (wire.Answer, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.onLook != nil {
		d.onLook(d)
	}
	var q wire.Read
	json.Unmarshal(body, &q)
	if q.What == "queue" && d.yes != nil && (d.yes.Step == "waits" && len(d.jobs) == 0 && d.carried == 0 || d.stage > 0) {
		d.pass()
	}
	now := time.Now()
	a := &view.Answer{Format: view.Version, Made: now, Controller: view.Controller{Version: d.version0, Machine: "lab-1"}, Running: d.jobs}
	trouble := "" // in its place an agent sends no reading
	switch {
	case d.away() || d.version == "":
	case d.stage == 1 || d.trial() && d.stage == 4:
		trouble = ends
	case d.old > 0:
		d.old--
		trouble = ends
	case d.trial(): // the controller has forgotten that
	case d.closed != nil && d.closed.Kind == "trouble":
	default:
		d.read = now
	}
	m := view.Machine{Name: "win-2", ID: "m5", Kind: d.kind, Agent: d.version, Read: d.read, Open: true}
	if d.drives {
		m.Drives = []view.Drive{{Name: "fast"}}
	}
	if d.trial() {
		m.Agent = "0.4.1"
	}
	if trouble != "" {
		m.Open, m.Closed = false, &view.Block{Kind: "trouble", Why: trouble}
	} else if d.trial() {
		m.Open, m.Closed = false, &view.Block{Kind: "silent", Why: "no contact with win-2"}
	} else if d.away() || d.version == "" {
		m.Agent, m.Lost, m.Open, m.Closed = "", true, false, &view.Block{Kind: "silent", Why: "nothing comes from it"}
	} else if d.closed != nil {
		m.Open, m.Closed = false, d.closed
	}
	a.Machines = []view.Machine{{Name: "lab-1", Kind: view.KindLinux, Agent: d.version0, Read: now, Open: true}, m,
		{Name: "win-2/wsl", ID: "m6", Parent: "win-2", Kind: view.KindWSL, Open: true, Read: now},
		{Name: "linux-1", Kind: view.KindLinux, Agent: "0.3.1", Read: now, Open: true}, {Name: "win-3", Kind: view.KindWindows, Lost: true}}
	a.Runners = []view.Runner{{Name: "linux-1", Machine: "linux-1", SSH: "linux-1"}, {Name: "in-wsl", Machine: "win-2/wsl", SSH: "wsl-of-win-2"}}
	if d.alias != "" {
		a.Runners = append(a.Runners, view.Runner{Name: "win-2", Machine: "win-2", SSH: d.alias})
	} else {
		a.Runners = a.Runners[:1]
	}
	return pack(a), nil
}

// ends is what the controller shows of an agent that wants no job because a new one takes its place.
const ends = "win-2: it puts dmc-agent 0.4.1 in its place"

// away tells whether no agent works there.
func (d *distance) away() bool { return d.stage == 2 || d.stage == 3 }

// trial tells whether the new version is connected and does not stay.
func (d *distance) trial() bool { return d.stage > 3 && d.stage < 4+d.tried }

// pass is what the agent over there does when nothing runs: it says that it goes, and goes, and the new one comes, or the one before.
func (d *distance) pass() {
	d.stage++
	switch {
	case d.stage == 1:
		d.yes.Step = "closes"
	case d.stage < 4 || d.breaks != "" && d.stage < 4+d.tried+d.lag:
		d.yes.Step = farChanges
	case d.breaks != "":
		d.ended = &farEnd{Version: d.yes.Version, Why: d.breaks}
		d.yes, d.stage, d.fresh = nil, 0, ""
	default:
		d.version, d.yes, d.stage, d.fresh, d.old = d.yes.Version, nil, 0, "", d.stale
	}
}

// half is dmc agent there on the controller. Only the question for the file is asked here.
func (d *distance) half(context.Context, conf.Link) (io.ReadWriteCloser, error) {
	ours, theirs := net.Pipe()
	go func() {
		defer theirs.Close()
		var q site.Ask
		line, _ := bufio.NewReader(theirs).ReadBytes('\n')
		if json.Unmarshal(line, &q); q.Want != site.File || q.Kind != d.kind {
			d.Errorf("the controller is asked %s", line)
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		json.NewEncoder(theirs).Encode(site.Answer{There: site.Format, OK: true, Address: "192.0.2.10:7443", Hash: d.door})
	}()
	return ours, nil
}

// update types dmc agent update with these answers.
func (d *distance) update(names []string, answers string) (out, errs string, code int) {
	d.Helper()
	return d.updateWith(context.Background(), names, strings.NewReader(answers))
}

func (d *distance) updateWith(ctx context.Context, names []string, in io.Reader) (out, errs string, code int) {
	d.Helper()
	ctx, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	var o, e bytes.Buffer
	d.set(func() { d.says = nil })
	code = updateAll(ctx, streams{in, &o, &e}, "", names)
	return o.String(), e.String(), code
}

// did says which commands came, without the questions how the agent is after the first yes.
func (d *distance) did() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(slices.Compact(slices.Clone(d.says)), " ")
}

var win2 = []string{"win-2"}

func TestUpdatingAnAgent(t *testing.T) {
	for _, kind := range []string{view.KindWindows, view.KindLinux} {
		t.Run(kind, func(t *testing.T) {
			d := newDistance(t, kind)
			copied := ""
			d.on = func(d *distance, what string) {
				if what == "agree" {
					copied = d.fresh
				}
			}
			out, errs, code := d.update(win2, "y\n")
			if code != codeOK || out != "" || d.version != "0.4.1" || copied != d.program() {
				t.Fatalf("exit code %d, it has %s, %q was copied\n%s%s", code, d.version, copied, out, errs)
			}
			see(t, errs, "  ..   Copying dmc-agent-"+kind+"-amd64", "  ok   dmc-agent 0.4.1 is on win-2, and starts there\n",
				"win-2 has 0.4.0. Put 0.4.1 in its place when no job runs there? [y/N]", "Ctrl+C takes the yes back",
				"  ..   win-2 is away: its agent ends, and the new one has 3 minutes", "  ok   0.4.1 is in place, and connected\n", "win-2 is open for jobs.")
			unseen(t, errs, "not yet as", "newer than")
			if got := d.did(); got != "version status room copy try look agree status" {
				t.Errorf("it did: %s", got)
			}
		})
	}
}

// The file is the one for the processor over there.
func TestUpdatingAnotherProcessor(t *testing.T) {
	d := newDistance(t, view.KindLinux)
	d.arch = "arm64"
	if _, errs, code := d.update([]string{"m5"}, "y\n"); code != codeOK || d.version != "0.4.1" {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

func TestNoUpdate(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	for answers, want := range map[string]int{"n\n": codeWrite, "\n": codeWrite, "": codeWrong} {
		_, errs, code := d.update(win2, answers)
		if code != want || d.version != "0.4.0" || d.fresh != "" || d.yes != nil || d.did() != "version status room copy try look status drop" {
			t.Errorf("%q: exit code %d, it did %s, and %q is left\n%s", answers, code, d.did(), d.fresh, errs)
		}
		if want == codeWrite {
			see(t, errs, "Nothing was changed.")
		}
	}
}

// slow is a person who does not answer.
type slow struct{ stop chan struct{} }

func (s slow) Read([]byte) (int, error) { <-s.stop; return 0, io.EOF }

func TestCtrlCDuringAnUpdate(t *testing.T) {
	for _, c := range []struct {
		at    string // what happens when it is pressed
		cut   bool   // ssh does not get there any more
		did   string
		says  string
		fresh bool // the new program stays
	}{
		{at: "status", did: "version status", says: "Stopped. Nothing was changed on win-2."},
		{at: "copy", did: "version status room copy status drop", says: "Stopped. Nothing was changed on win-2."},
		{at: "question", did: "version status room copy try look status drop", says: "Stopped. Nothing was changed on win-2."},
		{at: "agree", did: "version status room copy try look agree withdraw", says: "Taking the yes back.\nStopped. win-2 keeps 0.4.0."},
		{at: "waits", did: "version status room copy try look agree withdraw", says: "Taking the yes back.\nStopped. win-2 keeps 0.4.0."},
		{at: "waits", cut: true, did: "version status room copy try look agree withdraw?", says: "win-2 cannot be told: Connection closed", fresh: true},
	} {
		t.Run(fmt.Sprint(c.at, c.cut), func(t *testing.T) {
			d := newDistance(t, view.KindWindows)
			updateTimes.quiet, updateTimes.again = time.Hour, time.Hour
			d.jobs = []view.Job{{ID: "j61", Project: "shop", Machine: "win-2"}}
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			d.on = func(_ *distance, what string) {
				if what == c.at {
					stop()
				}
			}
			d.onLook = func(d *distance) {
				if c.at == "waits" && d.yes != nil {
					d.cut["withdraw"] = c.cut
					stop()
				}
			}
			var in io.Reader = strings.NewReader("y\n")
			if c.at == "question" {
				never := make(chan struct{})
				defer close(never)
				in = slow{never}
				d.on = func(_ *distance, what string) {
					if what == "try" {
						time.AfterFunc(20*time.Millisecond, stop)
					}
				}
			}
			_, errs, code := d.updateWith(ctx, win2, in)
			if code != codeStopped || d.did() != c.did || (d.fresh != "") != c.fresh || (d.yes != nil) != c.fresh || d.version != "0.4.0" {
				t.Errorf("exit code %d, it did %s, %q is left, yes %v\n%s", code, d.did(), d.fresh, d.yes, errs)
			}
			see(t, errs, c.says)
			if c.cut {
				see(t, errs, "The yes counts until ", "until then the agent puts 0.4.1 in its place when no job runs there. To take it back, on win-2: "+words{true}.agent()+" update cancel")
			}
		})
	}
}

// Too late: the agent there says so, and nothing is deleted that it works with.
func TestCtrlCWhenItIsTooLate(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	d.fails["withdraw"] = &unwell{75, "dmc-agent: 0.4.1 is being put in its place", errors.New("exit status 75")}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	d.jobs = []view.Job{{ID: "j61", Project: "shop", Machine: "win-2"}}
	d.onLook = func(d *distance) {
		if d.yes != nil {
			stop()
		}
	}
	_, errs, code := d.updateWith(ctx, win2, strings.NewReader("y\n"))
	see(t, errs, "Stopped, but the yes could not be taken back: 0.4.1 is being put in its place. dmc machines shows what win-2 has.")
	if code != codeStopped || strings.Contains(d.did(), "drop") {
		t.Errorf("exit code %d, it did %s", code, d.did())
	}
}

// While no agent runs there, a machine that is reached through it cannot be told anything. The change goes on.
func TestCtrlCWhileItChanges(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	updateTimes.quiet = time.Hour
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	d.onLook = func(d *distance) {
		if d.stage == 3 {
			d.stage = 2 // it stays away
			stop()
		}
	}
	_, errs, code := d.updateWith(ctx, win2, strings.NewReader("y\n"))
	see(t, errs, "Stopped, but win-2 changes to 0.4.1 just now, and that cannot be taken back from here", "dmc machines shows")
	unseen(t, errs, "The yes counts", "when no job runs there. To")
	if code != codeStopped {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

func TestSSHIsCutDuringTheYes(t *testing.T) {
	t.Run("it had arrived", func(t *testing.T) {
		d := newDistance(t, view.KindWindows)
		d.late["agree"] = true
		if _, errs, code := d.update(win2, "y\n"); code != codeOK || d.version != "0.4.1" {
			t.Errorf("exit code %d\n%s", code, errs)
		}
	})
	t.Run("it had not, and is said again", func(t *testing.T) {
		d := newDistance(t, view.KindWindows)
		d.cut["agree"] = true
		d.on = func(d *distance, what string) {
			if what == "status" && slices.Contains(d.says, "agree?") {
				delete(d.cut, "agree")
			}
		}
		if _, errs, code := d.update(win2, "y\n"); code != codeOK || d.version != "0.4.1" || !strings.Contains(d.did(), "agree? agree") && !strings.Contains(d.did(), "agree? status agree") {
			t.Errorf("exit code %d, it did %s\n%s", code, d.did(), errs)
		}
	})
	t.Run("it had not", func(t *testing.T) {
		d := newDistance(t, view.KindWindows)
		d.cut["agree"] = true
		_, errs, code := d.update(win2, "y\n")
		see(t, errs, "ssh win-2 was cut before the agent there had heard the yes: Connection closed", "It goes on as before")
		if code != codeAway || d.fresh != "" || d.version != "0.4.0" {
			t.Errorf("exit code %d, it did %s\n%s", code, d.did(), errs)
		}
	})
	t.Run("nobody knows", func(t *testing.T) {
		d := newDistance(t, view.KindWindows)
		d.late["agree"] = true
		d.on = func(d *distance, what string) {
			if what == "agree" {
				d.cut["status"], d.cut["drop"] = true, true
			}
		}
		_, errs, code := d.update(win2, "y\n")
		see(t, errs, "nobody knows whether the agent on win-2 has heard the yes", "If it has, that counts until ", "update cancel. Type the same command again: it finds out, and goes on from there")
		if code != codeAway || d.fresh == "" || strings.Contains(d.did(), "drop") {
			t.Errorf("exit code %d, it did %s", code, d.did())
		}
		// The same command again.
		clear(d.cut)
		clear(d.late)
		d.on = nil
		_, errs, code = d.update(win2, "")
		see(t, errs, "win-2 waits with 0.4.1 already", "0.4.1 is in place")
		if code != codeOK || d.version != "0.4.1" || strings.Contains(d.did(), "copy") || strings.Contains(d.did(), "agree") {
			t.Errorf("exit code %d, it did %s\n%s", code, d.did(), errs)
		}
	})
}

func TestAnotherUpdateWaitsThere(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	d.yes, d.fresh = &farUpdate{Version: "0.4.2", Step: "waits", Until: time.Now().Add(time.Hour)}, "dmc-agent 0.4.2 windows/amd64"
	_, errs, code := d.update(win2, "y\n")
	see(t, errs, "another update waits on win-2 already, to 0.4.2, until ", "that is another file", "Nothing was copied")
	if code != codeAway || d.did() != "version status look" || d.yes == nil || d.fresh == "" {
		t.Errorf("exit code %d, it did %s", code, d.did())
	}
}

// A yes that is there already is neither made longer nor taken back: somebody else may have said it.
func TestTheYesOfSomebodyElse(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	until := time.Now().Add(time.Hour)
	d.yes, d.fresh = &farUpdate{Version: "0.4.1", Step: "waits", Until: until}, d.program()
	d.jobs = []view.Job{{ID: "j61", Project: "shop", Machine: "win-2"}}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	looks := 0
	d.onLook = func(*distance) {
		if looks++; looks == 5 {
			stop()
		}
	}
	_, errs, code := d.updateWith(ctx, win2, strings.NewReader(""))
	see(t, errs, "win-2 waits with 0.4.1 already, "+till(until), "Ctrl+C only ends this command", "Stopped. The yes counts "+till(until), "update cancel")
	if code != codeStopped || d.did() != "version status look" || d.yes == nil || !d.yes.Until.Equal(until) || d.fresh == "" {
		t.Errorf("exit code %d, it did %s, the yes is %+v\n%s", code, d.did(), d.yes, errs)
	}
}

// Two of these commands at the same time: the one that is answered with no leaves the file for the other one.
func TestAnotherYesComesMeanwhile(t *testing.T) {
	for answers, want := range map[string]int{"n\n": codeWrite, "": codeWrong} {
		d := newDistance(t, view.KindWindows)
		d.on = func(d *distance, what string) {
			if what == "look" {
				d.yes = &farUpdate{Version: "0.4.1", Step: "waits", Until: time.Now().Add(time.Hour)}
			}
		}
		_, errs, code := d.update(win2, answers)
		see(t, errs, "somebody else has said yes to 0.4.1 on win-2 meanwhile")
		if code != want || d.fresh == "" || d.yes == nil || strings.Contains(d.did(), "drop") {
			t.Errorf("%q: exit code %d, it did %s\n%s", answers, code, d.did(), errs)
		}
	}
}

// Whatever the alias leads to: nothing is copied before the agent there has said the right name.
func TestTheAliasLeadsToAnotherComputer(t *testing.T) {
	for _, name := range []string{"linux-1", "", "win-2\x1b[2J"} {
		d := newDistance(t, view.KindWindows)
		d.name = name
		_, errs, code := d.update(win2, "y\n")
		see(t, errs, "ssh win-2 leads to another computer than win-2", "Nothing was copied")
		unseen(t, errs, "\x1b")
		if code != codeAway || d.did() != "version status" {
			t.Errorf("%q: exit code %d, it did %s", name, code, d.did())
		}
	}
}

func TestSSHDoesNotGetThere(t *testing.T) {
	for said, want := range map[string]string{
		"Host key verification failed.":              "Type ssh win-2 once, and say yes only when the fingerprint is the one on the screen of win-2.",
		"anna@win-2: Permission denied (publickey).": "dmc agent add win-2 tests the way for jobs",
		otherKey: "the ssh server that answers for win-2 has another key",
		"ssh: connect to host win-2 port 22: Connection refused": "Connection refused.",
	} {
		d := newDistance(t, view.KindWindows)
		d.fails["version"] = &unwell{255, said, errors.New("exit status 255")}
		_, errs, code := d.update(win2, "y\n")
		see(t, errs, want, "Nothing was changed on win-2")
		if code != codeAway || d.did() != "version" {
			t.Errorf("%s: exit code %d, it did %s\n%s", said, code, d.did(), errs)
		}
	}
}

func TestWhatCannotBeUpdatedFromHere(t *testing.T) {
	for _, c := range []struct {
		name  string
		is    func(d *distance)
		code  int
		says  string
		tried string
	}{
		{"win-9", nil, codeNever, `there is no machine "win-9"`, ""},
		{"win-2/wsl", nil, codeNever, "win-2/wsl is inside win-2 and has no agent of its own: dmc agent update win-2", ""},
		{"m6", nil, codeNever, "win-2/wsl is inside win-2", ""},
		{"lab-1", nil, codeNever, "the controller runs on lab-1", ""},
		{"linux-1", nil, codeNever, "linux-1 runs dmc agent and not dmc-agent", ""},
		{"win-2", func(d *distance) { d.version = "0.3.1" }, codeNever, "win-2 has dmc-agent 0.3.1, and that cannot do this yet. Bring it a newer one once by hand: dmc agent line windows", "version"},
		{"win-2", func(d *distance) {
			d.fails["version"] = &unwell{1, "The system cannot find the path specified.", errors.New("exit status 1")}
		}, codeNever, "win-2 has no dmc-agent where it should be", "version"},
		{"win-2", func(d *distance) {
			d.fails["status"] = &unwell{69, "dmc-agent: the agent does not run", errors.New("exit status 69")}
		}, codeAway, "the agent on win-2 has to run for this", "version status"},
		{"win-2", func(d *distance) { d.alias = "-oProxyCommand=x" }, codeWrong, "cannot be used here", ""},
	} {
		d := newDistance(t, view.KindWindows)
		if c.is != nil {
			c.is(d)
		}
		_, errs, code := d.update([]string{c.name}, "y\n")
		if code != c.code || d.did() != c.tried || !strings.Contains(errs, c.says) {
			t.Errorf("%s: exit code %d, it did %q\n%s", c.says, code, d.did(), errs)
		}
	}
}

func TestTheNewProgramIsNotRight(t *testing.T) {
	const windows = "dmc-agent-windows-amd64.exe"
	broken := &unwell{1, "This version of the file is not compatible", errors.New("exit status 1")}
	for name, c := range map[string]struct {
		is   func(d *distance)
		code int
		says string
		did  string
	}{
		"no room":      {func(d *distance) { d.free = "100000000" }, codeAway, "only 95 MB are free on win-2 where dmc-agent is, and 200 are needed. Nothing was copied", "version status room"},
		"no answer":    {func(d *distance) { d.free = "?" }, codeWrite, "", "version status room copy try look status drop"},
		"cut":          {func(d *distance) { d.cut["copy"] = true }, codeAway, "the program could not be copied to win-2: lost connection. The agent there was not touched", "version status room copy status drop"},
		"does not run": {func(d *distance) { d.fails["try"] = broken }, codeAway, "the new program does not start on win-2: This version of the file is not compatible", "version status room copy try status drop"},
		"another":      {func(d *distance) { d.fails["try"] = nil; d.arch = "386" }, codeWrong, "dmc-agent-windows-386.exe here", "version status"},
		"the same":     {func(d *distance) { d.version = "0.4.1" }, codeOK, "win-2 has 0.4.1 already. Nothing was changed.", "version status room copy try status drop"},
		"older":        {func(d *distance) { d.version = "0.4.2" }, codeNever, "An agent never goes back to an older version from afar", "version status room copy try status drop"},
		"half of it": {func(d *distance) {
			os.WriteFile(filepath.Join(d.home, ".config", "dmc", "agents", windows), []byte("dmc"), 0o600)
		}, codeWrong, "is not the file that SHA256SUMS beside it names", "version status"},
		"not named": {func(d *distance) {
			os.WriteFile(filepath.Join(d.home, ".config", "dmc", "agents", sumsFile), []byte("x\n"), 0o600)
		}, codeWrong, "SHA256SUMS does not name " + windows, "version status"},
		"no folder": {func(d *distance) { os.RemoveAll(filepath.Join(d.home, ".config")) }, codeWrong, "Put the files of a release into that folder", ""},
		"refused before the question": {func(d *distance) {
			d.fails["look"] = &unwell{2, "Dmc-agent 0.4.1 speaks protocol 2, and the controller only 1.", errors.New("exit status 2")}
		}, codeAway, "the agent on win-2 does not take it: Dmc-agent 0.4.1 speaks protocol 2, and the controller only 1. It goes on as before", "version status room copy try look status drop"},
		"cut before the question": {func(d *distance) { d.cut["look"] = true }, codeAway, "Connection closed", "version status room copy try look? status drop"},
		"refused": {func(d *distance) {
			d.fails["agree"] = &unwell{69, "The agent does not run. Nothing was changed.", errors.New("exit status 69")}
		}, codeAway, "the agent on win-2 does not take it: The agent does not run. Nothing was changed. It goes on as before", "version status room copy try look agree status drop"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDistance(t, view.KindWindows)
			c.is(d)
			had, answer := d.version, "y\n"
			if c.code == codeWrite {
				answer = "n\n"
			}
			_, errs, code := d.update(win2, answer)
			if code != c.code || d.did() != c.did || !strings.Contains(errs, c.says) || d.fresh != "" || d.version != had {
				t.Errorf("exit code %d, it did %s\n%s", code, d.did(), errs)
			}
		})
	}
}

// What is new is said once, and the machine is not asked again and again: a session there keeps it from being idle.
func TestAnUpdateWaitsForAJob(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	updateTimes.quiet, updateTimes.again = time.Hour, time.Hour
	d.jobs = []view.Job{{ID: "j61", Project: "shop", Machine: "win-2"}, {ID: "j62", Project: "shop", Machine: "win-2/wsl"}, {ID: "j63", Project: "shop", Machine: "linux-1"}}
	looks := 0
	d.onLook = func(d *distance) {
		if d.yes != nil {
			switch looks++; looks {
			case 5:
				d.jobs = d.jobs[1:]
			case 10:
				d.jobs = nil
			}
		}
	}
	_, errs, code := d.update(win2, "y\n")
	see(t, errs, "  ..   Waits: j61 of shop, j62 of shop run there\n", "  ..   Waits: j62 of shop runs there\n", "0.4.1 is in place")
	if code != codeOK || strings.Count(errs, "Waits:") != 2 || d.did() != "version status room copy try look agree status" {
		t.Errorf("exit code %d, it did %s\n%s", code, d.did(), errs)
	}
}

// Without a job the reason is not known here, so the agent there is asked, but seldom.
func TestAnUpdateWaitsForSomethingElse(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	d.carried = 1
	asked := 0
	d.on = func(d *distance, what string) {
		if what == "status" && d.yes != nil {
			if asked++; asked == 3 {
				d.carried = 0
			}
			d.yes.Why = "an SSH session goes through this agent"
		}
	}
	_, errs, code := d.update(win2, "y\n")
	see(t, errs, "Waits: an SSH session goes through this agent", "0.4.1 is in place")
	if code != codeOK || strings.Count(errs, "Waits:") != 1 || asked != 3 {
		t.Errorf("exit code %d, asked %d times\n%s", code, asked, errs)
	}
}

func TestTheYesIsTakenBackThere(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	d.carried = 1
	d.on = func(d *distance, what string) {
		if what == "status" && d.yes != nil {
			d.yes, d.ended = nil, &farEnd{Version: "0.4.1", Why: "somebody there has said cancel."}
		}
	}
	_, errs, code := d.update(win2, "y\n")
	see(t, errs, "win-2 keeps 0.4.0: somebody there has said cancel")
	if code != codeAway || strings.Contains(d.did(), "withdraw") {
		t.Errorf("exit code %d, it did %s\n%s", code, d.did(), errs)
	}
}

// One question is not much, and without it nobody here would know for long why nothing happens.
func TestTheFirstQuestionComesSoon(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	updateTimes.again = time.Hour
	d.carried = 1
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	d.on = func(d *distance, what string) {
		if what == "status" && d.yes != nil {
			d.yes.Why = "somebody works here over SSH"
			d.carried = 0
		}
	}
	_, errs, code := d.updateWith(ctx, win2, strings.NewReader("y\n"))
	see(t, errs, "Waits: somebody works here over SSH", "0.4.1 is in place")
	if code != codeOK {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

// A computer that sleeps while the yes still waits changes nothing, and does so later. Nobody has to look at it.
func TestTheMachineIsAwayWhileTheYesWaits(t *testing.T) {
	for _, comes := range []bool{false, true} {
		d := newDistance(t, view.KindWindows)
		updateTimes.quiet, updateTimes.again = time.Hour, time.Hour
		if comes {
			updateTimes.away = time.Hour
		}
		d.jobs = []view.Job{{ID: "j61", Project: "shop", Machine: "win-2"}}
		looks := 0
		d.onLook = func(d *distance) {
			if d.yes == nil || d.version != "" && looks > 3 {
				return
			}
			if looks++; looks == 3 {
				d.version = ""
			} else if comes && looks == 20 {
				d.version, d.jobs = "0.4.0", nil
			}
		}
		_, errs, code := d.update(win2, "y\n")
		see(t, errs, "Waits: j61 of shop runs there", "win-2 is away. ")
		if comes {
			see(t, errs, "0.4.1 is in place")
			if code != codeOK {
				t.Errorf("exit code %d\n%s", code, errs)
			}
			continue
		}
		see(t, errs, "nothing has come from win-2 for ", "The yes counts until ", "update cancel")
		unseen(t, errs, "3 minutes", "has to look", "may not run")
		if code != codeAway || d.yes == nil || d.fresh == "" {
			t.Errorf("exit code %d, the yes is %v\n%s", code, d.yes, errs)
		}
	}
}

// Whatever else ends it: a yes that is left is said.
func TestAYesThatIsLeftIsSaid(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	d.jobs = []view.Job{{ID: "j61", Project: "shop", Machine: "win-2"}}
	with(t, func(name string, body []byte) (wire.Answer, error) {
		d.mu.Lock()
		agreed := d.yes != nil
		d.mu.Unlock()
		if agreed {
			return pack(&view.Answer{Format: view.Version, Made: time.Now()}), nil // somebody has taken the machine out
		}
		return d.controller(name, body)
	})
	_, errs, code := d.update(win2, "y\n")
	see(t, errs, "the controller does not know win-2 any more", "The yes counts until ")
	if code != codeAway || strings.Contains(errs, "in place, and") {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

// The first machine that goes wrong ends it: the next one could go the same way.
func TestTheOneBeforeComesBack(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	updateTimes.quiet, updateTimes.again = time.Hour, time.Hour // that it is back is reason enough to ask
	d.breaks, d.lag = "0.4.1 did not connect within 3 minutes", 5
	d.on = func(d *distance, what string) {
		d.cut["status"] = d.stage == 4 // the way for jobs comes back a moment later
	}
	_, errs, code := d.update([]string{"win-2", "linux-1", "win-3"}, "y\ny\n")
	see(t, errs, "win-2 is away", "win-2 keeps 0.4.0: 0.4.1 did not connect within 3 minutes\n", "Nothing was done with linux-1, win-3.")
	if code != codeAway || d.version != "0.4.0" {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

// The agent there has begun, and cannot. It stays connected all the time, so only a question shows that.
func TestAnUpdateThatCannotBegin(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	updateTimes.again = time.Hour
	d.carried = 1
	asked := 0
	d.on = func(d *distance, what string) {
		if what == "status" && d.yes != nil {
			if d.yes.Step, asked = farChanges, asked+1; asked == 4 {
				d.yes, d.ended = nil, &farEnd{Version: "0.4.1", Why: "another install, update or uninstall of dmc-agent works here"}
			}
		}
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_, errs, code := d.updateWith(ctx, win2, strings.NewReader("y\n"))
	see(t, errs, "win-2 keeps 0.4.0: another install, update or uninstall of dmc-agent works here\n")
	if code != codeAway {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

// That the new one is connected is not enough: the controller has to use what it reports.
func TestTheNewOneConnectsAndDoesNotStay(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	updateTimes.quiet, updateTimes.again = time.Hour, time.Hour
	d.breaks, d.tried, d.lag = "the controller has not used a report of it within 3 min", 20, 3
	_, errs, code := d.update(win2, "y\n")
	see(t, errs, "win-2 keeps 0.4.0: the controller has not used a report of it within 3 min\n")
	unseen(t, errs, "0.4.1 is in place")
	if code != codeAway || d.version != "0.4.0" {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

func TestSeveralUpdates(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	d.stale = 20 // the words of the one before are no trouble of the new one
	_, errs, code := d.update([]string{"win-2", "m5"}, "y\n")
	see(t, errs, "0.4.1 is in place", "win-2 has 0.4.1 already")
	if code != codeOK {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

func TestNothingComesBack(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	d.onLook = func(d *distance) {
		if d.stage == 3 {
			d.stage = 2 // for ever
		}
	}
	_, errs, code := d.update(win2, "y\n")
	see(t, errs, "nothing has come from win-2 for ", "Somebody has to look at that computer")
	if code != codeAway {
		t.Errorf("exit code %d\n%s", code, errs)
	}
}

func TestAfterAnUpdate(t *testing.T) {
	t.Run("something is older there", func(t *testing.T) {
		d := newDistance(t, view.KindWindows)
		d.lacks = []string{"The SSH server for jobs is of an older version"}
		_, errs, code := d.update(win2, "y\n")
		see(t, errs, "in place", "On win-2 this is not yet as 0.4.1 would have it:\n  The SSH server for jobs is of an older version\nTo put it right, somebody types there: "+words{true}.agent()+" install", "win-2 is open for jobs.")
		if code != codeOK {
			t.Errorf("exit code %d", code)
		}
	})
	t.Run("ssh does not get there", func(t *testing.T) {
		d := newDistance(t, view.KindWindows)
		d.on = func(d *distance, _ string) { d.cut["status"] = d.version == "0.4.1" }
		_, errs, code := d.update(win2, "y\n")
		see(t, errs, "in place", "But ssh win-2 does not get to it now")
		if code != codeAway {
			t.Errorf("exit code %d\n%s", code, errs)
		}
	})
	t.Run("it reports a trouble", func(t *testing.T) {
		d := newDistance(t, view.KindWindows)
		d.onLook = func(d *distance) {
			if d.version == "0.4.1" {
				d.closed = &view.Block{Kind: "trouble", Why: "the SSH server for jobs does not answer"}
			}
		}
		_, errs, code := d.update(win2, "y\n")
		see(t, errs, "in place", "win-2 is not open: the SSH server for jobs does not answer.")
		if code != codeAway {
			t.Errorf("exit code %d\n%s", code, errs)
		}
	})
	t.Run("it reports the trouble of the one before", func(t *testing.T) {
		d := newDistance(t, view.KindWindows)
		updateTimes.stale = 20 * time.Millisecond
		d.stale = 0
		d.onLook = func(d *distance) {
			if d.version == "0.4.1" {
				d.closed = &view.Block{Kind: "trouble", Why: ends} // the same words, and for longer than the controller keeps them
			}
		}
		_, errs, code := d.update(win2, "y\n")
		see(t, errs, "0.4.1 is in place", "win-2 is not open")
		if code != codeAway {
			t.Errorf("exit code %d\n%s", code, errs)
		}
	})
	t.Run("it is newer than the controller", func(t *testing.T) {
		d := newDistance(t, view.KindWindows)
		d.version0 = "0.4.0"
		_, errs, code := d.update(win2, "y\n")
		see(t, errs, "dmc-agent 0.4.1 is newer than the controller, which is 0.4.0.\nwin-2 has 0.4.0.", "[y/N]", "in place")
		if code != codeOK {
			t.Errorf("exit code %d\n%s", code, errs)
		}
	})
}

// The hash of the line is that of the file here. What the controller says about its own one is only compared.
func TestAMachineWithoutSSHGetsALine(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	d.alias = ""
	out, errs, code := d.update(win2, "")
	see(t, out, "http://192.0.2.10:7443/w;", sum(d.program()), `.\dmc-agent.exe install }`)
	see(t, errs, "win-2 takes no jobs over ssh", "On win-2, in an ordinary window")
	if code != codeNever || d.did() != "" {
		t.Errorf("exit code %d\n%s", code, errs)
	}

	d.door = sum("something else")
	out, errs, code = d.update(win2, "")
	see(t, errs, "the line is not printed: the controller gives away another file than ")
	if code != codeAway || out != "" {
		t.Errorf("exit code %d\n%s", code, out)
	}

	d.door = sum(d.program())
	os.Remove(filepath.Join(d.home, ".config", "dmc", "agents", "dmc-agent-windows-amd64.exe"))
	out, errs, code = d.update(win2, "")
	see(t, errs, "the line is not printed: without the file here")
	if code != codeWrong || out != "" {
		t.Errorf("exit code %d\n%s", code, out)
	}

	d.version = "0.4.1"
	if out, errs, code = d.update(win2, ""); code != codeOK || out != "" || !strings.Contains(errs, "not older than the controller") {
		t.Errorf("exit code %d\n%s%s", code, out, errs)
	}
}

func TestWhichAgentsAreOld(t *testing.T) {
	d := newDistance(t, view.KindWindows)
	out, errs, code := d.update(nil, "")
	if want := "Machine  Agent  To Update It\nwin-2    0.4.0  dmc agent update win-2\nlinux-1  0.3.1  it runs dmc agent: replace dmc there by hand\n"; code != codeOK || out != want {
		t.Errorf("exit code %d\n%s", code, out)
	}
	see(t, errs, "The controller has 0.4.1.", "Not connected, so nobody knows what they have: win-3.")
	if d.did() != "" {
		t.Errorf("it did %s", d.did())
	}
	d.version = "0.3.1" // that one has to be updated by hand once
	if out, _, _ = d.update(nil, ""); !strings.Contains(out, "win-2    0.3.1  by hand, once: dmc agent line windows\n") {
		t.Errorf("0.3.1:\n%s", out)
	}
	d.alias = "" // and here the line comes with a look at its file
	if out, _, _ = d.update(nil, ""); !strings.Contains(out, "win-2    0.3.1  dmc agent update win-2\n") {
		t.Errorf("0.3.1 without ssh:\n%s", out)
	}
	d.version0 = "dev"
	if out, errs, code = d.update(nil, ""); code != codeOK || out != "" || !strings.Contains(errs, "No agent is known to be older than the controller, which has dev.") {
		t.Errorf("exit code %d\n%s%s", code, out, errs)
	}
}
