package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

var windows = []wire.Watched{{Name: "win-1", Kind: view.KindWindows}, {Name: "win-1/wsl", Kind: view.KindWSL, Docker: true}}

func TestOneReportForAllMachines(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		w := on1("demo", "j1")
		w.Machine = "win-1/wsl"
		d.readers["win-1/wsl"].round.Containers = []read.Container{{ID: id("1"), Name: "x", Job: "j1", Running: true, Measured: true, Limit: view.Amount{CPU: 1, Mem: 1}}}
		d.link.connect(windows...)
		d.link.seats(w)
		d.settle()
		d.reports(0) // the first round is only the base for CPU
		d.pass(3)
		for _, r := range d.reports(3) {
			if len(r.Readings) != 2 || r.Readings[0].Machine != "win-1" || r.Readings[1].Machine != "win-1/wsl" {
				t.Fatalf("readings: %+v", r.Readings)
			}
			if r.Readings[0].Docker != "" || r.Readings[1].Docker != "docker" {
				t.Errorf("Docker belongs only to the inner machine: %+v", r.Readings)
			}
			if len(r.Works) != 1 || r.Works[0].ID != "j1" || r.Strays == nil {
				t.Errorf("works %+v, strays %+v", r.Works, r.Strays)
			}
		}
	})
}

// Somebody at this computer sees the jobs at once, and a report only when the controller has used it.
func TestShow(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		code := 2
		d.link.answer = func(string, any) (wire.Answer, error) { return wire.Answer{Code: code, Took: 1, Reason: "no"}, nil }
		began := time.Now()
		d.start(on1("demo", "j1"))
		if len(d.shown) != 1 || len(d.shown[0].Seats) != 1 || d.shown[0].Seats[0].ID != "j1" || d.shown[0].Report != nil {
			t.Fatalf("after the seats: %+v", d.shown)
		}
		d.pass(1)
		if s := d.shown[len(d.shown)-1]; len(d.shown) != 2 || s.Refused != "no" || s.Report != nil || !s.Used.IsZero() || len(s.Seats) != 1 {
			t.Fatalf("after a report that was refused: %+v", s)
		}
		code = 0
		d.pass(1)
		if s := d.shown[len(d.shown)-1]; s.Refused != "" || s.Report == nil || s.Report.Readings[0].Machine != "linux-1" || s.Used.Sub(began) != 10*time.Second || s.Ping <= 0 {
			t.Errorf("after one that was used: %+v", s)
		}
		d.link.seats()
		d.settle()
		if s := d.shown[len(d.shown)-1]; len(s.Seats) != 0 || s.Report == nil {
			t.Errorf("after the job: %+v", s)
		}
	})
}

