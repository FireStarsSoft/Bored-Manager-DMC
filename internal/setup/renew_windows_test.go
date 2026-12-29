package setup

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A new version that came by itself does not touch the SSH server. It says that there is an older one, or what is wrong with it.
func TestAnOlderServerForJobsIsNamed(t *testing.T) {
	for want, spoil := range map[string]func(b *bench){
		"": func(*bench) {},
		"The SSH server for jobs is of an older version": func(b *bench) {
			old := func(text string) string { return strings.ReplaceAll(text, openSSH.version, "9.9.0.0p1-Preview") }
			must(b.T, os.Rename(b.ssh().programs(), filepath.Join(b.ssh().dir, "9.9.0.0p1-Preview")))
			c, _ := os.ReadFile(b.ssh().config)
			must(b.T, os.WriteFile(b.ssh().config, []byte(old(string(c))), 0o600))
			tasks[serverName], serverPath = old(tasks[serverName]), old(serverPath)
		},
		"The SSH server for jobs is not as this version sets it up: its own key": func(b *bench) { must(b.T, os.Remove(b.ssh().key)) },
	} {
		b := newBench(t)
		b.withServer()
		spoil(b)
		b.forget()
		before := b.snapshot()
		s, _ := begin(b.options())
		var is []string
		if want != "" {
			is = []string{want}
		}
		if list := s.serverLacks(t.Context()); !slices.Equal(list, is) {
			t.Errorf("it says %q, want %q", list, want)
		}
		b.same(before)
		if len(b.changes()) > 0 {
			t.Errorf("it has run %q", b.changes())
		}
	}
}

// A program against viruses can have a file open for a while, and then Windows puts no other one in its place.
func TestTheWayBackWaitsForAFile(t *testing.T) {
	b, _, o := runsOne(t)
	o.Waits = Waits{Start: 300 * time.Millisecond, Door: 300 * time.Millisecond, Server: time.Second}
	next := ofVersion(endsAgent, "0.0.2")
	release, over := func() {}, time.Time{}
	b.event = func(line string, command bool) {
		if command && over.IsZero() && b.startsIt(line, next) {
			free := b.opens(b.target(), windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
			over = time.Now().Add(4 * time.Second)
			release = func() { time.Sleep(time.Until(over)); free() }
			go release()
		}
	}
	if code := b.swaps(o, b.brings(next)); code != Failed || time.Now().Before(over) || over.IsZero() {
		t.Errorf("code %d, before the file was free: %v", code, time.Now().Before(over))
	}
	b.runsHere("good, version 0.0.1")
	if l := b.update().Last; !l.Broken || !strings.HasSuffix(l.Why, "The one before is back, and runs") {
		t.Errorf("%+v", l)
	}
}

// What was brought is on the disk before the agent stops: else a power cut could leave an empty program in its place.
func TestAFileThatCannotBeFlushed(t *testing.T) {
	b, _, o := runsOne(t)
	p := b.brings(ofVersion(goodAgent, "0.0.2"))
	defer b.opens(stagedName(b.target()), windows.FILE_SHARE_READ)()
	if code := b.swaps(o, p); code != Failed || b.began != 2 || len(b.changes()) > 0 {
		t.Errorf("code %d, the agent was started %d times, and it has run %q", code, b.began, b.changes())
	}
	b.runsHere("good, version 0.0.1")
	if l := b.update().Last; l == nil || l.Broken || !strings.Contains(l.Why, "the new program cannot be written to the disk") {
		t.Errorf("%+v", l)
	}
}
