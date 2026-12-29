package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// hands are what dmc agent update does on another computer. Tests put others in their place.
type hands struct {
	// says runs a command over there and returns what it prints. When that does not end well, the error is an *unwell.
	says func(ctx context.Context, alias, command string) (string, error)
	// send copies a file of this computer. to begins in the home folder over there.
	send func(ctx context.Context, alias, file, to string) error
}

var reach = hands{saysThere, sendThere}

const (
	sayWithin  = 40 * time.Second // the first word of an ssh server behind the door can take 10 of them
	sendWithin = 30 * time.Minute // a line that is dead ends long before: see link.Options
	mostSaid   = 256 << 10
)

// unwell is how a command over there has ended.
type unwell struct {
	code int    // of the command, or 255: ssh itself has failed. -1: it was ended from here, or did not start
	said string // the line that says why
	err  error
}

func (e *unwell) Error() string { return cmp.Or(e.said, e.err.Error()) }

func (e *unwell) Unwrap() error { return e.err }

// answered tells whether the computer over there has said this no. Otherwise nobody knows what became of the command.
func answered(err error) bool {
	var e *unwell
	return errors.As(err, &e) && e.code != 255 && e.code >= 0
}

// saysThere signs in like a job: it can ask nobody.
func saysThere(ctx context.Context, alias, command string) (string, error) {
	ssh, err := link.SSH()
	if err != nil {
		return "", &unwell{-1, "", err}
	}
	return goThere(ctx, sayWithin, ssh, append(link.Options(), "--", alias, command))
}

func sendThere(ctx context.Context, alias, file, to string) error {
	ssh, err := link.SSH()
	if err != nil {
		return &unwell{-1, "", err}
	}
	scp, err := scpBeside(ssh)
	if err != nil {
		return &unwell{-1, "", err}
	}
	_, err = goThere(ctx, sendWithin, scp, scpArgs(ssh, alias, file, to))
	return err
}

// scpArgs has no -q: ssh would not say then why it has failed. Without a terminal scp shows no progress anyway.
func scpArgs(ssh, alias, file, to string) []string {
	args := slices.DeleteFunc(link.Options(), func(o string) bool { return o == "-T" }) // scp means something else by that
	return append(args, "-S", ssh, "--", file, alias+":"+to)
}

// scpBeside is the scp that belongs to an ssh. Another one would not understand its paths: that of Git Bash takes the C of C:\ for a computer.
func scpBeside(ssh string) (string, error) {
	path := filepath.Join(filepath.Dir(ssh), "scp"+filepath.Ext(ssh))
	_, err := os.Stat(path)
	if err != nil && runtime.GOOS != "windows" {
		path, err = exec.LookPath("scp")
	}
	if err != nil {
		return "", fmt.Errorf("there is no scp beside %s", ssh)
	}
	return path, nil
}

// goThere runs a program that goes to another computer. A Ctrl-C in this terminal does not reach it: only ctx ends it.
func goThere(ctx context.Context, within time.Duration, name string, args []string) (string, error) {
	ctx, stop := context.WithTimeout(ctx, within)
	defer stop()
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	cmd.SysProcAttr = link.Apart()
	cmd.WaitDelay = 2 * time.Second // what ssh has started can still hold the pipe
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	text := out.String()
	if len(text) > mostSaid {
		text = text[:mostSaid]
	}
	if err == nil {
		return text, nil
	}
	e := &unwell{-1, reason(withoutEcho(errs.String())), err}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		e.said = fmt.Sprintf("it has not ended within %s", view.Lasts(within))
	case ctx.Err() == nil && cmd.ProcessState != nil:
		e.code = cmd.ProcessState.ExitCode()
		if strings.Contains(errs.String(), otherKey) {
			e.said = otherKey
		} else if e.said == "" {
			e.said = reason(text)
		}
	}
	return text, e
}

// agentSays begins a line of dmc-agent on stderr.
const agentSays = "dmc-agent: "

// whyNot is the reason that dmc-agent update gives over there. It mostly says no on stdout, and ssh can have written something to stderr, such as
// the greeting of the server.
func whyNot(text string, err error) string {
	why := err.Error()
	if said := reason(text); said != "" && !strings.HasPrefix(why, agentSays) {
		why = said
	}
	return strings.TrimSuffix(strings.TrimPrefix(why, agentSays), ".")
}