func TestWhatCannotBeRead(t *testing.T) {
	broken := errors.New("broken")
	for _, c := range []struct {
		what     string
		set      func(wsl *fakeReader)
		readings int
		trouble  string
		off      []string
	}{
		{"an error", func(r *fakeReader) { r.err = broken }, 1, "cannot be read: broken", nil},
		{"off", func(r *fakeReader) { r.err = read.ErrOff }, 1, "", []string{"win-1/wsl"}},
		{"begins anew", func(r *fakeReader) { r.err = read.ErrFirst }, 1, "", nil},
		{"no Docker", func(r *fakeReader) { r.round.NoDocker = broken }, 1, "Docker does not answer: broken", nil},
		{"all right", func(r *fakeReader) {}, 2, "", nil},
	} {
		t.Run(c.what, func(t *testing.T) {
			inBubble(t, func(t *testing.T, d *desk) {
				d.readers["win-1/wsl"].round.Units = []read.Unit{{Name: "dmc-x.service"}}
				c.set(d.readers["win-1/wsl"])
				d.link.connect(windows...)
				d.link.seats()
				d.pass(1)
				r := d.reports(1)[0]
				trouble := ""
				if len(r.Troubles) == 1 && r.Troubles[0].Machine == "win-1/wsl" {
					trouble = r.Troubles[0].Reason
				}
				if len(r.Readings) != c.readings || trouble != c.trouble || !slices.Equal(r.NotRunning, c.off) || len(r.Strays) != c.readings-1 {
					t.Errorf("%+v", r)
				}
			})
		})
	}
	t.Run("no Docker where no runner needs it", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			d.readers["linux-1"].round.NoDocker = broken
			d.link.connect(wire.Watched{Name: "linux-1", Kind: view.KindLinux})
			d.link.seats()
			d.pass(1)
			if r := d.reports(1)[0]; len(r.Readings) != 1 || len(r.Troubles) != 0 {
				t.Errorf("%+v", r)
			}
		})
	})
	// It is a trouble where it has answered before, whatever the labels of the runners say: a job may have its containers there.
	t.Run("no Docker any more", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			unlabelled := wire.Watched{Name: "linux-1", Kind: view.KindLinux}
			r := d.readers["linux-1"]
			d.link.connect(unlabelled)
			d.link.seats(on1("shop", "j1"))
			d.pass(1)
			d.reports(1)
			r.round.NoDocker = broken
			d.pass(1)
			unlabelled.Temp = true // the controller wants it read in another way: the agent still knows
			r.reads = 0
			d.link.connect(unlabelled)
			d.link.seats(on1("shop", "j1"))
			d.pass(1)
			for _, r := range d.reports(2) {
				if len(r.Readings) != 0 || len(r.Troubles) != 1 || r.Troubles[0].Reason != "Docker does not answer: broken. If it is gone from this machine for good, start the agent again" {
					t.Errorf("%+v", r)
				}
			}
			r.round.NoDocker = nil
			d.pass(1)
			if r := d.reports(1)[0]; len(r.Readings) != 1 || len(r.Troubles) != 0 {
				t.Errorf("%+v", r)
			}
		})
	})
	t.Run("no reader", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			d.open = broken
			d.start()
			d.pass(2)
			if r := d.reports(3)[2]; len(r.Troubles) != 1 || len(d.logs) != 1 {
				t.Errorf("%+v, log %q", r, d.logs)
			}
			d.open = nil
			d.pass(2) // the first round of the new reader has nothing to say
			if r := d.reports(1)[0]; len(r.Readings) != 1 || len(r.Troubles) != 0 {
				t.Errorf("%+v", r)
			}
		})
	})
}

// While nothing is seen of a job, its container may have its cgroup where nobody looks. Then only Docker shows it.
func TestDockerIsAskedWhileAJobShowsNoWork(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		r := d.start()
		asked := func(what string, rounds int, want ...bool) {
			t.Helper()
			r.fresh = nil
			d.pass(rounds)
			if !slices.Equal(r.fresh, want) {
				t.Errorf("%s: %v, want %v", what, r.fresh, want)
			}
		}
		asked("no seat", 2, false, false)
		d.link.seats(on1("shop", "j1"), on1("chat", "j2"))
		work := func(job string) read.Container {
			return read.Container{ID: id(job[1:]), Name: job, Job: job, Running: true}
		}
		asked("both without work", 2, true, true)
		r.round.Containers = []read.Container{work("j1")}
		asked("one without work", 2, true, true)
		r.round.Containers = []read.Container{work("j1"), work("j2")}
		asked("both begin", 3, true, false, false)
		d.link.seats(on1("shop", "j1"), on1("chat", "j2"))
		asked("the same seats again", 1, false)
		look := on1("shop", "j1")
		look.Look = true
		d.link.seats(look, on1("chat", "j2"))
		asked("the controller asks to look", 2, true, false)
		r.round.Containers = []read.Container{work("j1")}
		asked("the second round without work asks", 3, false, true, true)
		d.link.seats(on1("shop", "j1"))
		asked("that seat has ended", 2, false, false)
	})
}

// One computer has one machine of each kind, whatever a controller says.
func TestOneMachineOfEachKind(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		again := d.readers["win-1/wsl"]
		d.readers["linux-1"], d.readers["other"] = again, again
		d.link.connect(windows[0], windows[1], wire.Watched{Name: "other", Kind: view.KindWSL}, wire.Watched{Name: "win-1", Kind: view.KindWindows, Temp: true})
		d.link.seats()
		d.pass(1)
		if r := d.reports(1)[0]; len(r.Readings) != 2 || len(r.Troubles) != 0 || r.Readings[1].Machine != "win-1/wsl" || again.reads != 2 {
			t.Errorf("%d rounds of the second kind, %+v", again.reads, r)
		}
		if len(d.logs) != 1 || !strings.Contains(d.logs[0], "win-1 is not") {
			t.Errorf("log %q", d.logs)
		}
	})
}

