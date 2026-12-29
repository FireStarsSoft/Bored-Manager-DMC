package agent

import (
	"errors"
	"net"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/read"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// fast is start with another time between rounds.
func (d *desk) fast(every time.Duration, seats ...wire.Watch) *fakeReader {
	d.link.state = link.State{Up: true}
	d.link.up <- wire.Welcome{Round: max(5*time.Second, every).Milliseconds(), Refresh: every.Milliseconds(), Answer: 20000, Watch: []wire.Watched{linux1}}
	d.link.seats(seats...)
	synctest.Wait()
	return d.readers["linux-1"]
}

func wait(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// Docker and WSL can need seconds, however short the time between two rounds is. What is due meanwhile is left out.
func TestAReaderThatTakesLongerThanARound(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		r := d.readers["linux-1"]
		r.takes = 3 * time.Second
		d.fast(100 * time.Millisecond)
		wait(12500 * time.Millisecond)
		list := said[wire.Report](d.link, wire.KindReport)
		if len(list) != 3 || r.reads != 5 {
			t.Fatalf("%d reports of %d rounds in 12.5 seconds", len(list), r.reads)
		}
		for _, rep := range list {
			if len(rep.Readings) != 1 || len(rep.Troubles) != 0 {
				t.Errorf("%+v", rep)
			}
		}
	})
}

func TestARoundEachSecond(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		r := d.fast(time.Second)
		wait(10 * time.Second)
		if d.reports(10); r.reads != 11 {
			t.Errorf("%d rounds in 10 seconds", r.reads)
		}
	})
}

// An old controller says only round_ms, and then that is the pace.
func TestWhoSaysHowOften(t *testing.T) {
	for _, c := range []struct {
		round, refresh int64
		want           int // rounds in 20 seconds, with the first one at once
	}{{5000, 0, 5}, {5000, 1000, 21}, {2000, 0, 11}, {10000, 10000, 3}, {10000, 1, 3}, {0, 0, 5}} {
		inBubble(t, func(t *testing.T, d *desk) {
			d.link.state = link.State{Up: true}
			d.link.up <- wire.Welcome{Round: c.round, Refresh: c.refresh, Answer: 20000, Watch: []wire.Watched{linux1}}
			d.link.seats()
			wait(20 * time.Second)
			if r := d.readers["linux-1"]; r.reads != c.want {
				t.Errorf("round_ms %d and refresh_ms %d: %d rounds in 20 seconds, want %d", c.round, c.refresh, r.reads, c.want)
			}
		})
	}
}

// Until the reader has seen the usual 5 seconds, it says less CPU than a container uses. A limit below that must not come from it. What
// it says of memory is right at once, and a container that grows must not wait for its limit.
func TestTheLimitsOfANewContainer(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		r := d.fast(time.Second, on1("shop", "j1"))
		wait(time.Second)
		r.round.Containers = []read.Container{{ID: id("1"), Name: "x", Job: "j1", Running: true, New: true, Measured: true}}
		wait(3 * time.Second)
		given := on1("shop", "j1").Given
		if len(r.limits) == 0 || r.limits[0].to != (view.Amount{Mem: given.Mem}) {
			t.Fatalf("while it is new: %+v", r.limits)
		}
		r.round.Containers[0].Limit.Mem = given.Mem
		n := len(r.limits)
		wait(2 * time.Second)
		if len(r.limits) != n {
			t.Errorf("while it is new, and has the limit: %+v", r.limits[n:])
		}
		said[wire.Limited](d.link, wire.KindLimited)
		r.round.Containers[0].New = false
		wait(2 * time.Second)
		if len(r.limits) != n+1 || r.limits[n].to != (view.Amount{CPU: given.CPU}) {
			t.Errorf("when it is no longer new: %+v", r.limits[n:])
		}
		if got := said[wire.Limited](d.link, wire.KindLimited); len(got) != 1 || got[0].Error != "" {
			t.Errorf("%+v", got)
		}
	})
}

// One that uses more CPU than its seat gets no CPU limit. The last line still tells that its memory limit is from here.
func TestANewContainerThatUsesMoreCPU(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		r := d.fast(time.Second, on1("shop", "j1"))
		wait(time.Second)
		given := on1("shop", "j1").Given
		r.onLimit = func() { r.round.Containers[0].Limit.Mem = given.Mem }
		r.round.Containers = []read.Container{{ID: id("1"), Name: "x", Job: "j1", Running: true, New: true, Measured: true}}
		wait(3 * time.Second)
		r.round.Containers[0].New, r.round.Containers[0].Use.CPU = false, given.CPU+1
		wait(3 * time.Second)
		got := said[wire.Limited](d.link, wire.KindLimited)
		if len(r.limits) != 1 || len(got) != 3 || got[0].Error != "" || got[1].Error == "" || got[2].Error != "" || got[2].Limit != (view.Amount{Mem: given.Mem}) {
			t.Errorf("limits %+v, said %+v", r.limits, got)
		}
	})
}

