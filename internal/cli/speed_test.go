package cli

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/door"
	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/speed"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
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
		queue      *view.Answer // nil: the controller is not asked
		words      string       // of the dmc over there; empty: none is started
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
		{"with force", "win-2 --force", nil, "speedtest --pass", done, nil, 0, speedText, "measuring"},
		{"a machine over SSH", "win-1", seats(), "speedtest --pass", no("machine", "no machine"), nil, 3, "", "no machine"},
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
			if c.queue == nil {
				t.Errorf("%s: the controller is asked", c.name)
				return wire.Answer{}, nil
			}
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
		if c.queue != nil && len(asked.asked) != 1 {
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

// A door that begins and never ends does not keep the command.
func TestSpeedtestThatDoesNotEnd(t *testing.T) {
	farDoor(t)
	defer func(d time.Duration) { speedWithin = d }(speedWithin)
	speedWithin = 100 * time.Millisecond
	here, there := net.Pipe()
	defer there.Close()
	go func() { io.WriteString(there, `{"ok":true}`+"\n") }()
	beside = func(conf.Link, string, ...string) (link.Half, error) { return mute{here}, nil }
	if out, errs, code := main("speedtest", "win-2", "--force"); code != 69 || out != "" || !strings.Contains(errs, "the door has not said within 100ms") {
		t.Errorf("code %d, %s%s", code, out, errs)
	}
}

func TestSpeedtestWords(t *testing.T) {
	r := &speed.Result{RoundTrip: 999, To: speed.Rate{Bits: 2_345_678_901}, From: speed.Rate{Bits: 40_000}}
	var b strings.Builder
	if err := printSpeed(&b, r, false); err != nil || b.String() != "to the agent 2345.7 Mbit/s\nfrom the agent 0.0 Mbit/s\nround trip less than 1 ms\nThis is one encrypted TCP connection through the door.\n" {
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