// The cgroup of a container that was killed is gone, and the count with it. Docker still knows, unless the container is gone too.
func TestKilledForMemory(t *testing.T) {
	runs := func(n, job string, oom int64) read.Container {
		return read.Container{ID: id(n), Name: "c" + n, Job: job, Running: true, Measured: true, OOM: oom, Limit: view.Amount{CPU: 1, Mem: 1}}
	}
	stopped := func(n, job string) read.Container { return read.Container{ID: id(n), Name: "c" + n, Job: job} }
	kills := func(d *desk, rounds int) (list []string) {
		d.t.Helper()
		for i, r := range d.reports(rounds) {
			for _, w := range r.Works {
				for _, p := range w.Parts {
					if p.OOM > 0 {
						list = append(list, fmt.Sprintf("%d: %s %s %d", i, w.ID, p.Name, p.OOM))
					}
				}
			}
		}
		return list
	}
	begin := func(d *desk) *fakeReader {
		r := d.start(on1("shop", "j1"), on1("chat", "j2"))
		r.killed = map[string]bool{id("1"): true, id("2"): true, id("4"): true, id("5"): true}
		r.round.Containers = []read.Container{runs("1", "j1", 0), runs("2", "j1", 3), runs("3", "j1", 0), runs("4", "", 0), runs("6", "j2", 0)}
		d.pass(1)
		d.reports(1)
		r.round.Containers = []read.Container{stopped("1", "j1"), stopped("2", "j1"), stopped("3", "j1"), stopped("4", ""), stopped("5", "j1"), runs("6", "j2", 0)}
		return r
	}
	t.Run("once", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			r := begin(d)
			d.pass(4)
			// Not that of nobody, and not the one that was never seen to run.
			if want := []string{id("1"), id("2"), id("3")}; !slices.Equal(r.why, want) {
				t.Errorf("asked about %q", r.why)
			}
			// c2 was counted while it ran: the same number again adds nothing on the controller.
			if got := kills(d, 4); !slices.Equal(got, []string{"1: j1 c1 1", "1: j1 c2 3"}) {
				t.Errorf("%q", got)
			}
		})
	})
	t.Run("again until it has arrived", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			begin(d)
			d.pass(1)
			d.link.answer = func(string, any) (wire.Answer, error) { return wire.Answer{Code: 69}, nil }
			d.pass(2)
			d.link.answer = func(string, any) (wire.Answer, error) { return wire.Answer{}, link.ErrCut }
			d.pass(1)
			d.link.answer = nil
			d.pass(2)
			if got := kills(d, 6); len(got) != 8 || got[7] != "4: j1 c2 3" {
				t.Errorf("%q", got)
			}
		})
	})
	t.Run("without a connection", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			begin(d)
			d.link.connect(linux1) // and its seats come later
			d.pass(2)
			d.link.seats(on1("shop", "j1"), on1("chat", "j2"))
			d.pass(2)
			if got := kills(d, 2); !slices.Equal(got, []string{"0: j1 c1 1", "0: j1 c2 3"}) {
				t.Errorf("%q", got)
			}
		})
	})
	t.Run("the seat has ended", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			begin(d)
			d.pass(1)
			d.link.seats(on1("chat", "j2"))
			d.pass(1)
			d.link.seats(on1("shop", "j1"), on1("chat", "j2"))
			d.pass(1)
			if got := kills(d, 3); got != nil {
				t.Errorf("%q", got)
			}
		})
	})
}

