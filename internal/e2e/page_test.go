package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/agentcli"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
)

// wordsFile names a file into which each quick dmc-agent writes the words with which it was started.
const wordsFile = "DMC_TEST_WORDS"

// standPage is an icon as far as its page goes. It opens the page at the start and with each line on its stdin, and prints the address
// that a browser would get.
func standPage([]string) int {
	s := quick()
	s.Browser = func(address string) error { fmt.Println(address); return nil }
	show, end, err := agentcli.Page(s, os.Stderr)
	for in := bufio.NewReader(os.Stdin); err == nil; {
		if err = show(); err == nil {
			_, err = in.ReadString('\n')
		}
	}
	if end != nil {
		end()
	}
	if !errors.Is(err, io.EOF) {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// browser is somebody at the page of a computer.
type browser struct {
	*computer
	menu   io.Writer // a line opens the page again
	opens  *bufio.Reader
	errs   *bytes.Buffer // of the icon; for others only after stop
	words  string        // the file with the words of all commands
	stop   func()
	base   string // of the page that is open
	secret string
	html   string
}

type answer struct {
	Error string
	Steps []struct{ State, Mark, Name, Text string }
	Notes []struct{ Kind, Text, Code, After string }

	Connect, Done string
	Over          bool
}

func (a answer) step(name string) string {
	for _, s := range a.Steps {
		if s.Name == name {
			return s.State + " " + s.Text
		}
	}
	return ""
}

func (c *computer) page() *browser {
	c.Helper()
	b := &browser{computer: c, errs: &bytes.Buffer{}, words: filepath.Join(c.dir, "words")}
	x := c.command(context.Background())
	x.Args = []string{x.Args[0], "stand-page"}
	x.Env = append(x.Env, wordsFile+"="+b.words)
	x.Stderr = b.errs
	in, err := x.StdinPipe()
	if err != nil {
		c.Fatal(err)
	}
	out, err := x.StdoutPipe()
	if err != nil {
		c.Fatal(err)
	}
	if err := x.Start(); err != nil {
		c.Fatal(err)
	}
	stopped := false
	b.stop = func() {
		if !stopped {
			stopped = true
			in.Close()
			defer time.AfterFunc(20*time.Second, func() { x.Process.Kill() }).Stop()
			x.Wait()
		}
	}
	c.Cleanup(b.stop)
	b.menu, b.opens = in, bufio.NewReader(out)
	b.enter()
	return b
}

var secretIn = regexp.MustCompile(`id="secret" value="([^"]+)"`)

// enter opens the page that the icon has given to the browser.
func (b *browser) enter() {
	b.Helper()
	address, err := b.opens.ReadString('\n')
	if err != nil {
		b.Fatal(err, b.errs)
	}
	address = strings.TrimSpace(address)
	b.base = address[:strings.LastIndex(address, "/")]
	a, err := http.Get(address)
	if err != nil {
		b.Fatal(err)
	}
	defer a.Body.Close()
	html, err := io.ReadAll(a.Body)
	found := secretIn.FindSubmatch(html)
	if err != nil || found == nil {
		b.Fatalf("%v, %s", err, html)
	}
	b.html, b.secret = string(html), string(found[1])
}

func (b *browser) again() {
	b.Helper()
	if _, err := io.WriteString(b.menu, "\n"); err != nil {
		b.Fatal(err)
	}
	b.enter()
}

func (b *browser) press(ctx context.Context, what, code string) (a answer, err error) {
	body, _ := json.Marshal(map[string]string{"secret": b.secret, "code": code, "drive": "D:"}) // the page has no field for a drive
	r, err := http.NewRequestWithContext(ctx, "POST", b.base+"/"+what, bytes.NewReader(body))
	if err != nil {
		return a, err
	}
	r.Header.Set("Origin", b.base)
	r.Header.Set("Content-Type", "application/json")
	got, err := http.DefaultClient.Do(r)
	if err != nil {
		return a, err
	}
	defer got.Body.Close()
	text, err := io.ReadAll(got.Body)
	if err == nil {
		err = json.Unmarshal(text, &a)
	}
	if strings.Contains(string(text), "dmc-join-") {
		return a, fmt.Errorf("the answer has a code in it: %s", text)
	}
	return a, err
}

func (b *browser) check(code string) answer { return b.must("check", code) }

func (b *browser) must(what, code string) answer {
	b.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 100*time.Second)
	defer stop()
	a, err := b.press(ctx, what, code)
	if err != nil {
		b.Fatal(what, ": ", err)
	}
	return a
}

// nothing makes sure that this computer has not joined.
func (b *browser) nothing() {
	b.Helper()
	if _, err := os.Stat(b.file("agent.toml")); !errors.Is(err, fs.ErrNotExist) {
		b.Error("agent.toml: ", err)
	}
	if s := b.status(); s.State != host.New {
		b.Errorf("the agent: %+v", s)
	}
}

// A new computer is connected at the page while its agent runs, and nothing is started again. Then a code of another controller takes the
// place of that connection.
func TestConnectAtThePage(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	w := d.way()
	d.controller()
	d.realDoor(w)
	c := d.computer("new")
	p := c.begin("run")
	c.is(host.New)
	b := c.page()
	if strings.Contains(b.html, `id="now"`) || !strings.Contains(b.html, "dmc agent add &lt;name&gt;") {
		t.Errorf("the page of a new one: %s", b.html)
	}

	code := d.invite("linux-1")
	line := "cd; ./dmc-agent install --join " + code + " --jobs AAAA\n"
	a := b.check(line)
	if a.Connect != "Connect as linux-1" || a.Error != "" || a.step("Identity") != "ok The controller of this code, door "+release || a.step("Invite Code") != "ok For linux-1, 14 min left" || !regexp.MustCompile(`^ok [0-9]+ threads, [0-9]+ GiB of RAM, [0-9]+ GiB free (on|in) `).MatchString(a.step("This Computer")) || a.step("Jobs") != "none None, only measured" {
		t.Fatalf("check: %+v", a)
	}
	if len(a.Notes) != 1 || a.Notes[0].Code != "dmc agent add linux-1" {
		t.Errorf("%+v", a.Notes)
	}
	b.nothing()
	if _, err := os.Stat(c.file("key")); err == nil {
		t.Error("a check has made the key of this computer")
	}
	// The command looks at the same things, and finds the same.
	out, _, _ := c.types(code+"\nn\n", "connect")
	var page, command []string
	for _, s := range a.Steps {
		page = append(page, strings.ToLower(strings.NewReplacer("none", "--").Replace(s.State)+" "+s.Name))
	}
	for _, m := range regexp.MustCompile(`(?m)^  (ok|fail|--) +(\S+(?: \S+)?)  `).FindAllStringSubmatch(out, -1) {
		command = append(command, strings.ToLower(m[1]+" "+m[2]))
	}
	if len(page) != 7 || strings.Join(page, "\n") != strings.Join(command, "\n") {
		t.Errorf("the page: %q\nthe command: %q", page, command)
	}

	before := time.Now()
	if a = b.must("connect", line); !strings.HasPrefix(a.Done, "Connected as linux-1. The controller took the first report at ") {
		t.Fatalf("connect: %+v\n%s", a, p.text())
	}
	if s := c.is(host.Up); s.Machine != "linux-1" || s.Address != w.address || s.Since.Before(before) {
		t.Errorf("%+v", s)
	}
	d.measured()
	if text, err := os.ReadFile(c.file("agent.toml")); err != nil || strings.Contains(string(text), "[[drive]]") {
		t.Errorf("a drive came with the code: %s, %v", text, err)
	}
	d.until("the page is over", func() string {
		if a, err := http.Get(b.base); err == nil {
			a.Body.Close()
			return a.Status
		}
		return ""
	})

	// Somebody else's controller, with a code for the same computer.
	other := newDesk(t)
	other.patient()
	w2 := other.way()
	other.controller()
	other.realDoor(w2)
	b.again()
	if !strings.Contains(b.html, "This computer is linux-1 at "+w.address+". A new code takes the place of that connection.") || !strings.Contains(b.html, `value="`+w.address+`"`) {
		t.Errorf("the page of a connected one: %s", b.html)
	}
	code2 := other.invite("linux-1")
	if a := b.check(code2); a.Connect == "" {
		t.Fatalf("check: %+v", a)
	}
	if s := c.status(); s.State != host.Up || s.Address != w.address {
		t.Errorf("a check has changed the connection: %+v", s)
	}
	if a := b.must("connect", code2); !strings.HasPrefix(a.Done, "Connected as linux-1.") {
		t.Fatalf("connect: %+v", a)
	}
	if s := c.is(host.Up); s.Address != w2.address {
		t.Errorf("%+v", s)
	}
	other.measured()

	// The codes are nowhere: not in what the programs have said, not in their words, and not in a file.
	b.stop()
	words, err := os.ReadFile(b.words)
	if err != nil || strings.Count(string(words), `["connect" "--page"]`) != 2 {
		t.Errorf("the commands of the page: %s, %v", words, err)
	}
	all := map[string]string{"the agent": p.text(), "the icon": b.errs.String(), "the words": string(words)}
	filepath.WalkDir(c.dir, func(path string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			text, _ := os.ReadFile(path)
			all[path] = string(text)
		}
		return nil
	})
	for _, code := range []string{code, code2} {
		for where, text := range all {
			if strings.Contains(text, code[len("dmc-join-1."):]) || strings.Contains(text, code[len(code)-28:]) {
				t.Errorf("%s has the code", where)
			}
		}
	}
}

