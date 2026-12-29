package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/hold"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// The new machine is not tested, and what it says at the sign-in goes to a terminal.
func TestWhatSSHSaysIsCleaned(t *testing.T) {
	var out bytes.Buffer
	l := &lines{to: &out}
	io.WriteString(l, "Warning: Permanently ad")
	io.WriteString(l, "ded 'win-2'.\r\n\r\n\x1b]0;owned\x07\x1b[2Jhello\x1b[1A\n")
	if got := out.String(); got != "Warning: Permanently added 'win-2'.\nhello\n" {
		t.Errorf("%q", got)
	}
	out.Reset()
	io.WriteString(l, "no end\x1b[2J")
	if out.Len() > 0 {
		t.Errorf("%q before the line was over", out.String())
	}
	if l.flush(); out.String() != "no end\n" {
		t.Errorf("%q", out.String())
	}
	out.Reset()
	io.WriteString(l, strings.Repeat("x", 3*mostLineSaid)) // it must not grow without an end
	if len(l.rest) > mostLineSaid || out.Len() == 0 {
		t.Errorf("it keeps %d bytes, and has passed on %d", len(l.rest), out.Len())
	}
}

// The command says who it is and on which drive it works, in the shell that is there.
func TestTheTestCommand(t *testing.T) {
	kind := map[bool]string{true: view.KindWindows, false: view.KindLinux}[runtime.GOOS == "windows"]
	args := testCommand(kind)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(cmd.Environ(), "DMC_DRIVE=fast")
	out, err := cmd.Output()
	lines := strings.Fields(string(out))
	if err != nil || len(lines) < 2 || lines[len(lines)-1] != "fast" {
		t.Errorf("%v: %q", err, out)
	}
}

// It is asked for as dmc run --there does, under a number that no job of the controller has.
func TestWhatTheTestCommandAsksFor(t *testing.T) {
	m := &view.Machine{Name: "win-2", Kind: view.KindWindows, MinDisk: 20 << 30}
	note := func(string) {}
	asked := make(chan bool, 1)
	var q hold.Request
	var numbers []string
	dial := func(context.Context) (io.ReadWriteCloser, error) {
		ours, theirs := net.Pipe()
		go func() {
			defer func() { theirs.Close(); asked <- true }()
			fmt.Fprintf(theirs, "{\"hold\":%d,\"version\":\"9.9.9\"}\n", hold.Language)
			line, _ := bufio.NewReader(theirs).ReadBytes('\n')
			if err := json.Unmarshal(line, &q); err != nil {
				t.Errorf("%v: %s", err, line)
			}
		}()
		return ours, nil
	}
	for range 2 {
		ctx, stop := context.WithCancel(context.Background())
		go func() { <-asked; time.Sleep(100 * time.Millisecond); stop() }() // when the line is down, nothing holds it up
		startThere(ctx, dial, m, "shop", note)
		stop()
		numbers = append(numbers, q.Job)
	}
	if q.Project != "shop" || q.Machine != "win-2" || q.Spare != 20<<30 || q.Args[0] != "cmd" || q.Key == "" || q.CPU != 0 || q.Mem != 0 {
		t.Errorf("%+v", q)
	}
	if len(numbers[0]) != 19 || numbers[0] == numbers[1] {
		t.Errorf("the numbers are %q", numbers)
	}
}

func TestATestCommandThatDoesNotStart(t *testing.T) {
	note := func(string) {}
	m := &view.Machine{Name: "win-2", Kind: view.KindWindows}
	never := func(context.Context) (io.ReadWriteCloser, error) { return nil, errors.New("there is no ssh here") }
	if _, err := startThere(context.Background(), never, m, "shop", note); err == nil || err.Error() != "there is no ssh here" {
		t.Error(err)
	}
	// It greets nobody, and Ctrl+C ends the waiting.
	ctx, stop := context.WithCancel(context.Background())
	silent := func(context.Context) (io.ReadWriteCloser, error) {
		ours, _ := net.Pipe()
		time.AfterFunc(20*time.Millisecond, stop)
		return ours, nil
	}
	begun, said := time.Now(), ""
	if _, err := startThere(ctx, link.Dialer(silent), m, "", func(text string) { said += text }); err == nil || time.Since(begun) > 5*time.Second {
		t.Errorf("%v after %v", err, time.Since(begun))
	}
	if said != "Ending the test command; this can take up to 20 seconds." {
		t.Errorf("after Ctrl+C it says %q", said)
	}
}

// A job signs in with these options. With others a slow way could pass this one and fail for each job.
func TestTheSignInIsThatOfAJob(t *testing.T) {
	cmd, err := silently(context.Background(), "win-2")
	if err != nil {
		t.Skip(err)
	}
	if want := append(link.Options(), "--", "win-2", "whoami"); !slices.Equal(cmd.Args[1:], want) || !slices.Contains(want, "ConnectTimeout=10") || !slices.Contains(want, "ServerAliveInterval=15") {
		t.Errorf("%q", cmd.Args)
	}
}

func TestTheReasonOfSSH(t *testing.T) {
	for said, want := range map[string]string{
		"": "",
		"debug\r\nssh: connect to host x port 22: No route to host\r\n\r\n": "ssh: connect to host x port 22: No route to host",
		"a: Permission denied (publickey).\r\ndmc: the line is over\n":      "a: Permission denied (publickey).",
		"Host key verification failed.\nConnection closed\n":                "Host key verification failed.",
	} {
		if got := reason(said); got != want {
			t.Errorf("%q: %q", said, got)
		}
	}
}