func TestLook(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		w := on1("shop", "j1")
		w.Containers, w.Compose, w.Look = []string{"shop-db"}, "shop-e2e", true
		r := d.start()
		d.pass(1)
		r.round.Containers = []read.Container{
			{ID: id("1"), Name: "shop-db"}, // stopped
			{ID: id("2"), Name: "x", Compose: "shop-e2e", Running: true, Measured: true},
			{ID: id("3"), Name: "other", Running: true, Measured: true},
		}
		d.link.answer = func(kind string, _ any) (wire.Answer, error) {
			if kind == wire.KindSeen {
				return wire.Answer{Code: 69}, nil // it could not be stored
			}
			return wire.Answer{}, nil
		}
		d.link.seats(w)
		d.pass(2)
		want := wire.Seen{ID: "j1", Containers: []string{id("1"), id("2")}}
		if got := said[wire.Seen](d.link, wire.KindSeen); !reflect.DeepEqual(got, []wire.Seen{want, want}) {
			t.Errorf("not stored, so it is said again: %+v", got)
		}
		d.link.answer = nil
		d.pass(3)
		if got := said[wire.Seen](d.link, wire.KindSeen); len(got) != 1 {
			t.Errorf("stored, so it is said no more: %+v", got)
		}

		// The controller has restarted and has lost the answer, and the job has begun. Its container is not older than the seat.
		r.round.Containers = append(r.round.Containers, read.Container{ID: id("4"), Name: "shop-db", Running: true, Measured: true})
		d.link.connect(linux1)
		d.link.seats(w)
		d.pass(1)
		if got := said[wire.Seen](d.link, wire.KindSeen); !reflect.DeepEqual(got, []wire.Seen{want}) {
			t.Errorf("the first look counts: %+v", got)
		}
		if len(r.limits) != 0 {
			t.Errorf("limits before the controller knows: %+v", r.limits)
		}
		w.Look, w.Old = false, nil // even when it forgets the old ones
		d.link.seats(w)
		d.pass(1)
		if len(r.limits) != 1 || r.limits[0].id != id("4") {
			t.Errorf("only the new container is limited: %+v", r.limits)
		}
	})
	t.Run("asked while a round goes on", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			w := on1("shop", "j1")
			w.Compose, w.Look = "shop-e2e", true
			r := d.start()
			r.during = func() { r.during = nil; d.link.seats(w) }
			d.pass(1)
			if got := said[wire.Seen](d.link, wire.KindSeen); len(got) != 0 {
				t.Errorf("that round did not ask Docker for the stopped ones: %+v", got)
			}
			d.pass(1)
			if got := said[wire.Seen](d.link, wire.KindSeen); len(got) != 1 {
				t.Errorf("the next one did: %+v", got)
			}
		})
	})
	t.Run("no container", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			w := on1("shop", "j1")
			w.Compose, w.Look = "shop-e2e", true
			d.readers["linux-1"].round.NoDocker = errors.New("away")
			d.start(w)
			d.pass(2)
			if got := said[wire.Seen](d.link, wire.KindSeen); len(got) != 0 {
				t.Errorf("without Docker nothing is known: %+v", got)
			}
			d.readers["linux-1"].round.NoDocker = nil
			d.pass(1)
			if got := said[wire.Seen](d.link, wire.KindSeen); len(got) != 1 || got[0].Containers == nil {
				t.Errorf("an empty list, not null: %+v", got)
			}
		})
	})
}

func TestConnection(t *testing.T) {
	t.Run("nothing is said before the seats are known", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			d.link.connect(linux1)
			d.pass(3)
			d.reports(0)
			d.link.seats()
			d.pass(1)
			d.reports(1)
			d.link.connect(linux1)
			d.pass(3)
			d.reports(0)
		})
	})
	t.Run("the seats of a new connection count, whichever is taken first", func(t *testing.T) {
		for range 20 {
			inBubble(t, func(t *testing.T, d *desk) {
				d.start()
				d.link.connect(linux1)
				d.link.seats()
				d.pass(1)
				d.reports(1)
			})
		}
	})
	t.Run("without one it reads on and keeps no old reports", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			r := d.start()
			d.pass(1)
			d.reports(1)
			d.link.state.Up = false
			before := r.reads
			d.pass(10)
			if r.reads != before+10 {
				t.Errorf("%d rounds", r.reads-before)
			}
			d.reports(0)
			d.link.connect(linux1)
			d.link.seats()
			d.pass(1)
			d.reports(1)
		})
	})
	t.Run("a slow answer does not stop the readings", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			r := d.start()
			d.link.slow = 12 * time.Second
			before := r.reads
			d.pass(6)
			if r.reads != before+6 {
				t.Errorf("%d rounds", r.reads-before)
			}
			d.reports(1) // sent after 5, arrived after 17; the next one sent after 20
		})
	})
	t.Run("a refused report is logged once", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			d.start()
			d.link.answer = func(string, any) (wire.Answer, error) { return wire.Answer{Code: 2, Reason: "duplicate kernel"}, nil }
			d.pass(4)
			if len(d.logs) != 1 || !strings.Contains(d.logs[0], "duplicate kernel") {
				t.Errorf("%q", d.logs)
			}
		})
	})
	t.Run("a machine that is no longer watched", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			d.link.connect(windows...)
			d.link.seats()
			d.pass(1)
			d.reports(1)
			d.link.connect(windows[0])
			d.link.seats()
			d.pass(1)
			if r := d.reports(1)[0]; len(r.Readings) != 1 || !d.readers["win-1/wsl"].closed || d.readers["win-1"].closed {
				t.Errorf("%+v", r)
			}
			d.link.connect(windows...)
			d.link.seats()
			d.pass(1)
			d.reports(2)                         // a new machine begins with a round at once
			d.readers["win-1"].during = func() { // the change comes while a round goes on
				d.readers["win-1"].during = nil
				d.link.connect(windows[0])
				d.link.seats()
			}
			d.pass(1)
			if r := d.reports(1)[0]; len(r.Readings) != 1 {
				t.Errorf("%+v", r)
			}
		})
	})
}

