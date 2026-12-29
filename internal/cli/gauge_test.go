package cli

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// paced is a line with a speed, as seen from over there: 200 Mbit/s to it and 100 Mbit/s back. A bare pipe has none. It lets all that is counted
// through in some 7 ms, and the clock of Windows can stand still for longer than that.
type paced struct{ io.ReadWriter }

const pacedTo, pacedBack = 40, 80 // ns for each byte

func (p paced) Read(b []byte) (int, error) {
	n, err := p.ReadWriter.Read(b)
	time.Sleep(time.Duration(n) * pacedTo)
	return n, err
}

func (p paced) Write(b []byte) (int, error) {
	time.Sleep(time.Duration(len(b)) * pacedBack)
	return p.ReadWriter.Write(b)
}

// measuring is a computer with the command gauge at the end of each way that is not broken. why: it does not measure.
func measuring(t *testing.T, direct, fast bool, why string) *tries {
	w := newTries(t, direct, fast)
	var over sync.WaitGroup // synctest wants that nobody over there is still at work at the end
	t.Cleanup(over.Wait)
	jobs := w.open
	w.ways.open = func(ctx context.Context, with link.With) (io.ReadWriteCloser, error) {
		if with.Command == "" {
			return jobs(ctx, with)
		}
		if with.Command != "the command" {
			t.Errorf("it starts %q", with.Command)
		}
		name := w.name(with)
		w.all = append(w.all, name)
		if err := w.wrong[name]; err != nil {
			return nil, err
		}
		here, there := net.Pipe()
		w.conns = append(w.conns, here, there)
		switch {
		case w.silent[name]:
		case w.ends[name]:
			there.Close()
		default:
			line := paced{there}
			over.Go(func() { link.GaugeHere(context.Background(), line, line, "9.9.9", why) })
		}
		return here, nil
	}
	return w
}

// refused is a connection whose ssh has ended and has said why.
type refused struct {
	io.ReadWriteCloser
	why error
}

func (r refused) Close() error { r.ReadWriteCloser.Close(); return r.why }

// refuses lets the ssh of a way end with these words.
func (w *tries) refuses(name, why string) {
	w.ends[name] = true
	open := w.ways.open
	w.ways.open = func(ctx context.Context, with link.With) (io.ReadWriteCloser, error) {
		conn, err := open(ctx, with)
		if err == nil && w.name(with) == name {
			conn = refused{conn, errors.New(why)}
		}
		return conn, err
	}
}

// The way that is measured is the one that the job takes then, and what was tried in vain is said once. The time is that of synctest, so the
// speeds are those of the line, however busy this computer is.
func TestTheWayThatIsMeasured(t *testing.T) {
	const looked = "ask win-2, look 192.0.2.7:7444, "
	broken := errors.New("broken")
	for name, c := range map[string]struct {
		direct, fast bool
		change       func(w *tries)
		tried, job   string
		says         string // part of what is said with the measurement
	}{
		"the usual one":  {tried: "usual ssh", job: "usual"},
		"direct":         {direct: true, tried: looked + "usual ssh direct", job: looked + "usual ssh direct"},
		"direct, fast":   {direct: true, fast: true, tried: looked + "fast direct", job: looked + "fast direct"},
		"past dmc":       {fast: true, tried: "fast past dmc", job: "fast past dmc"},
		"no direct one":  {direct: true, fast: true, change: func(w *tries) { w.no = broken }, tried: "ask win-2, fast past dmc", job: "fast past dmc", says: "no direct connection to win-2"},
		"nothing better": {direct: true, fast: true, change: func(w *tries) { w.no, w.ends["fast past dmc"] = broken, true }, tried: "ask win-2, fast past dmc, usual ssh", job: "usual", says: "the ssh for jobs in client.toml does not get to win-2"},
		// Why it does not get there is said as without a measurement.
		"no right directly": {direct: true, change: func(w *tries) { w.refuses("usual ssh direct", "Permission denied (publickey).") }, tried: looked + "usual ssh direct, usual ssh", job: "usual",
			says: "no direct connection to win-2, so the data goes through the controller: Permission denied (publickey)."},
		"no right with the other ssh": {fast: true, change: func(w *tries) { w.refuses("fast past dmc", "Host key verification failed.") }, tried: "fast past dmc, usual ssh", job: "usual",
			says: "the usual one takes its place: Host key verification failed."},
		"the other ssh does not start": {fast: true, change: func(w *tries) { w.wrong["fast past dmc"] = errors.New("no memory") }, tried: "fast past dmc, usual ssh", job: "usual",
			says: "the usual one takes its place: no memory"},
		"it ends without a word": {fast: true, change: func(w *tries) { w.ends["fast past dmc"] = true }, tried: "fast past dmc, usual ssh", job: "usual",
			says: "the usual one takes its place: ssh does not get there"},
	} {
		synctest.Test(t, func(t *testing.T) {
			w := measuring(t, c.direct, c.fast, "")
			if c.change != nil {
				c.change(w)
			}
			b, err := w.gauge(t.Context(), "the command")
			near := func(got, perByte int64) bool { want := 8e9 / perByte; return got > want*95/100 && got < want*105/100 }
			if err != nil || !near(b.To.Rate().Bits, pacedTo) || !near(b.Back.Rate().Bits, pacedBack) {
				t.Errorf("%s: %+v, %v", name, b, err)
			}
			if got := strings.Join(w.all, ", "); got != c.tried {
				t.Errorf("%s: measured over %s, want %s", name, got, c.tried)
			}
			if said := strings.Join(w.notes, "\n"); !strings.Contains(said, c.says) || (c.says == "") != (said == "") {
				t.Errorf("%s: it says %q", name, said)
			}
			if got, said := w.goes(); got != c.job || said != "" {
				t.Errorf("%s: the job goes over %s, want %s, and says %q", name, got, c.job, said)
			}
		})
	}
}

