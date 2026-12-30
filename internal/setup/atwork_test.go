package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/hold"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
)

// alive tells whether a program that a test has started is still at work.
func alive(c *exec.Cmd) bool {
	return slices.ContainsFunc(processes(), func(p process) bool { return p.id == c.Process.Pid })
}

// is tells whether this is a program below the folder of the test.
func (b *bench) is(path string) bool {
	real, err := filepath.EvalSymlinks(b.dir)
	return err == nil && (strings.HasPrefix(path, b.dir) || strings.HasPrefix(path, real))
}

// real makes the installed program one that can run. What stands for the agent does not mind, and is connected again afterwards.
func (b *bench) real() {
	b.Helper()
	b.kill()
	must(b.T, os.Remove(b.target()))
	must(b.T, copyFile(os.Args[0], b.target()))
	b.start()
	b.connected()
}

func (b *bench) connected() {
	b.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if st, works := (&setup{Options: Options{Files: b.files}}).status(); works && st != nil && st.State == host.Up {
			return
		}
		if time.Now().After(end) {
			b.Fatal("the agent of this test does not connect")
		}
	}
}

// holds starts the installed program as what holds a job, with the folder of its record on a drive that is in no list. n are at work then.
func (b *bench) holds(name string, n int) *exec.Cmd {
	b.Helper()
	c := b.sleeper(b.target(), wordHold, filepath.Join(b.dir, "another drive", conf.JobsFolder, hold.Records, name))
	b.waitsFor(n, b.is)
	return c
}

// A job of dmc run --there goes on while the program is changed under it, and an uninstall afterwards still knows it.
func TestAJobThatIsHeld(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	o := b.installed(d, nil)
	b.real()
	job := b.holds("shop-j142-s1", 1)
	b.program(otherAgent)
	o.Terminal = false
	b.ends(unasked(), o)
	b.has("Updated: " + b.target())
	b.hasNot("Jobs run here")
	if c, _ := os.ReadFile(b.target()); string(c) != otherAgent {
		t.Error("the program was not changed")
	}
	if !alive(job) {
		t.Fatal("the update has ended the job")
	}

	// The agent does not run, and nobody is connected to the job.
	b.kill()
	before := b.snapshot()
	const says = "Jobs run here: j142 of shop. They end when dmc-agent is taken away."
	b.forget()
	if code := Uninstall(t.Context(), o); code != Unasked {
		t.Errorf("without a terminal it ends with %d", code)
	}
	b.has(says, "Nobody can be asked here, so nothing was changed.")
	b.forget()
	if code := Uninstall(t.Context(), b.options()); code != Failed {
		t.Errorf("Enter ends with %d", code)
	}
	b.has(says, "Take it away? [y/N] ", "Nothing was changed.")
	b.same(before)
	if !alive(job) {
		t.Fatal("a no has ended the job")
	}
	b.answers = []string{"yes"}
	if code := Uninstall(t.Context(), b.options()); code != OK {
		t.Errorf("yes ends with %d:\n%s", code, b.text())
	}
	if alive(job) {
		t.Error("the job goes on without its program")
	}
}

// A yes is one for the jobs that were named with the question.
func TestAJobThatBeginsDuringTheQuestion(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	b.real()
	jobs := []*exec.Cmd{b.holds("shop-j142", 1), b.holds("shop-j142-s2", 2)}
	before := b.snapshot()
	o := b.options()
	asked := 0
	o.Ask = func(_ context.Context, question string) string {
		b.say(question)
		if asked++; asked > 1 {
			return ""
		}
		jobs = append(jobs, b.holds("shop-j143", 3))
		return "y"
	}
	if code := Uninstall(t.Context(), o); code != Failed || asked != 2 {
		t.Errorf("it ends with %d after %d questions", code, asked)
	}
	b.has("Jobs run here: j142 of shop. They", "Jobs run here: j143 of shop. They", "Nothing was changed.")
	b.same(before)
	for i, job := range jobs {
		if !alive(job) {
			t.Errorf("the job %d was ended", i)
		}
	}
}

