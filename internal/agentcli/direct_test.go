package agentcli

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
)

func TestDirect(t *testing.T) {
	files := alone(t)
	joined(t, files)
	oldFor, oldAfter := wallFor, wallAfter
	t.Cleanup(func() { wallFor, wallAfter = oldFor, oldAfter })
	wallFor = func(program string, port int64) wall {
		return wall{says: "a wall", next: "type:", types: []string{fmt.Sprint("open ", program != "", " ", port)}}
	}
	wallAfter = func(_ string, port int64, off bool) wall {
		return wall{next: "type:", types: []string{fmt.Sprint("close ", port, " ", off)}}
	}
	content := func() string {
		b, err := os.ReadFile(files.Config)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	port := func() int64 {
		own, err := conf.LoadOwnAgent(files.Config)
		if err != nil || !own.HasJoined() {
			t.Fatal(own, err)
		}
		if own.Direct == nil {
			return 0
		}
		return *own.Direct
	}
	want := func(line string, code int, says string, at int64) {
		t.Helper()
		before := content()
		out, errs, c := a(strings.Fields(line)...)
		if c != code || !strings.Contains(out+errs, says) || (code == 0) != (errs == "") || port() != at {
			t.Errorf("%s: code %d, port %d\n%s%s", line, c, port(), out, errs)
		}
		if code != 0 && content() != before {
			t.Errorf("%s: the file is another one", line)
		}
	}
	want("direct", 2, "on, off or status?", 0)
	want("direct onn", 2, "did you mean on?", 0)
	want("direct on 7444", 2, "words", 0)
	want("direct status", 0, "are off: this computer opens no port", 0)
	want("direct off", 0, "off already", 0)
	want("direct on", 2, "no SSH for jobs", 0)

	if err := os.WriteFile(files.Config, []byte(content()+"ssh_port = 7422\nspeed_gb_per_day = 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []string{"1023", "0", "65536", "-1", "x"} {
		want("direct on --port "+wrong, 2, "port", 0)
	}
	want("direct on --port 7422", 2, "that of the SSH server", 0)
	want("direct on", 0, "are on, at port 7444. It stays closed until", 7444)
	want("direct on", 0, "The agent does not run now", 7444)
	want("direct on --port 7555", 0, "type:\n  close 7444 false\na wall\ntype:\n  open true 7555\n", 7555)
	if out, _, _ := a("direct", "on", "--port", "7555"); strings.Contains(out, "close 7") {
		t.Errorf("the port is the old one: %s", out)
	}
	atWork(t, files, func(*host.Status) {})
	want("direct on", 0, "sees that within seconds", 7555) // it keeps the port that was named before
	want("direct status", 0, "at port 7555", 7555)
	want("direct status", 0, "open true 7555", 7555)
	if own, err := conf.LoadOwnAgent(files.Config); err != nil || *own.SSHPort != 7422 || *own.Speed != 3 {
		t.Errorf("%+v, %v", own, err)
	}
	want("direct off", 0, "type:\n  close 7555 true\n", 0)
	want("direct --help", 0, "Usage: dmc-agent direct on", 0)

	// Without an SSH server that was taken away later.
	if err := os.WriteFile(files.Config, []byte(strings.ReplaceAll(content(), "ssh_port = 7422", "direct_port = 7444")), 0o600); err != nil {
		t.Fatal(err)
	}
	want("direct status", 0, "nobody is let in", 7444)

	if err := os.WriteFile(files.Config, []byte("what"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	for _, word := range []string{"on", "off", "status"} {
		if code := Main(Usual(), []string{"direct", word}, strings.NewReader(""), &out, &errs); code != 2 {
			t.Errorf("%s with a wrong file: code %d, %s%s", word, code, &out, &errs)
		}
	}
	if content() != "what" {
		t.Error("a wrong file was written over")
	}
}