// Whatever goes wrong, the job tries all its ways, as if nothing had been.
func TestAWayThatIsNotMeasured(t *testing.T) {
	const looked = "ask win-2, look 192.0.2.7:7444, "
	for name, c := range map[string]struct {
		why    string
		change func(w *tries)
		within time.Duration
		tried  string
		want   string
	}{
		"it says no":      {why: "speed_gb_per_day is 0", tried: looked + "fast direct", want: "speed_gb_per_day is 0"},
		"nothing answers": {change: func(w *tries) { w.silent["fast direct"] = true }, within: 200 * time.Millisecond, tried: looked + "fast direct", want: "it took too long"},
		"nobody gets in": {change: func(w *tries) {
			for _, way := range []string{"fast direct", "usual ssh direct", "fast past dmc", "usual ssh"} {
				w.ends[way] = true
			}
		}, want: "ssh does not get there"},
		"nobody gets in, and each says why": {change: func(w *tries) {
			for _, way := range []string{"fast direct", "usual ssh direct", "fast past dmc", "usual ssh"} {
				w.refuses(way, "Permission denied (publickey).")
			}
		}, want: "ssh does not get there"},
		"no ssh starts": {change: func(w *tries) {
			for _, way := range []string{"fast direct", "usual ssh direct", "fast past dmc", "usual ssh"} {
				w.wrong[way] = errors.New("no memory")
			}
		}, want: "ssh does not get there"},
	} {
		w := measuring(t, true, true, c.why)
		if c.change != nil {
			c.change(w)
		}
		ctx, stop := context.WithTimeout(t.Context(), cmp.Or(c.within, time.Minute))
		if _, err := w.gauge(ctx, "the command"); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
		stop()
		if got := strings.Join(w.all, ", "); c.tried != "" && (!strings.HasPrefix(got, c.tried) || strings.Contains(got, "usual") || strings.Contains(got, "past")) {
			t.Errorf("%s: tried %s, want only %s", name, got, c.tried)
		}
		if w.notes != nil {
			t.Errorf("%s: it says %q", name, w.notes)
		}
		w.silent, w.ends, w.wrong = map[string]bool{}, map[string]bool{}, map[string]error{}
		if got, said := w.goes(); got != looked+"fast direct" || said != "" {
			t.Errorf("%s: the job goes over %s, and says %q", name, got, said)
		}
	}
}

func TestWhereNothingIsStarted(t *testing.T) {
	d := &desk{conf: &conf.Client{Machine: "win-1", Command: conf.Link{Controller: "lab-1", Program: "/opt/dmc"}}}
	o := d.outward(streams{errs: io.Discard}, false)
	for want, c := range map[string][2]string{
		"its runner has no ssh":  {"", wire.ThereDmc},
		"this dmc is too old":    {"linux-1", "calc.exe"},
		"ssh does not get there": {"-oProxyCommand=calc", wire.ThereDmc},
	} {
		if _, _, err := o.before(t.Context(), wire.Seat{SSH: c[0]}, c[1]); err == nil || err.Error() != want || len(want) > 25 {
			t.Errorf("%q: %v, want %s", c, err, want)
		}
	}
}