// What the agent has written by itself goes with it.
func TestUninstallTakesWhatTheAgentHasWritten(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	drive, used := filepath.Join(b.dir, "one", conf.JobsFolder), filepath.Join(b.dir, "two", conf.JobsFolder)
	own := b.own()
	own.Drives = []conf.Drive{{Name: "one", Folder: drive}, {Name: "two", Folder: used}}
	must(t, own.Save(b.files.Config))
	jobs := filepath.Join(filepath.Dir(b.files.Config), "jobs")
	record := filepath.Join(used, hold.Records, "shop-j142", "record.json")
	mine := []string{filepath.Join(filepath.Dir(b.files.Key), "speed.json"), b.files.Pause}
	for _, name := range []string{"where.json", "where-s1.json", "works", "works-s1", "lock"} { // the locks of what has ended stay with the rest
		mine = append(mine, filepath.Join(jobs, "shop-j142", name))
	}
	for _, path := range append([]string{record}, mine...) {
		must(t, os.MkdirAll(filepath.Dir(path), 0o700))
		must(t, os.WriteFile(path, []byte("{}"), 0o600))
	}
	must(t, os.MkdirAll(filepath.Join(drive, hold.Records), 0o700))
	if code := Uninstall(t.Context(), b.options()); code != OK {
		t.Fatalf("it ends with %d:\n%s", code, b.text())
	}
	for _, path := range append(mine, jobs, filepath.Dir(b.files.Config), filepath.Dir(b.files.Key), drive) {
		if _, err := os.Lstat(path); err == nil {
			t.Errorf("%s is still there", path)
		}
	}
	b.has("the folder for jobs " + used + ", which is not empty")
	b.hasNot("the folder for jobs " + drive)
	if _, err := os.Lstat(record); err != nil {
		t.Errorf("the record of a job, with what it has printed: %v", err)
	}
}

// What is said when a new connection does not come about at once names the installed program, and not the one that was downloaded.
func TestWhatToTypeIsTheInstalledProgram(t *testing.T) {
	for name, home := range map[string]string{"as it is": "home", "with a space": "of anna b"} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			b.livesIn(home)
			o := b.optionsOf(b.program(lostAgent))
			o.Join, o.Terminal = d.code("win-2"), false
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() { // it would wait for a minute
				for ctx.Err() == nil {
					d.mu.Lock()
					joined := d.used
					d.mu.Unlock()
					if joined {
						time.Sleep(time.Second)
						cancel()
					}
					time.Sleep(20 * time.Millisecond)
				}
			}()
			Install(ctx, o)
			b.has("The agent goes on trying: see " + Typed(b.target()) + " status")
		})
	}
}

// newProgram is the path of a program that can run, and is another one than the installed one.
func (b *bench) newProgram() string {
	b.Helper()
	path := filepath.Join(b.dir, "down", "newer")
	must(b.T, copyFile(os.Args[0], path))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	must(b.T, err)
	_, err = f.WriteString("newer")
	must(b.T, errors.Join(err, f.Close()))
	return path
}

// The new version works, a job begins with it, and then the door refuses the new code. Windows does not remove a program that is in use.
func TestTheWayBackWhileAJobUsesTheNewProgram(t *testing.T) {
	for _, word := range []string{wordHold, wordJob} {
		t.Run(word, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			b.waits = &Waits{Start: 2 * time.Second, Door: 5 * time.Second, Server: time.Second} // a whole program takes longer to begin
			b.installed(d, nil)
			b.real()
			before, err := sum(b.target())
			must(t, err)
			o := b.optionsOf(b.newProgram())
			o.Join, o.Terminal = d.code("win-3"), false
			d.refuses = "not now"
			var job *exec.Cmd
			b.event = func(line string, _ bool) {
				if job == nil && strings.HasPrefix(line, "Updated: ") {
					job = b.sleeper(b.target(), word, "shop-j142")
					b.waitsFor(1, b.is)
				}
			}
			b.ends(Away, o)
			b.event = nil
			if job == nil || !alive(job) {
				t.Fatalf("no job began, or it was ended:\n%s", b.text())
			}
			after, err := sum(b.target())
			if err != nil || slices.Equal(before, after) != onWindows() || !b.works() {
				t.Errorf("the program of before is there: %v (%v), and the agent runs: %v", slices.Equal(before, after), err, b.works())
			}
			b.has(map[bool]string{true: "What this line had installed was taken away again.", false: "The new version stays, "}[onWindows()]) // on Linux it had its own unit
			b.hasNot("Not all could be taken back")
		})
	}
}