// Whatever becomes of the CPU limit, the last line tells of the memory limit that was set while the container was new.
func TestTheMemoryLimitIsToldLast(t *testing.T) {
	given := on1("shop", "j1").Given
	mem, refused := view.Amount{Mem: given.Mem}, errors.New("refused")
	for _, c := range []struct {
		name string
		late bool // Docker sets the memory limit, but answers too late
		then func(r *fakeReader)
		most int // requests for CPU
	}{
		{"CPU is refused", false, func(r *fakeReader) { r.refuse = refused }, 1},
		{"late, and CPU is refused", true, func(r *fakeReader) { r.refuse = refused }, 1},
		{"late, and it uses more CPU", true, func(r *fakeReader) { r.round.Containers[0].Use.CPU = given.CPU + 1 }, 0},
		{"late, and CPU never comes", true, func(r *fakeReader) { r.slow = time.Hour }, 99},
	} {
		t.Run(c.name, func(t *testing.T) {
			inBubble(t, func(t *testing.T, d *desk) {
				r := d.fast(time.Second, on1("shop", "j1"))
				wait(time.Second)
				if c.late {
					r.slow = time.Hour
				} else {
					r.onLimit = func() { r.round.Containers[0].Limit.Mem = given.Mem }
				}
				r.round.Containers = []read.Container{{ID: id("1"), Name: "x", Job: "j1", Running: true, New: true, Measured: true}}
				wait(3 * time.Second)
				r.slow, r.onLimit = 0, nil
				r.round.Containers[0].New, r.round.Containers[0].Limit.Mem = false, given.Mem
				n := len(r.limits)
				c.then(r)
				wait(30 * time.Second)
				got := said[wire.Limited](d.link, wire.KindLimited)
				if len(got) != 3 || got[0].Limit != mem || got[0].Error != "" || got[1].Error == "" || got[2].Limit != mem || got[2].Error != "" {
					t.Errorf("said %+v", got)
				}
				if asked := len(r.limits) - n; asked > c.most || c.most == 99 && asked < lateMost {
					t.Errorf("asked for CPU %d times", asked)
				}
			})
		})
	}
}

// A limit that the job itself sets while Docker is late is not told as one from here.
func TestTheJobSetsALimitMeanwhile(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		r := d.fast(time.Second, on1("shop", "j1"))
		wait(time.Second)
		r.slow = time.Hour
		r.round.Containers = []read.Container{{ID: id("1"), Name: "x", Job: "j1", Running: true, Measured: true}}
		wait(2 * time.Second)
		r.slow = 0
		r.round.Containers[0].Limit.Mem, r.round.Containers[0].Use.CPU = 1<<30, on1("shop", "j1").Given.CPU+1
		wait(5 * time.Second)
		if got := said[wire.Limited](d.link, wire.KindLimited); len(r.limits) != 1 || len(got) != 1 || got[0].Error == "" || got[0].Limit.Mem != 0 {
			t.Errorf("limits %+v, said %+v", r.limits, got)
		}
	})
}

// A memory limit that Docker refuses is asked for once, also while the container is new.
func TestARefusedMemoryLimit(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		r := d.fast(time.Second, on1("shop", "j1"))
		wait(time.Second)
		r.refuse = errors.New("refused")
		r.round.Containers = []read.Container{{ID: id("1"), Name: "x", Job: "j1", Running: true, New: true, Measured: true}}
		wait(4 * time.Second)
		if got := said[wire.Limited](d.link, wire.KindLimited); len(r.limits) != 1 || len(got) != 1 || got[0].Error == "" {
			t.Errorf("limits %+v, said %+v", r.limits, got)
		}
	})
}

// A job without work in sight has Docker asked every few seconds, as in slow rounds. For a look at older containers it is asked at once.
func TestHowOftenDockerIsAskedInFastRounds(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		r := d.fast(time.Second, on1("shop", "j1"))
		asked := func() (n int) {
			for _, fresh := range r.fresh {
				if fresh {
					n++
				}
			}
			r.fresh = nil
			return n
		}
		wait(19 * time.Second)
		if n := asked(); n != 4 {
			t.Errorf("asked %d times in 20 seconds", n)
		}
		wait(time.Second)
		asked()
		w := on1("shop", "j1")
		w.Look = true
		d.link.seats(w)
		wait(time.Second)
		if n := asked(); n != 1 {
			t.Error("the look did not ask Docker")
		}
	})
}