// withoutEcho leaves out the last words of scp, which only repeat that its ssh has ended: why that was stands above them.
func withoutEcho(said string) string {
	lines := strings.Split(strings.TrimSpace(said), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if len(lines) > 1 && (strings.HasSuffix(last, ": Connection closed") || last == "lost connection") {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

// otherKey is what ssh says when the server has another key than the one that is known here.
const otherKey = "REMOTE HOST IDENTIFICATION HAS CHANGED"

// These are the words that go to the shell of the other computer: cmd on Windows. Nothing in them comes from a person: a version and a hash are
// looked at before, see programSays and digest.
type words struct{ windows bool }

func (w words) agent() string { return link.Agent(w.windows) }

// fresh is the new program beside the one that works. The agent looks for it there.
func (w words) fresh() string {
	if w.windows {
		return strings.TrimSuffix(w.agent(), `.exe"`) + `.new.exe"`
	}
	return w.agent() + ".new"
}

// freshPath is the same file for scp, which has no shell over there: it begins in the home folder.
func (w words) freshPath() string {
	if w.windows {
		return "AppData/Local/dmc-agent/dmc-agent.new.exe"
	}
	return strings.TrimPrefix(w.fresh(), "~/")
}

func (w words) version() string { return w.agent() + " version" }
func (w words) status() string  { return w.agent() + " status --json" }

// try starts the new program, which only says what it is.
func (w words) try() string {
	if w.windows {
		return w.fresh() + " version"
	}
	return "chmod 700 " + w.fresh() + " && " + w.fresh() + " version"
}

func (w words) drop() string {
	if w.windows {
		return "del /q " + w.fresh() + " & if exist " + w.fresh() + " exit 1" // del ends well also when it could not
	}
	return "rm -f " + w.fresh()
}

// room prints how much is free where the program is, see freeOf.
func (w words) room() string {
	if w.windows {
		return `powershell -NoProfile -Command "(Get-Item $env:LocalAppData).PSDrive.Free"`
	}
	return "df -Pk ~/.local/bin"
}

// agree says yes to exactly one program. The agent takes it when no job runs there, and forgets the yes after a day.
func (w words) agree(version, sum string) string {
	return w.agent() + " update " + version + " " + sum
}

// may asks whether the agent would take it, and agrees to nothing.
func (w words) may(version, sum string) string {
	return w.agent() + " update --look " + version + " " + sum
}

// withdraw takes the yes back, and the new program away.
func (w words) withdraw() string { return w.agent() + " update cancel" }

// freeOf reads the answer to words.room. ok is false when it cannot be read: then only the copying shows whether there is room.
func freeOf(windows bool, said string) (free int64, ok bool) {
	if windows {
		free, err := strconv.ParseInt(strings.TrimSpace(said), 10, 64)
		return free, err == nil
	}
	lines := strings.Split(strings.TrimSpace(said), "\n")
	f := strings.Fields(lines[len(lines)-1])
	if len(f) < 6 {
		return 0, false
	}
	free, err := strconv.ParseInt(f[3], 10, 64)
	return free << 10, err == nil
}

// what is what a dmc-agent says about itself.
type what struct{ version, system, arch string }

var programLine = regexp.MustCompile(`(?m)^dmc-agent ([0-9A-Za-z][0-9A-Za-z.+-]{0,40}), protocol [0-9]+, (linux|windows)/([0-9a-z]+)\r?$`)

// goodVersion is one that a shell takes as it is.
var goodVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,40}$`)

// programSays reads the answer of dmc-agent version. A login over there may print something before it.
func programSays(text string) (w what, ok bool) {
	m := programLine.FindStringSubmatch(text)
	if m == nil {
		return w, false
	}
	return what{m[1], m[2], m[3]}, true
}

// farStatus is what dmc-agent status --json says over there.
type farStatus struct {
	host.Status
	Update  *farUpdate `json:"update"`  // absent: nobody has said yes to one that is still to come
	Updated *farEnd    `json:"updated"` // how the last one has ended
	Lacks   []string   `json:"lacks"`   // what is not as this version would set it up, such as an older ssh server for jobs
}

// farUpdate is a new version to which somebody has said yes.
type farUpdate struct {
	Version string    `json:"version"`
	Step    string    `json:"step"` // farChanges, or one before that
	Why     string    `json:"why"`  // what it waits for
	Until   time.Time `json:"until"`
}

// farChanges is the step in which a yes cannot be taken back any more.
const farChanges = "changes"

type farEnd struct {
	Version string `json:"version"`
	Why     string `json:"why"` // it is not in place
}

// waitsFor tells whether a yes to this version still counts over there.
func (s *farStatus) waitsFor(version string) bool {
	return s.Update != nil && s.Update.Version == version
}

func readStatus(text string) (*farStatus, error) {
	s := &farStatus{}
	if json.Unmarshal([]byte(text[max(0, strings.Index(text, "{")):]), s) != nil || s.Format != host.StatusFormat {
		return nil, errors.New("what dmc-agent status says there cannot be read")
	}
	return s, nil
}