// What was right at the check is not right any more when Connect is pressed.
func TestThePageWhenThingsChange(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	w := d.way()
	d.controller()
	gate := d.realDoor(w)
	c := d.computer("new")
	c.begin("run")
	c.is(host.New)
	b := c.page()

	// The page is closed while it connects: the code is not used up.
	code := d.invite("linux-1")
	if a := b.check(code); a.Connect == "" {
		t.Fatalf("%+v", a)
	}
	ctx, stop := context.WithTimeout(context.Background(), 500*time.Millisecond) // to measure takes longer
	if a, err := b.press(ctx, "connect", code); err == nil {
		t.Fatalf("it was too fast to see anything: %+v", a)
	}
	stop()
	time.Sleep(6 * time.Second) // the command would be done by now
	b.nothing()

	// Somebody else uses the code meanwhile.
	b.again()
	if a := b.check(code); a.Connect == "" {
		t.Fatalf("the code is still good: %+v", a)
	}
	thief := d.computer("thief")
	thief.begin("run")
	thief.is(host.New)
	if out, errs, exit := thief.types(code+"\ny\n", "connect"); exit != 0 {
		t.Fatalf("code %d, %s%s", exit, out, errs)
	}
	a := b.must("connect", code)
	if a.Done != "" || a.Connect != "" || !strings.HasPrefix(a.Error, "This computer cannot connect like this any more. Nothing was changed.") || !strings.Contains(a.step("Invite Code"), "this code was used") {
		t.Errorf("a code that was used: %+v", a)
	}
	b.nothing()

	// The door goes.
	code = d.invite("linux-1")
	if a := b.check(code); a.Connect == "" {
		t.Fatalf("%+v", a)
	}
	gate.kill()
	a = b.must("connect", code)
	if a.Done != "" || a.Connect != "" || !strings.HasPrefix(a.step("Port"), "fail ") || a.step("Identity") != "none Not checked" || !strings.HasPrefix(a.step("This Computer"), "ok ") || len(a.Notes) != 1 || a.Notes[0].Kind != "advice" {
		t.Errorf("without the door: %+v", a)
	}
	b.nothing()
}

