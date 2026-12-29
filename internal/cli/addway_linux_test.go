package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/site"
)

// ssh puts a script in the place of ssh, and returns the file where that writes down what it was told.
func ssh(t *testing.T, does string) (log string) {
	dir := t.TempDir()
	log = filepath.Join(dir, "log")
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\necho \"$@\" >> "+log+"\n"+does+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return log
}

// With a password the machine would open here, and no job could go there.
func TestTheSignInTriesOnlyKeys(t *testing.T) {
	log := ssh(t, "echo anna")
	user, err := signIn(context.Background(), "win-2", io.Discard)
	b, _ := os.ReadFile(log)
	if err != nil || user != "anna" || !strings.Contains(string(b), "-o PreferredAuthentications=publickey ") || !strings.Contains(string(b), "-o StrictHostKeyChecking=ask ") || !strings.HasSuffix(string(b), " -- win-2 whoami\n") {
		t.Errorf("%q, %v: %s", user, err, b)
	}
}

// Jobs cannot type a passphrase. Only what ssh itself refuses counts here, and not how whoami ends.
func TestTheSignInWithoutAQuestion(t *testing.T) {
	log := ssh(t, `echo "a line of the network" >&2; echo "anna@win-2: Permission denied (publickey)." >&2; exit 255`)
	err := signInSilently(context.Background(), "win-2")
	b, _ := os.ReadFile(log)
	if err == nil || err.Error() != "anna@win-2: Permission denied (publickey)." || !strings.Contains(string(b), "-o BatchMode=yes ") || !strings.HasSuffix(string(b), " -- win-2 whoami\n") {
		t.Errorf("%v: %s", err, b)
	}
	ssh(t, "exit 1")
	if err := signInSilently(context.Background(), "win-2"); err != nil {
		t.Error(err)
	}
}

// What it says is cleaned, and what it leaves behind keeps nobody waiting.
func TestTheSignInThatSaysTooMuch(t *testing.T) {
	ssh(t, `printf '\033]0;owned\007\033[2Jhello\r\n' >&2; sleep 30 & echo anna`)
	var said bytes.Buffer
	begun := time.Now()
	user, err := signIn(context.Background(), "win-2", &said)
	if err != nil || user != "anna" || said.String() != "hello\n" || time.Since(begun) > 10*time.Second {
		t.Errorf("%q, %v, %q after %v", user, err, said.String(), time.Since(begun))
	}
}

func TestTheWayToTheController(t *testing.T) {
	// The alias of ssh and the program can be the same word.
	log := ssh(t, "echo 'sh: 1: dmc: not found' >&2; exit 127")
	d := &distant{to: conf.Link{Controller: "dmc", Program: "dmc"}}
	_, err := d.ask(context.Background(), site.Ask{Want: site.Look, Machine: "win-2"})
	if err == nil || !strings.Contains(err.Error(), "there is no dmc on the controller where client.toml says (dmc)") {
		t.Error(err)
	}
	if b, _ := os.ReadFile(log); !strings.HasSuffix(string(b), " dmc dmc agent there\n") {
		t.Errorf("ssh was told %s", b)
	}
	ssh(t, "echo 'connect to host lab-1 port 22: No route to host' >&2; exit 255")
	if _, err = d.ask(context.Background(), site.Ask{Want: site.Look, Machine: "win-2"}); err == nil || !strings.Contains(err.Error(), "ssh does not get to the controller: connect to host lab-1 port 22: No route") {
		t.Error(err)
	}
}