func TestEnd(t *testing.T) {
	bye := func(d *desk) { d.link.state = link.State{Err: link.ErrBye} }
	for _, c := range []struct {
		what string
		do   func(d *desk)
		want error
	}{
		{"asked to stop", func(d *desk) { d.stop() }, nil},
		{"asked to stop while it sends", func(d *desk) { d.link.slow = time.Hour; d.pass(1); d.stop() }, nil},
		{"the answer is bye", func(d *desk) {
			d.link.answer = func(string, any) (wire.Answer, error) { return wire.Answer{}, link.ErrBye }
		}, link.ErrBye},
		{"the link has given up", bye, link.ErrBye},
		{"the link is closed", func(d *desk) { bye(d); close(d.link.lines) }, link.ErrBye},
		{"replaced", func(d *desk) { d.link.say(wire.KindBye, wire.Bye{Reason: "replaced"}) }, link.ErrBye},
	} {
		t.Run(c.what, func(t *testing.T) {
			inBubble(t, func(t *testing.T, d *desk) {
				r := d.start()
				c.do(d)
				d.pass(1)
				select {
				case err := <-d.end:
					if !errors.Is(err, c.want) || !r.closed {
						t.Errorf("%v, reader closed: %v", err, r.closed)
					}
				default:
					t.Error("it still runs")
				}
			})
		})
	}
	t.Run("not by a controller that restarts", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			d.start()
			d.link.say(wire.KindBye, wire.Bye{Again: true, Reason: "the controller restarts"})
			d.pass(1)
			d.reports(1)
		})
	})
	t.Run("a reader that hangs is not waited for", func(t *testing.T) {
		m := machine{reader: hangs{}}
		synctest.Test(t, func(t *testing.T) {
			begin := time.Now()
			_, err := m.read(t.Context(), nil, 5*time.Second, false)
			if took := time.Since(begin); !errors.Is(err, context.DeadlineExceeded) || took != 5*time.Second {
				t.Errorf("%v after %s", err, took)
			}
		})
	})
}

type hangs struct{ read.Reader }

func (hangs) Read(ctx context.Context, _ bool) (read.Round, error) {
	<-ctx.Done()
	return read.Round{}, ctx.Err()
}

// A report has the drives without the places where they are, and only of a machine whose reader lists them. The size of its one disk it has
// only without them.
func TestTheDrivesOfAReport(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		r := d.readers["win-1"]
		r.round.Disk, r.round.DiskSize = 7, 9
		d.readers["win-1/wsl"].round.Disk, d.readers["win-1/wsl"].round.DiskSize = 5, 6
		r.round.Drives = []read.Seen{{Drive: read.Drive{Name: "d", Folder: "/secret/d", Kind: "nvme", Home: true}, Size: 9, Free: 7}, {Drive: read.Drive{Name: "e", Folder: "/secret/e"}, Gone: "no /secret/e"},
			{Drive: read.Drive{Name: "f", Folder: "/secret/f", Kind: "hdd"}, Size: 9, Free: 0}}
		d.link.connect(windows...)
		d.link.seats()
		d.pass(1)
		got, err := json.Marshal(d.reports(1)[0].Readings)
		if err != nil {
			t.Fatal(err)
		}
		const drives = `"disk_free_bytes":7,"drives":[{"name":"d","kind":"nvme","size_bytes":9,"free_bytes":7},{"name":"e","gone":true},{"name":"f","kind":"hdd","size_bytes":9,"free_bytes":0}]}`
		if !strings.Contains(string(got), drives) || strings.Contains(string(got), "secret") || strings.Count(string(got), "drives") != 1 ||
			!strings.Contains(string(got), `"disk_free_bytes":5,"disk_size_bytes":6}`) {
			t.Errorf("%s", got)
		}
	})
}