// The agent does not run: the code is used up all the same, and that has to be said.
func TestThePageWithoutAnAgent(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	w := d.way()
	d.controller()
	d.realDoor(w)
	c := d.computer("new")
	b := c.page()
	code := d.invite("linux-1")
	b.check(code)
	if a := b.must("connect", code); !strings.HasPrefix(a.Done, "This computer has joined as linux-1, but its agent does not run.") {
		t.Errorf("%+v", a)
	}
	c.begin("run")
	c.is(host.Up)
}

// The SSH server for jobs is looked at, and the drives are named in words. A server that is silent keeps no computer from joining.
func TestThePageOfAComputerWithJobs(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	d.patient()
	w := d.way()
	d.controller()
	d.realDoor(w)
	c := d.computer("new")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			s, err := l.Accept()
			if err != nil {
				return
			}
			io.WriteString(s, "SSH-2.0-test\r\n")
			s.Close()
		}
	}()
	at := l.Addr().String()
	own := "ssh_port = " + at[strings.LastIndex(at, ":")+1:] + "\n\n[[drive]]\nname = \"fast\"\nfolder = '" + filepath.Join(c.dir, "home") + "'\nkind = \"nvme\"\n"
	if err := os.MkdirAll(filepath.Dir(c.file("agent.toml")), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.file("agent.toml"), []byte(own), 0o600); err != nil {
		t.Fatal(err)
	}
	b := c.page()
	code := d.invite("linux-1")
	if a := b.check(code); a.Connect == "" || a.step("Jobs") != "ok SSH server answers on "+at {
		t.Errorf("%+v", a)
	}
	l.Close()
	a := b.check(code)
	if a.Connect == "" || !strings.HasPrefix(a.step("Jobs"), "none None now: the SSH server on "+at+" does not answer: ") || len(a.Notes) != 2 || a.Notes[0].Text != "Drives for jobs: fast (NVMe)" || !strings.HasSuffix(a.Notes[1].Code, " drive") {
		t.Errorf("%+v", a)
	}
}