// The time for the limits, and until one is given up, stays the same as in slow rounds.
func TestSlowLimitsInFastRounds(t *testing.T) {
	one := []read.Container{{ID: id("1"), Name: "x", Job: "j1", Running: true, Measured: true}}
	t.Run("a second and a half", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			r := d.fast(time.Second, on1("shop", "j1"))
			wait(time.Second)
			r.round.Containers, r.slow = one, 1500*time.Millisecond
			wait(5 * time.Second)
			if got := said[wire.Limited](d.link, wire.KindLimited); len(got) != 1 || got[0].Error != "" {
				t.Errorf("%+v", got)
			}
		})
	})
	t.Run("never", func(t *testing.T) {
		inBubble(t, func(t *testing.T, d *desk) {
			r := d.fast(time.Second, on1("shop", "j1"))
			wait(time.Second)
			r.round.Containers, r.slow = one, time.Hour
			wait(10 * time.Second)
			if got := said[wire.Limited](d.link, wire.KindLimited); len(got) != 0 {
				t.Errorf("given up too soon: %+v", got)
			}
			wait(8 * time.Second)
			if got := said[wire.Limited](d.link, wire.KindLimited); len(got) != 1 || got[0].Error == "" {
				t.Errorf("%+v", got)
			}
		})
	})
}

// The computer is looked up about once a minute, and every report has it: also for an old controller, which skips it.
func TestTheComputerIsSaid(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		d.host = wire.Computer{Host: "box", Addresses: []string{"192.0.2.13"}}
		d.start()
		pass(1)
		d.host.Addresses = []string{"192.0.2.99"}
		pass(10)
		first := d.reports(11)
		for i, r := range first {
			if r.Computer == nil || r.Computer.Host != "box" || !slices.Equal(r.Computer.Addresses, []string{"192.0.2.13"}) {
				t.Errorf("report %d: %+v", i, r.Computer)
			}
		}
		pass(1)
		if r := d.reports(1)[0]; r.Computer.Addresses[0] != "192.0.2.99" || d.lookups != 2 {
			t.Errorf("%+v after %d looks", r.Computer, d.lookups)
		}
	})
}

// Whether direct connections are on is asked anew for every report: somebody may turn them on or off while the agent works.
func TestDirectIsSaid(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		d.start()
		for i, on := range []bool{false, true, true, false} {
			d.direct = on
			pass(1)
			if r := d.reports(1)[0]; r.Direct != on {
				t.Errorf("report %d: %+v, want direct %v", i+1, r, on)
			}
		}
	})
}

func TestWhichAddressesCount(t *testing.T) {
	for text, want := range map[string]string{
		"192.0.2.13/24": "192.0.2.13", "127.0.0.1/8": "", "169.254.3.4/16": "", "2001:db8::1/64": "", "fe80::1/64": "", "0.0.0.0/0": "",
	} {
		ip, n, err := net.ParseCIDR(text)
		if err != nil {
			t.Fatal(err)
		}
		if got := reachable(&net.IPNet{IP: ip, Mask: n.Mask}); got != want {
			t.Errorf("%s gives %q", text, got)
		}
	}
	for name, want := range map[string]bool{
		"docker0": true, "docker_gwbridge": true, "br-0a1b2c3d4e5f": true, "veth12ab": true, "virbr0": true, "virbr0-nic": true, "vEthernet (WSL)": true,
		"eth0": false, "enp3s0": false, "br0": false, "Ethernet": false, "wlan0": false,
	} {
		if bridge(name) != want {
			t.Errorf("%s: %v", name, !want)
		}
	}
	if c := computer(); c.Host == "" || c.Addresses == nil || len(c.Addresses) > wire.MostAddresses {
		t.Errorf("%+v", c)
	}
}

// The ping is the time of a report and its answer without the part in which the controller had it. The next report says it.
func TestThePingIsSaid(t *testing.T) {
	inBubble(t, func(t *testing.T, d *desk) {
		took := int64(30_000)
		d.link.slow = 32 * time.Millisecond
		d.link.answer = func(string, any) (wire.Answer, error) { return wire.Answer{Took: took}, nil }
		d.start()
		wait(time.Second) // so that every answer has come when the test looks
		pass(3)
		pings := func(n int) (out []int64) {
			for _, r := range d.reports(n) {
				out = append(out, r.Ping)
			}
			return out
		}
		if got := pings(3); !slices.Equal(got, []int64{0, 2000, 2000}) {
			t.Errorf("%v", got)
		}
		took = 40_000 // a clock that is wrong: never less than nothing
		pass(2)
		if got := pings(2); !slices.Equal(got, []int64{2000, 1}) {
			t.Errorf("longer than the whole: %v", got)
		}
		took = 0
		pass(2)
		if got := pings(2); !slices.Equal(got, []int64{1, 0}) {
			t.Errorf("an old controller: %v", got)
		}
		took = 30_000
		pass(2)
		d.link.connect(linux1)
		d.link.seats()
		pass(1)
		if got := pings(3); !slices.Equal(got, []int64{0, 2000, 0}) {
			t.Errorf("a new connection: %v", got)
		}
		d.link.slow = time.Minute // no answer comes in time
		pass(5)
		d.link.slow = 32 * time.Millisecond
		pass(5)
		var got []int64
		for _, r := range said[wire.Report](d.link, wire.KindReport) {
			got = append(got, r.Ping)
		}
		if len(got) < 2 || got[0] != 0 || got[1] != 2000 {
			t.Errorf("after a report without an answer: %v", got)
		}
	})
}