// stops is the command with which the agent is stopped here.
func stops() string {
	if onWindows() {
		return " /end /tn " + agentName
	}
	return " stop " + agentName + ".service"
}

// A job can begin after the look and before the agent has ended. Nobody was told of it, so nobody has agreed to its end.
func TestAJobThatBeginsWhileTheAgentStops(t *testing.T) {
	old := jobsMost
	jobsMost = 200 * time.Millisecond
	t.Cleanup(func() { jobsMost = old })
	for _, c := range []struct {
		word, says string
		terminal   bool
		answer     string
		code       int
	}{
		{wordHold, "j142 of shop", true, "y", OK},
		{wordHold, "j142 of shop", true, "", Failed},
		{wordHold, "j142 of shop", false, "", Unasked},
		{wordJob, "one that is just starting, process ", false, "", Unasked},
	} {
		t.Run(fmt.Sprintf("%s ends with %d", c.word, c.code), func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			b.installed(d, nil)
			b.real()
			before := b.snapshot()
			o := b.options()
			o.Terminal, b.answers = c.terminal, []string{c.answer}
			var job *exec.Cmd
			b.event = func(line string, command bool) {
				if job == nil && command && strings.HasSuffix(line, stops()) {
					job = b.sleeper(b.target(), c.word, filepath.Join(b.dir, "shop-j142"))
					b.waitsFor(1, b.is)
				}
			}
			code := Uninstall(t.Context(), o)
			b.event = nil
			if code != c.code || job == nil {
				t.Fatalf("it ends with %d, and a job began: %v\n%s", code, job != nil, b.text())
			}
			b.has("A job has begun while dmc-agent was being stopped, so it was started again. SSH sessions through it were cut.\nJobs run here: " + c.says)
			if alive(job) != (c.code != OK) || b.works() != (c.code != OK) {
				t.Errorf("the job runs: %v, and the agent: %v", alive(job), b.works())
			}
			switch c.code {
			case Failed:
				b.has("Nothing was taken away.")
				b.same(before)
			case Unasked:
				b.has("Nobody can be asked here, so nothing was taken away.")
				b.same(before)
			}
		})
	}
}

// starts is the command with which it is started.
func starts() string {
	if onWindows() {
		return " /run /tn " + agentName
	}
	return " start " + agentName + ".service"
}

// Windows ends an agent by force, and its status stays. That is not the one that was started again.
func TestAnAgentThatDoesNotComeBack(t *testing.T) {
	for name, comes := range map[string]bool{"it comes": true, "it does not come": false} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			b.installed(d, nil)
			b.real()
			b.force = true
			o := b.options()
			o.Terminal = false
			var job *exec.Cmd
			b.event = func(line string, command bool) {
				if job == nil && command && strings.HasSuffix(line, stops()) {
					job = b.holds("shop-j142", 1)
				}
			}
			b.reply = func(line string) (string, error, bool) { return "", nil, !comes && strings.HasSuffix(line, starts()) }
			if code := Uninstall(t.Context(), o); code != Unasked || !alive(job) || b.works() != comes {
				t.Errorf("it ends with %d, the job runs: %v, and the agent: %v", code, alive(job), b.works())
			}
			b.event = nil
			if comes {
				b.has("so it was started again.")
				return
			}
			b.has("A job has begun while dmc-agent was being stopped. dmc-agent was not started again: it does not run. To start it: " + startByHand(agentName))
			b.hasNot("so it was started again")
		})
	}
}

