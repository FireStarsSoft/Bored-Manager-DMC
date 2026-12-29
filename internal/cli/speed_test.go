package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/door"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/link"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/speed"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

const (
	speedJSON = `{"format":1,"machine":"win-2","at":"2026-12-29T10:20:30Z","round_trip_us":24000,"streams":1,` +
		`"to_agent":{"bits_per_s":93100000,"bytes":69825000,"us":6000000,"limited_by":"time"},` +
		`"from_agent":{"bits_per_s":18400000,"bytes":13800000,"us":6000000,"limited_by":"time"}}`
	speedText = "to the agent 93.1 Mbit/s\nfrom the agent 18.4 Mbit/s\nround trip 24 ms\nThis is one encrypted TCP connection through the door.\n"
)

// farDoor makes a client.toml whose controller is another machine.
func farDoor(t *testing.T) (config string) {
	t.Helper()
	config = filepath.Join(t.TempDir(), "client.toml")
	if err := os.WriteFile(config, []byte("machine = \"win-1\"\ncontroller = \"lab-1\"\nprogram = \"/usr/local/bin/dmc\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DMC_CONFIG", config)
	t.Cleanup(func() { beside = link.Beside })
	return config
}

func TestSpeedtest(t *testing.T) {
	farDoor(t)
	seats := func(on ...string) *view.Answer {
		a := &view.Answer{Format: view.Version, Machines: []view.Machine{{Name: "win-1"}, {Name: "win-2"}, {Name: "win-2/wsl", Parent: "win-2"}}}
		for _, m := range on {
			a.Running = append(a.Running, view.Job{ID: "j142", Project: "shop", Machine: m})
		}
		return a
	}
	const ok = `{"ok":true}` + "\n"
	done := ok + `{"ok":true,"speed":` + speedJSON + "}\n"
	no := func(lacks, why string) string {
		b, _ := json.Marshal(door.Answer{Why: why, Lacks: lacks})
		return string(b) + "\n"
	}
	for _, c := range []struct {
		name, args string
		queue      *view.Answer
		words      string // of the dmc over there; empty: none is started
		says       string
		end        error
		code       int
		out, errs  string
	}{
		{"a result", "win-2", seats("win-1"), "speedtest --pass", "Welcome to lab-1\n" + done, nil, 0, speedText, "measuring win-2, some 20 seconds"},
		{"for programs", "win-2 --json", seats(), "speedtest --pass", done, nil, 0, speedJSON + "\n", ""},
		{"a job", "win-2", seats("win-1", "win-2"), "speedtest --pass --busy", no("time", "a job"), nil, 75, "", "win-2 has a seat for j142 of shop. Try again when no job is there, or measure all the same with --force"},
		{"a job inside it", "win-2", seats("win-2/wsl"), "speedtest --pass --busy", no("time", "a job"), nil, 75, "", "j142 of shop"},
		{"a job on a machine over SSH", "win-2", seats("win-2"), "speedtest --pass --busy", no("machine", "no machine"), nil, 3, "", "no machine"},
		{"with force", "win-2 --force", seats("win-2"), "speedtest --pass", done, nil, 0, speedText, "measuring"},
		{"a machine that the door does not know", "win-2", seats(), "speedtest --pass", no("machine", "no machine"), nil, 3, "", "no machine"},
		{"it is not allowed there", "win-2", seats(), "speedtest --pass", no("speed", "zero"), nil, 3, "", "zero"},
		{"not now", "win-2", seats(), "speedtest --pass", no("time", "in 42 seconds"), nil, 75, "", "in 42 seconds"},
		{"no agent", "win-2", seats(), "speedtest --pass", no("agent", "none waits"), nil, 69, "", "none waits"},
		{"an old agent", "win-2", seats(), "speedtest --pass", no("agent", "the agent there is too old."), nil, 69, "", "the agent there is too old"},
		{"no door", "win-2", seats(), "speedtest --pass", no("door", "start dmc door"), code(69), 69, "", "start dmc door"},
		{"an old door", "win-2", seats(), "speedtest --pass", no("", `this door does not know what "speed" is. It knows "code"`), nil, 69, "", "the door is too old to measure the speed. Put the newer dmc"},
		{"an old dmc there", "win-2", seats(), "speedtest --pass", "", code(2), 69, "", "ssh ended with code 2"},
		{"no way there", "win-2", seats(), "speedtest --pass", "", code(255), 255, "", "ssh ended with code 255"},
		{"it goes wrong in the middle", "win-2 --json", seats(), "speedtest --pass", ok + no("agent", "it was cut \x1b[31mthere"), nil, 69, "", "it was cut there"},
		{"the second one is refused", "win-2 --json", seats(), "speedtest --pass", ok + no("time", "enough for today"), nil, 75, "", "enough for today"},
		{"it is cut in the middle", "win-2 --json", seats(), "speedtest --pass", ok, nil, 69, "", "cut before the speed was measured"},
		{"an answer without a result", "win-2 --json", seats(), "speedtest --pass", ok + ok, nil, 69, "", "says nothing about the speed"},
	} {
		asked := with(t, func(string, []byte) (wire.Answer, error) {
			return pack(c.queue), nil
		})
		words := ""
		var o *over
		beside = func(l conf.Link, machine string, w ...string) (link.Half, error) {
			if l.Controller != "lab-1" || machine != strings.Fields(c.args)[0] {
				t.Errorf("%s: %+v, %s", c.name, l, machine)
			}
			words = strings.Join(w, " ")
			o = &over{Reader: strings.NewReader(c.says), end: c.end}
			return o, nil
		}
		out, errs, code := main(append([]string{"speedtest"}, strings.Fields(c.args)...)...)
		if code != c.code || out != c.out || !strings.Contains(errs, c.errs) || c.errs == "" && errs != "" || words != c.words || o == nil || !o.closed {
			t.Errorf("%s: code %d, stdout %q, stderr %q, words %q", c.name, code, out, errs, words)
		}
		// It asks what runs there, then for its place, and gives that back. With a job there it asks only when the door does not know the machine.
		want := "read gauge gauged"
		if strings.Contains(c.words, "--busy") && c.code != 3 {
			want = "read"
		}
		if got := kinds(asked.asked); got != want {
			t.Errorf("%s: the controller was asked %q", c.name, asked.asked)
		}
	}

	// Without the controller nobody knows whether there is a job.
	with(t, func(string, []byte) (wire.Answer, error) { return wire.Answer{}, link.ErrAway })
	beside = func(conf.Link, string, ...string) (link.Half, error) {
		t.Error("the door is asked")
		return nil, errors.New("no")
	}
	if out, errs, code := main("speedtest", "win-2"); code != 69 || out != "" || !strings.Contains(errs, "--force measures all the same") {
		t.Errorf("without a controller: code %d, %s%s", code, out, errs)
	}
}

// kinds are what the controller was asked.
func kinds(asked []string) string {
	var list []string
	for _, a := range asked {
		kind, _, _ := strings.Cut(a, " ")
		list = append(list, kind)
	}
	return strings.Join(list, " ")
}

// A door that begins and never ends does not keep the command.
func TestSpeedtestThatDoesNotEnd(t *testing.T) {
	farDoor(t)
	defer func(d time.Duration) { speedWithin = d }(speedWithin)
	speedWithin = 100 * time.Millisecond
	here, there := net.Pipe()
	defer there.Close()
	go func() { io.WriteString(there, `{"ok":true}`+"\n") }()
	with(t, says(pack(&view.Answer{Format: view.Version})))
	beside = func(conf.Link, string, ...string) (link.Half, error) { return mute{here}, nil }
	if out, errs, code := main("speedtest", "win-2", "--force"); code != 69 || out != "" || !strings.Contains(errs, "the door has not said within 0.1 s") {
		t.Errorf("code %d, %s%s", code, out, errs)
	}
}

func TestSpeedtestWords(t *testing.T) {
	r := &speed.Result{RoundTrip: 999, To: speed.Rate{Bits: 2_345_678_901}, From: speed.Rate{Bits: 40_000}}
	var b strings.Builder
	if err := printSpeed(&b, report{door: r}, false); err != nil || b.String() != "to the agent 2345.7 Mbit/s\nfrom the agent 0.0 Mbit/s\nround trip less than 1 ms\nThis is one encrypted TCP connection through the door.\n" {
		t.Errorf("%q, %v", b.String(), err)
	}
	t.Setenv("DMC_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	for args, want := range map[string]string{
		"speedtest":         "speedtest: <machine> is missing: dmc speedtest <machine>",
		"speedtest win-2 3": "one word too many",
		"speedtest win-2":   "none.toml",
	} {
		if out, errs, code := main(strings.Fields(args)...); code != 2 || out != "" || !strings.Contains(errs, want) {
			t.Errorf("dmc %s: code %d, %s%s", args, code, out, errs)
		}
	}
}

// What only the door has measured is printed, and the exit code says that it is half of it.
func TestSpeedtestWithoutTheController(t *testing.T) {
	farDoor(t)
	done := `{"ok":true}` + "\n" + `{"ok":true,"speed":` + speedJSON + "}\n"
	empty := pack(&view.Answer{Format: view.Version})
	for name, c := range map[string]struct {
		args   string
		read   error
		gauge  wire.Answer
		code   int
		starts bool
		errs   string
	}{
		"an older one":             {"win-2", nil, wire.Answer{Code: 2, Reason: "what is gauge"}, 69, true, "the controller is too old to let a line between two computers be measured"},
		"none, with force":         {"win-2 --force", link.ErrAway, wire.Answer{}, 69, true, link.ErrAway.Error()},
		"another line is measured": {"win-2", nil, wire.Answer{Code: 75, Reason: "another line is measured just now. Try again in some seconds"}, 75, false, "another line is measured just now"},
		"a job where it is typed":  {"win-2", nil, wire.Answer{Code: 75, Reason: "j7 has a seat on one of the two computers"}, 75, false, "j7 has a seat on one of the two computers. Try again when no job is there, or measure all the same with --force"},
		"it knows no such machine": {"win-9", nil, wire.Answer{Code: 3, Reason: "there is no machine win-9"}, 3, false, "there is no machine win-9"},
	} {
		with(t, func(kind string, _ []byte) (wire.Answer, error) {
			switch kind {
			case wire.KindRead:
				return empty, c.read
			case wire.KindGauge:
				return c.gauge, nil
			}
			t.Errorf("%s: %s", name, kind)
			return wire.Answer{}, nil
		})
		started := false
		beside = func(conf.Link, string, ...string) (link.Half, error) {
			started = true
			return &over{Reader: strings.NewReader(done)}, nil
		}
		out, errs, code := main(append([]string{"speedtest"}, strings.Fields(c.args)...)...)
		want := ""
		if c.starts {
			want = speedText
		}
		if code != c.code || out != want || started != c.starts || !strings.Contains(errs, c.errs) {
			t.Errorf("%s: code %d, the door was asked %v, %s%s", name, code, started, out, errs)
		}
	}

	// Nobody takes the result.
	with(t, says(empty))
	beside = func(conf.Link, string, ...string) (link.Half, error) {
		return &over{Reader: strings.NewReader(done)}, nil
	}
	r, w := io.Pipe()
	r.Close()
	if code := Main([]string{"speedtest", "win-2"}, strings.NewReader(""), w, io.Discard); code != 1 {
		t.Errorf("a stdout that nobody reads: code %d", code)
	}
}

func TestWhatIsPrintedOfBothParts(t *testing.T) {
	far := &speed.Result{Format: 1, Machine: "win-2", RoundTrip: 9000, Streams: 1, To: speed.Rate{Bits: 390_100_000}, From: speed.Rate{Bits: 299_400_000}}
	near := &view.Speed{From: "win-1", To: "win-2", Bits: 172_000_000, Back: 168_000_000}
	const (
		first  = "to the agent 390.1 Mbit/s\nfrom the agent 299.4 Mbit/s\nround trip 9 ms\nThis is one encrypted TCP connection through the door.\n"
		second = " 170 Mbit/s\nThis is what dmc gets through its ssh. The line itself is at least as fast as the faster way.\n"
	)
	for want, r := range map[string]report{
		first + "win-1 to win-2 170 Mbit/s\nwin-2 to win-1" + second:           {"win-2", far, near},
		"win-1 to win-2 170 Mbit/s\nwin-2 to win-1" + second:                   {"win-2", nil, near},
		"win-1 to the controller 170 Mbit/s\nthe controller to win-1" + second: {"win-1", nil, &view.Speed{From: "win-1", Bits: 172_000_000, Back: 168_000_000}},
		first: {"win-2", far, &view.Speed{From: "win-1", To: "win-2", Why: "it took too long"}},
	} {
		var b strings.Builder
		if err := printSpeed(&b, r, false); err != nil || b.String() != want {
			t.Errorf("%v, %q, want %q", err, b.String(), want)
		}
	}
	for r, want := range map[*report][]string{
		{"win-2", far, near}: {`{"format":1,"machine":"win-2",`, `"to_agent":{`, `"from_agent":{`, `"between":{"from":"win-1","to":"win-2","bits_per_s":172000000,"back_bits_per_s":168000000}}`},
		{"win-2", far, &view.Speed{From: "win-1", To: "win-2", Why: "it took too long"}}: {`"to_agent":{`, `"between":{"from":"win-1","to":"win-2","why":"it took too long"}}`},
	} {
		var b strings.Builder
		if err := printSpeed(&b, *r, true); err != nil {
			t.Error(err)
		}
		for _, part := range want {
			if !strings.Contains(b.String(), part) {
				t.Errorf("%q is missing in %s", part, b.String())
			}
		}
	}
}

// The second part, with the door and the way from here played by the test. stop is the word of the controller that a job has got a seat.
func TestSpeedtestOfBothParts(t *testing.T) {
	const (
		door    = `{"ok":true}` + "\n" + `{"ok":true,"speed":` + speedJSON + "}\n"
		unknown = `{"ok":false,"why":"no machine","lacks":"machine"}` + "\n"
		rests   = `{"ok":false,"why":"the door rests","lacks":"time"}` + "\n"
		near    = "win-1 to win-2 170 Mbit/s\nwin-2 to win-1 170 Mbit/s\nThis is what dmc gets through its ssh. The line itself is at least as fast as the faster way.\n"
		seat    = "a job has got a seat on one of the two computers"
		ofDoor  = `"door":{"bits_per_s":18400000,"back_bits_per_s":93100000}`
	)
	fine := func(context.Context, func()) (speed.Both, error) {
		return speed.Both{To: speed.Count{Bytes: 5_375_000, Micros: 250_000}, Back: speed.Count{Bytes: 5_250_000, Micros: 250_000}}, nil
	}
	fails := func(err error) func(context.Context, func()) (speed.Both, error) {
		return func(context.Context, func()) (speed.Both, error) { return speed.Both{}, err }
	}
	cut := func(ctx context.Context, stop func()) (speed.Both, error) {
		stop()
		<-ctx.Done()
		return speed.Both{}, speed.ErrCut
	}
	never := fails(errors.New("nobody should have come here"))
	yes := wire.Answer{There: wire.ThereWindows, To: "win-2"}
	overSSH := wire.Answer{There: wire.ThereDmc, To: "linux-1"}
	none := wire.Answer{Code: 69, Reason: "no agent is connected on linux-1"}
	for name, c := range map[string]struct {
		args  string
		at    string // the controller of client.toml
		busy  string // a machine with a job
		gauge wire.Answer
		door  string // what it says; empty: it is not asked
		near  func(ctx context.Context, stop func()) (speed.Both, error)
		code  int
		out   string
		errs  []string
		told  string // with the end; empty: this command never had the place
	}{
		"both": {args: "win-2", gauge: yes, door: door, near: fine, out: speedText + near, errs: []string{"measuring win-2, some 25 seconds"},
			told: `{"to":"win-2","bits_per_s":172000000,"back_bits_per_s":168000000,` + ofDoor + `}`},
		"a machine inside another one": {args: "win-2/wsl", gauge: yes, door: door, near: fine, out: speedText + near,
			told: `{"to":"win-2","bits_per_s":172000000,"back_bits_per_s":168000000,` + ofDoor + `}`},
		"a job around that one": {args: "win-2/wsl", busy: "win-2", door: rests, near: never, code: 75, errs: []string{"win-2 has a seat for j142 of shop. Try again"}},

		// A job gets a seat.
		"a seat in the second part":      {args: "win-2", gauge: yes, door: door, near: cut, code: 69, out: speedText, errs: []string{seat}, told: `{"to":"win-2","why":"the line was cut",` + ofDoor + `}`},
		"the same for programs":          {args: "win-2 --json", gauge: yes, door: door, near: cut, code: 69, out: strings.TrimSuffix(speedJSON, "}") + `,"between":{"from":"win-1","to":"win-2","why":"the line was cut"}}` + "\n", errs: []string{seat}, told: `{"to":"win-2","why":"the line was cut",` + ofDoor + `}`},
		"a seat in the only part":        {args: "linux-1", gauge: overSSH, near: cut, code: 75, errs: []string{seat}, told: `{"to":"linux-1","why":"the line was cut"}`},
		"a seat after a door that rests": {args: "win-2", gauge: yes, door: rests, near: cut, code: 75, errs: []string{"the door rests", seat}, told: `{"to":"win-2","why":"the line was cut"}`},
		"a seat when all is measured": {args: "win-2", gauge: yes, door: door, near: func(ctx context.Context, stop func()) (speed.Both, error) {
			stop()
			<-ctx.Done()
			return fine(ctx, stop)
		}, out: speedText + near, told: `{"to":"win-2","bits_per_s":172000000,"back_bits_per_s":168000000,` + ofDoor + `}`},

		// Its agent is away: nothing is tried, and nothing is said about the line.
		"no agent":            {args: "linux-1", gauge: none, near: never, code: 69, errs: []string{"no agent is connected on linux-1"}},
		"no agent, by force":  {args: "linux-1 --force", gauge: none, near: never, code: 69, errs: []string{"no agent is connected on linux-1"}},
		"no agent, and a job": {args: "linux-1", busy: "linux-1", gauge: none, door: unknown, near: never, code: 69, errs: []string{"no agent is connected on linux-1"}},

		// No way, or it is not allowed.
		"a runner without ssh":               {args: "linux-2", gauge: wire.Answer{There: wire.ThereDmc, To: "linux-2"}, near: never, code: 3, errs: []string{"no runner on it has ssh"}, told: `{"to":"linux-2","why":"its runner has no ssh"}`},
		"the computer of the controller":     {args: "lab-1", gauge: wire.Answer{There: wire.ThereDmc, To: "lab-1"}, near: never, code: 3, errs: []string{"no runner on it has ssh"}, told: `{"to":"lab-1","why":"its runner has no ssh"}`},
		"typed there":                        {args: "linux-1", at: "local", gauge: overSSH, near: never, code: 3, errs: []string{"this is the computer of the controller"}, told: `{"to":"linux-1"}`},
		"typed there, for itself":            {args: "win-1", at: "local", gauge: wire.Answer{}, near: never, code: 3, errs: []string{"this is its computer"}, told: `{}`},
		"ssh does not get there":             {args: "linux-1", gauge: overSSH, near: fails(link.ErrNoWay), code: 69, errs: []string{"the way from win-1 to linux-1 is not measured: ssh does not get there"}, told: `{"to":"linux-1","why":"ssh does not get there"}`},
		"it is never allowed":                {args: "linux-1", gauge: overSSH, near: fails(&link.NoGauge{Why: "speed_gb_per_day is 0"}), code: 3, errs: []string{"is not measured: speed_gb_per_day is 0"}, told: `{"to":"linux-1","why":"speed_gb_per_day is 0"}`},
		"never, and the door rests":          {args: "win-2", gauge: yes, door: rests, near: fails(&link.NoGauge{Why: "speed_gb_per_day is 0"}), code: 3, errs: []string{"the door rests", "speed_gb_per_day is 0"}, told: `{"to":"win-2","why":"speed_gb_per_day is 0"}`},
		"it is enough for today":             {args: "linux-1", gauge: overSSH, near: fails(&link.NoGauge{Why: "the day's amount is used"}), code: 75, errs: []string{"is not measured: the day's amount is used"}, told: `{"to":"linux-1","why":"the day's amount is used"}`},
		"enough after the door has measured": {args: "win-2", gauge: yes, door: door, near: fails(&link.NoGauge{Why: "the day's amount is used"}), code: 69, out: speedText, errs: []string{"the day's amount is used"}, told: `{"to":"win-2","why":"the day's amount is used",` + ofDoor + `}`},

		// Another role than that of the owner is no old controller.
		"a key for CI":      {args: "win-2", gauge: wire.Answer{Code: 2, Reason: "the role ci may not have a line measured by hand"}, near: never, code: 2, errs: []string{"the role ci may not have a line measured by hand"}},
		"an old controller": {args: "win-2", gauge: wire.Answer{Code: 2, Reason: `the role owner may not send "gauge", or this controller does not know it`}, door: door, near: never, code: 69, out: speedText, errs: []string{"the controller is too old"}},
	} {
		t.Run(name, func(t *testing.T) {
			farDoor(t)
			queue := &view.Answer{Format: view.Version, Machines: []view.Machine{{Name: "lab-1"}, {Name: "win-1"}, {Name: "win-2"}, {Name: "win-2/wsl", Parent: "win-2"}, {Name: "linux-1"}, {Name: "linux-2"}},
				Runners: []view.Runner{{Name: "a", Machine: "lab-1", SSH: "local"}, {Name: "b", Machine: "win-2/wsl", SSH: "win-2-wsl"}, {Name: "c", Machine: "linux-1", SSH: "linux-1"}, {Name: "d", Machine: "linux-2"}}}
			if c.busy != "" {
				queue.Running = []view.Job{{ID: "j142", Project: "shop", Machine: c.busy}}
			}
			told := ""
			l := with(t, func(kind string, body []byte) (wire.Answer, error) {
				switch kind {
				case wire.KindRead:
					return pack(queue), nil
				case wire.KindGauge:
					return c.gauge, nil
				}
				told = string(body)
				return wire.Answer{}, nil
			})
			l.lines = make(chan wire.Line, 1)
			plain := newDesk
			newDesk = func() (*desk, error) {
				d, err := plain()
				d.conf.Command.Controller = cmp.Or(c.at, "lab-1")
				return d, err
			}
			asked := ""
			beside = func(_ conf.Link, machine string, _ ...string) (link.Half, error) {
				asked = machine
				return &over{Reader: strings.NewReader(c.door)}, nil
			}
			defer func(f func(*outward, context.Context, string, string) (speed.Both, error)) { measureNear = f }(measureNear)
			measureNear = func(_ *outward, ctx context.Context, alias, there string) (speed.Both, error) {
				if alias == "" || there != c.gauge.There {
					t.Errorf("measured over %q with %q", alias, there)
				}
				return c.near(ctx, func() { l.lines <- wire.Line{Kind: wire.KindGaugeStop} })
			}
			out, errs, code := main(append([]string{"speedtest"}, strings.Fields(c.args)...)...)
			if code != c.code || out != c.out || told != c.told {
				t.Errorf("code %d, want %d\n%s%sthe controller hears %s, want %s", code, c.code, out, errs, told, c.told)
			}
			for _, part := range c.errs {
				if !strings.Contains(errs, part) {
					t.Errorf("%q is missing in %s", part, errs)
				}
			}
			if strings.Contains(errs, "the line was cut") {
				t.Errorf("it says twice why it has stopped: %s", errs)
			}
			want := ""
			if c.door != "" {
				want, _, _ = strings.Cut(strings.Fields(c.args)[0], "/")
			}
			if asked != want {
				t.Errorf("the door was asked for %q, want %q", asked, want)
			}
		})
	}
}

// The line of the computer where it is typed. From a machine inside it that is another ssh, and it says that no table shows this.
func TestSpeedtestOfTheOwnComputer(t *testing.T) {
	const words = " to the controller 170 Mbit/s\n"
	for machine, says := range map[string]string{
		"win-2":     "",
		"win-2/wsl": "this is the ssh of win-2/wsl. The tables of dmc show what the agent of win-2 has measured, and not this",
	} {
		with(t, func(kind string, _ []byte) (wire.Answer, error) {
			if kind == wire.KindRead {
				return pack(&view.Answer{Format: view.Version, Machines: []view.Machine{{Name: "win-2"}, {Name: "win-2/wsl", Parent: "win-2"}}}), nil
			}
			return wire.Answer{}, nil
		})
		plain := newDesk
		newDesk = func() (*desk, error) {
			d, err := plain()
			d.conf.Machine = machine
			return d, err
		}
		old := measureOwn
		measureOwn = func(*test, context.Context) (speed.Both, error) {
			n := speed.Count{Bytes: 5_375_000, Micros: 250_000}
			return speed.Both{To: n, Back: n}, nil
		}
		out, errs, code := main("speedtest", "win-2")
		measureOwn = old
		if code != 0 || !strings.HasPrefix(out, machine+words) || !strings.Contains(errs, says) || (says == "") == strings.Contains(errs, "The tables of dmc") {
			t.Errorf("%s: code %d, %s%s", machine, code, out, errs)
		}
	}
}

// A job gets a seat while the door measures: nothing is there to be printed, and the second part does not begin.
func TestASeatWhileTheDoorMeasures(t *testing.T) {
	farDoor(t)
	defer func(f func(*outward, context.Context, string, string) (speed.Both, error)) { measureNear = f }(measureNear)
	measureNear = func(*outward, context.Context, string, string) (speed.Both, error) {
		t.Error("the way from here is measured")
		return speed.Both{}, speed.ErrCut
	}
	told := ""
	l := with(t, func(kind string, body []byte) (wire.Answer, error) {
		switch kind {
		case wire.KindRead:
			return pack(&view.Answer{Format: view.Version, Machines: []view.Machine{{Name: "win-2"}}, Runners: []view.Runner{{Name: "b", Machine: "win-2", SSH: "win-2"}}}), nil
		case wire.KindGauge:
			return wire.Answer{There: wire.ThereWindows, To: "win-2"}, nil
		}
		told = string(body)
		return wire.Answer{}, nil
	})
	l.lines = make(chan wire.Line, 1)
	here, there := net.Pipe()
	defer there.Close()
	go func() {
		io.WriteString(there, `{"ok":true}`+"\n")
		time.Sleep(100 * time.Millisecond)
		l.lines <- wire.Line{Kind: wire.KindGaugeStop}
	}()
	beside = func(conf.Link, string, ...string) (link.Half, error) { return mute{here}, nil }
	out, errs, code := main("speedtest", "win-2")
	if code != 75 || out != "" || told != `{"to":"win-2"}` || strings.Count(errs, "\n") != 2 || !strings.Contains(errs, "a job has got a seat") {
		t.Errorf("code %d, %s%s, the controller hears %s", code, out, errs, told)
	}
}
