package agentcli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/setup"
)

// Who closes the window or signs out in the middle of an update has not asked for a computer without an agent: there has to be time for the way
// back, and the commands of the way back have to run.
func TestTheWindowCloses(t *testing.T) {
	for _, how := range endsOfASession {
		t.Run(how, func(t *testing.T) {
			dir := t.TempDir()
			c := exec.Command(os.Args[0])
			c.Env = append(os.Environ(), "DMC_TEST_GONE="+dir, "DMC_TEST_HOW="+how)
			c.SysProcAttr = ownWindow()
			r, w, err := os.Pipe() // nobody reads any more what it says
			if err != nil {
				t.Fatal(err)
			}
			r.Close()
			c.Stdout, c.Stderr = w, w
			err = c.Run()
			w.Close()
			said, _ := os.ReadFile(filepath.Join(dir, "said"))
			if _, missing := os.Stat(filepath.Join(dir, "command")); missing != nil || string(said) != "all of it" {
				t.Errorf("it ends with %v, has said %q, and its command has run to its end: %v", err, said, missing == nil)
			}
		})
	}
}

// afterTheEnd is what an install goes through whose window closes.
func afterTheEnd(dir string) string {
	ctx, stop := untilStopped()
	defer stop()
	if err := endSession(os.Getenv("DMC_TEST_HOW")); err != nil {
		return err.Error()
	}
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		return "nothing has come"
	}
	if err := context.Cause(ctx); !errors.Is(err, setup.ErrGone) {
		return fmt.Sprintf("the cause is %v", err)
	}
	fmt.Println("the one before comes back")
	os.Setenv("DMC_TEST_COMMAND", dir)
	if _, err := setup.RealSystem().Run(context.WithoutCancel(ctx), os.Args[0]); err != nil {
		return err.Error()
	}
	return "all of it"
}
