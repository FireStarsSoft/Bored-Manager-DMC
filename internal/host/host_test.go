package host

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"runtime"
	"strings"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/read"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

func TestTheReaderHasToFitTheSystem(t *testing.T) {
	open := opener(func() conf.Agent { return conf.Agent{Distro: "docker-desktop"} }, nil, nil, nil)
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

// The name alone tells the agent of a computer from one of a test, which shows no icon.
func TestUsual(t *testing.T) {
	name := agentName
	defer func() { agentName = name }()
	for name, want := range map[string]bool{`Global\dmc-agent`: true, `Local\dmc-test-1`: false} {
		if agentName = name; Usual() != want {
			t.Errorf("%s is the usual one: %v", name, !want)
		}
	}
}

// An agent through SSH has one disk and says no list. An empty list is not the same as none.
func TestWhatIsReadOfThisComputer(t *testing.T) {
	c := conf.Agent{Disk: "/data"}
	if o := options(func() conf.Agent { return c }, func([]read.Seen) {}, &read.Mounts{}); o.Drives != nil || o.Saw != nil || o.Disk != "/data" {
		t.Errorf("one disk: %+v", o)
	}
	c = conf.Agent{Drives: []conf.Drive{}}
	o := options(func() conf.Agent { return c }, nil, nil)
	if o.Drives == nil || len(o.Drives()) != 0 {
		t.Fatalf("entries that cannot be used: %+v", o)
	}
	c.Drives = append(c.Drives, conf.Drive{Name: "d", Folder: "/d", Kind: "ssd", Home: true})
	if list := o.Drives(); len(list) != 1 || list[0] != (read.Drive{Name: "d", Folder: "/d", Kind: "ssd", Home: true}) {
		t.Errorf("one more: %+v", list)
	}
}

func TestTheAgentTellsItsVersion(t *testing.T) {
	was := Version
	defer func() { Version = was }()
	Version = "9.9.9"
	ctx, stop := context.WithCancel(t.Context())
	here, there := net.Pipe()
	ended := make(chan error)
	go func() {
		ended <- Run(ctx, "linux-1", conf.Agent{}, func(context.Context) (io.ReadWriteCloser, error) { return there, nil }, func(string) {})
	}()
	line, err := bufio.NewReader(here).ReadString('\n')
	stop()
	here.Close()
	<-ended
	if err != nil || !strings.Contains(line, `"version":"9.9.9","machine":"linux-1"`) {
		t.Errorf("its first line is %q, %v", line, err)
	}
}

// one is a reader of one distribution.
type one struct {
	read.Reader
	distro string
	closed *[]string
}

func (o *one) Read(context.Context, bool) (read.Round, error) { return read.Round{Boot: o.distro}, nil }
func (o *one) Close() error                                   { *o.closed = append(*o.closed, o.distro); return nil }

func TestTheReaderFollowsTheDistribution(t *testing.T) {
	now, closed := "a", []string{}
	r, err := follow(func() string { return now }, func(distro string) (read.Reader, error) {
		if distro == "" {
			return nil, errors.New("no name")
		}
		return &one{distro: distro, closed: &closed}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ now, reads, closed string }{{"a", "a", ""}, {"b", "b", "a"}, {"b", "b", "a"}, {"", "", "a b"}, {"b", "b", "a b"}, {"c", "c", "a b b"}} {
		now = c.now
		got, err := r.Read(t.Context(), false)
		if (err != nil) != (c.reads == "") || got.Boot != c.reads || strings.Join(closed, " ") != c.closed {
			t.Errorf("%q: %q, %v, closed %q", c.now, got.Boot, err, closed)
		}
	}
	if r.Close(); strings.Join(closed, " ") != "a b b c" {
		t.Errorf("closed %q", closed)
	}
}