// A dmc-agent job that begins while the agent stops can be on its way to its holder. When another job is held, nobody can tell that from its
// connection, so it is waited for.
func TestAJobThatIsOnItsWay(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	b.real()
	b.holds("shop-j142", 1)
	b.answers = []string{"y", "n"}
	ended := make(chan struct{})
	began := false
	var late *exec.Cmd
	b.event = func(line string, command bool) {
		if late == nil && command && strings.HasSuffix(line, stops()) {
			brings := b.sleeper(b.target(), wordJob)
			b.waitsFor(2, b.is)
			late = exec.Command(b.target(), wordHold, filepath.Join(b.dir, "shop-j143"))
			late.Env = append(os.Environ(), "DMC_TEST_SLEEP=1")
			go func() {
				defer close(ended)
				time.Sleep(time.Second)
				began = late.Start() == nil
				for end := time.Now().Add(10 * time.Second); began && !alive(late) && time.Now().Before(end); {
					time.Sleep(50 * time.Millisecond)
				}
				brings.Process.Kill()
			}()
		}
	}
	code := Uninstall(t.Context(), b.options())
	b.event = nil
	<-ended
	if !began {
		t.Fatalf("it ends with %d before the second job has begun:\n%s", code, b.text())
	}
	defer func() { late.Process.Kill(); late.Wait() }()
	if code != Failed || !alive(late) {
		t.Errorf("it ends with %d, and the second job runs: %v", code, alive(late))
	}
	b.has("Jobs run here: j142 of shop. They", "Jobs run here: j143 of shop. They", "Nothing was taken away.")
}

// A dmc-agent job that has its holder is no job of its own.
func TestAConnectionIsNoSecondJob(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	b.real()
	b.holds("shop-j142", 1)
	b.sleeper(b.target(), wordJob)
	b.waitsFor(2, b.is)
	s, _ := begin(b.options())
	if got := s.running(); !slices.Equal(got, []string{"j142 of shop"}) {
		t.Errorf("the jobs are %q", got)
	}
	b.sleeper(b.target(), wordJob)
	b.waitsFor(3, b.is)
	if got := s.running(); len(got) != 2 || !strings.HasPrefix(got[1], "one that is just starting, process ") {
		t.Errorf("the jobs are %q", got)
	}
}

// What nobody has fetched stays, and where it lies is said: nothing else leads to it then.
func TestTheFoldersOfOtherDrivesAreNamed(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	in := func(name string) string { return filepath.Join(b.dir, name, conf.JobsFolder) }
	full, empty, away, slow, locked := in("full"), in("empty"), in("away"), in("slow"), in("locked")
	own := b.own()
	own.Drives = []conf.Drive{{Name: "away", Folder: away, MountedAt: filepath.Dir(away)}, {Name: "slow", Folder: slow}, {Name: "locked", Folder: locked}}
	must(t, own.Save(b.files.Config))
	record := filepath.Join(full, hold.Records, "shop-j142", "output")
	for _, path := range []string{filepath.Dir(record), filepath.Join(empty, hold.Records), away, locked} { // what is there of a drive that is not is the folder for it
		must(t, os.MkdirAll(path, 0o700))
	}
	must(t, os.WriteFile(record, []byte("not fetched"), 0o600))
	for name, folder := range map[string]string{"shop-j142": full, "shop-j143": empty} { // both have left the list
		w, err := json.Marshal(map[string]any{"hold": hold.Language, "project": "shop", "job": name[5:], "key": "k", "made": time.Now(), "drive": map[string]string{"name": name, "folder": folder}})
		must(t, err)
		path := filepath.Join(filepath.Dir(b.files.Config), "jobs", name, "where.json")
		must(t, os.MkdirAll(filepath.Dir(path), 0o700))
		must(t, os.WriteFile(path, w, 0o600))
		must(t, os.WriteFile(filepath.Join(filepath.Dir(path), "works"), nil, 0o600)) // its lock, which names no drive
	}
	most, look, hangs, asked := folderMost, lstat, make(chan struct{}), make(chan struct{})
	folderMost = 5 * time.Second // the others need only a moment, also on a busy computer
	lstat = func(path string) (os.FileInfo, error) {
		switch path {
		case slow:
			defer close(asked)
			<-hangs
		case locked:
			return nil, &os.PathError{Op: "lstat", Path: path, Err: errors.New("the device is not ready")}
		}
		return look(path)
	}
	began := time.Now()
	code := Uninstall(t.Context(), b.options())
	close(hangs)
	select { // nobody has waited for the look at the slow one, and it has to be over before lstat is another one
	case <-asked:
	case <-time.After(20 * time.Second):
		t.Error("nobody has looked at the slow drive")
	}
	folderMost, lstat = most, look
	if code != OK || time.Since(began) > time.Minute {
		t.Errorf("it ends with %d after %s", code, time.Since(began))
	}
	b.has("the folder for jobs "+full+", which is not empty", "the folder for jobs "+away+", which cannot be looked at: its drive is not there",
		"the folder for jobs "+slow+", which cannot be looked at: its drive does not answer",
		"the folder for jobs "+locked+", which cannot be looked at: the device is not ready\n")
	b.hasNot(empty, "nobody can tell")
	if !there(record) || !there(away) || !there(locked) || there(empty) {
		t.Errorf("the output is there: %v, the folder of the drive that is away: %v, and the empty one: %v", there(record), there(away), there(empty))
	}
}

