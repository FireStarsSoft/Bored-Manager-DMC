package cli

import (
	"bufio"
	"context"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

func TestTheReaderHasToFitTheSystem(t *testing.T) {
	open := opener(conf.Agent{Distro: "docker-desktop"})
	r, err := open(wire.Watched{Name: "here", Kind: runtime.GOOS})
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	other := view.KindWindows
	if runtime.GOOS == other {
		other = view.KindLinux
	}
	if _, err := open(wire.Watched{Name: "linux-1", Kind: other}); err == nil || !strings.Contains(err.Error(), "linux-1 is configured as "+other) {
		t.Errorf("a machine of another kind: %v", err)
	}
	if runtime.GOOS != "windows" {
		if _, err := open(wire.Watched{Name: "wsl", Kind: view.KindWSL}); err == nil {
			t.Error("WSL is measured from Windows only")
		}
	}
}

func TestNoAgentInWSL(t *testing.T) {
	if !read.InWSL() {
		t.Skip("this is not WSL")
	}
	if _, errs, code := main("agent"); code != 2 || !strings.Contains(errs, "no agent runs inside WSL") {
		t.Errorf("code %d, %q", code, errs)
	}
}

func TestTheWayInside(t *testing.T) {
	got := make(chan string, 1)
	ends, stop := context.WithCancel(context.Background())
	dial := inside(ends, func(rw io.ReadWriteCloser) {
		go func() {
			line, _ := bufio.NewReader(rw).ReadString('\n')
			got <- line
		}()
	})
	c, err := dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.WriteString(c, "hello\n")
	if line := <-got; line != "hello\n" {
		t.Errorf("the controller hears %q", line)
	}
	stop()
	if _, err := dial(context.Background()); err == nil {
		t.Error("a controller that stops gets another connection")
	}
}

func TestTheSourceOfTheScreen(t *testing.T) {
	_, a := example(t, "job.json")
	l := with(t, says(pack(a)))
	s := source{l}
	if got, err := s.Overview(context.Background()); err != nil || len(got.Machines) != len(a.Machines) {
		t.Errorf("the overview: %v", err)
	}
	if got, err := s.Job(context.Background(), "j143"); err != nil || got.Job == nil {
		t.Errorf("a job: %v", err)
	}
	if want := `read {"what":"queue"} read {"what":"job","id":"j143"}`; strings.Join(l.asked, " ") != want {
		t.Errorf("asked %q, want %q", l.asked, want)
	}
	l.answer = says(wire.Answer{Code: 4, Reason: "there is no job j143"})
	if _, err := s.Job(context.Background(), "j143"); err == nil || err.Error() != "there is no job j143" {
		t.Errorf("no job: %v", err)
	}
	l.answer = func(string, []byte) (wire.Answer, error) { return wire.Answer{}, link.ErrAway }
	if _, err := s.Overview(context.Background()); err == nil {
		t.Error("nothing is said without an answer")
	}
}