// What says on which drive a job was can be broken, and goes with the settings. And what is no whole path would be a folder of wherever
// somebody types this.
func TestAFileThatDoesNotNameADrive(t *testing.T) {
	b, d := newBench(t), newDoor(t)
	b.installed(d, nil)
	t.Chdir(b.dir)
	must(t, os.Mkdir("photos", 0o700))
	var paths []string
	for name, text := range map[string]string{
		"shop-j142": "",
		"shop-j143": `{"hold":99,"project":"shop","job":"j143","key":"k","drive":{"name":"d","folder":"elsewhere"}}`,
		"shop-j144": fmt.Sprintf(`{"hold":%d,"project":"shop","job":"j144","key":"k","drive":{"name":"d","folder":"photos"}}`, hold.Language),
	} {
		path := filepath.Join(filepath.Dir(b.files.Config), "jobs", name, "where.json")
		must(t, os.MkdirAll(filepath.Dir(path), 0o700))
		must(t, os.WriteFile(path, []byte(text), 0o600))
		paths = append(paths, path)
	}
	if code := Uninstall(t.Context(), b.options()); code != OK {
		t.Errorf("it ends with %d", code)
	}
	for _, path := range paths {
		b.has("  what jobs may have left where nobody can tell: " + path + " does not say it. Look for folders with the name dmc-jobs\n")
	}
	if !there(filepath.Join(b.dir, "photos")) {
		t.Error("a folder of somebody else is gone")
	}
}

// Nobody finds out later that the computer was paused.
func TestAPauseGoesWithTheAgent(t *testing.T) {
	now := time.Now()
	for name, c := range map[string]struct {
		file, says string
	}{
		"for a while":   {fmt.Sprintf(`{"until":%q}`, now.Add(time.Hour).Format(time.RFC3339)), "This computer was paused until " + host.Until(now.Add(time.Hour).Truncate(time.Second), now) + ". That pause is gone too."},
		"until resumed": {`{"until":null}`, "This computer was paused until somebody resumes it. That pause is gone too."},
		"it is over":    {fmt.Sprintf(`{"until":%q}`, now.Add(-time.Minute).Format(time.RFC3339)), ""},
		"it is wrong":   {"{", "This computer was paused, because the file of its pause was wrong. That pause is gone too."},
		"none":          {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			b, d := newBench(t), newDoor(t)
			b.installed(d, nil)
			if c.file != "" {
				must(t, os.WriteFile(b.files.Pause, []byte(c.file), 0o600))
			}
			if code := Uninstall(t.Context(), b.options()); code != OK {
				t.Errorf("it ends with %d", code)
			}
			if b.has(c.says); c.says == "" {
				b.hasNot("pause")
			}
		})
	}
}
