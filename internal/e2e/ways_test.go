package e2e

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// The ways of the data of a job, with a real controller, door and agent. ssh is this program: to lab-1 it starts dmc on the socket
// $DMC_TEST_WAYS, and to linux-1 it goes where its options say. What it was asked for stands in the file ways of that computer, and in
// the file signs each time that dmc has signed in to lab-1 with it, and what for. A real one signs in there too when the data goes past dmc; this
// one spares that.
const (
	waysOf = "DMC_TEST_WAYS"
	broken = "broken" // while this file is there, the ssh for jobs fails
	cut    = "cut"    // the last connection to the ssh server of linux-1 did not come to its end
)

// standKnown is ssh -G: linux-1 is behind the door.
func standKnown([]string) int {
	fmt.Print("hostname linux-1\nproxycommand dmc connect linux-1\nhostkeyalias linux-1-jobs\n")
	return 0
}

func standWays(args []string) int {
	socket, base := os.Getenv(waysOf), os.Getenv("DMC_TEST_THERE")
	if socket == "" {
		return standThere(args)
	}
	rest, options := args, map[string]string{}
	for len(rest) > 1 && rest[0] == "-o" {
		if key, value, _ := strings.Cut(rest[1], "="); options[key] == "" { // the first one counts
			options[key] = value
		}
		rest = rest[2:]
	}
	if len(rest) > 1 && rest[0] == "lab-1" { // a shell reads the words there
		words := strings.Fields(strings.Join(rest[2:], " "))
		for i := range words {
			words[i] = strings.Trim(words[i], "'")
		}
		what := "commands"
		if slices.Contains(words, "--direct") {
			what = "question"
		}
		note(base, "signs", what)
		cmd := exec.Command(rest[1], append(words, "--socket", socket)...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		cmd.Run()
		return cmd.ProcessState.ExitCode()
	}
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if name != "fast" {
		name = "usual"
	}
	direct := options["ProxyCommand"] == "none"
	switch {
	case direct && options["StrictHostKeyChecking"] == "yes":
		name += " direct"
	case strings.Contains(options["ProxyCommand"], "'connect' '--pass'"):
		name += " past dmc"
	case options["ProxyCommand"] != "":
		name += " wrong"
	}
	note(base, "ways", name)
	if _, err := os.Stat(filepath.Join(base, broken)); err == nil && strings.HasPrefix(name, "fast") {
		fmt.Fprintln(os.Stderr, "this ssh is broken")
		return 255
	}
	if !direct {
		return standThere(args)
	}
	conn, err := net.Dial("tcp4", net.JoinHostPort(options["HostName"], options["Port"]))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 255
	}
	r := bufio.NewReader(conn)
	fmt.Fprint(conn, "SSH-2.0-client\r\n")
	if line, _ := r.ReadString('\n'); line != greeting {
		return 255
	}
	go func() {
		io.Copy(conn, os.Stdin)
		conn.(*net.TCPConn).CloseWrite()
	}()
	io.Copy(os.Stdout, r)
	if _, err := os.Stat(filepath.Join(base, cut)); err == nil {
		os.Remove(filepath.Join(base, cut))
		fmt.Fprintln(os.Stderr, "the connection was reset")
		return 255
	}
	return 0
}

// note adds a line to a file of a computer.
func note(base, file, text string) {
	if f, err := os.OpenFile(filepath.Join(base, file), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintln(f, text)
		f.Close()
	}
}

// jobServer is the ssh server for jobs of a computer whose folder is there. Who has said a line gets dmc-agent job.
func (d *desk) jobServer(there string) (port int) {
	d.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		d.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	d.Cleanup(func() { stop(); l.Close() })
	self := d.self()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.WriteString(c, greeting)
				r := bufio.NewReader(c)
				if _, err := r.ReadString('\n'); err != nil {
					return
				}
				job := "~/.local/bin/dmc-agent job"
				if runtime.GOOS == "windows" {
					job = `"%LocalAppData%\dmc-agent\dmc-agent.exe" job`
				}
				cmd := exec.CommandContext(ctx, self, "-T", "linux-1", job)
				cmd.Env = append(os.Environ(), "DMC_TEST_THERE="+there)
				in, _ := cmd.StdinPipe()
				cmd.Stdout = c
				if cmd.Start() != nil {
					return
				}
				go func() { io.Copy(in, r); in.Close() }()
				if cmd.Wait() != nil {
					os.WriteFile(filepath.Join(there, cut), nil, 0o600)
				}
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

// ways are those that were tried since the last time.
func (c *place) ways() string { return c.noted("ways") }

// noted takes the lines of a file away, see note.
func (c *place) noted(file string) string {
	b, _ := os.ReadFile(filepath.Join(c.dir, file))
	os.Remove(filepath.Join(c.dir, file))
	return strings.ReplaceAll(strings.TrimSpace(string(b)), "\n", ", ")
}

func TestTheWaysOfAJob(t *testing.T) {
	t.Parallel()
	d := newDesk(t)
	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()
	ssh := d.jobServer(filepath.Join(d.dir, "there"))
	usual := fmt.Sprintf("ssh_port = %d\n", ssh)
	d.sshThere()
	d.patient()
	text, err := os.ReadFile(filepath.Join(d.dir, "cluster.toml"))
	if err != nil {
		t.Fatal(err)
	}
	d.write("cluster.toml", strings.Replace(string(text), `holder_lost = "30s"`, `holder_lost = "10s"`, 1))               // attach and stop wait for that
	c := d.thereAt(usual+fmt.Sprintf("direct_port = %d\n", port), func(w *way) *process { return d.standDoor(w, "15m") }) // quick as the agent is
	d.standing()
	b, err := os.ReadFile(c.file("agent.toml"))
	if err != nil {
		t.Fatal(err)
	}
	on := string(b)
	// turned waits until the controller has heard from the agent whether direct connections are on.
	turned := func(on bool) {
		t.Helper()
		d.until(fmt.Sprintf("linux-1 is open, and direct connections there: %v", on), func() string {
			if m := d.queue().Machines[0]; !m.Open || m.Direct != on {
				return fmt.Sprintf("%+v", m)
			}
			return ""
		})
	}
	turned(true)

	fast := filepath.Join(d.dir, "fast.exe")
	if err := os.Link(d.self(), fast); err != nil {
		b, err := os.ReadFile(d.self())
		if err == nil {
			err = os.WriteFile(fast, b, 0o700)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	config := func(ssh string) string {
		return fmt.Sprintf("machine = \"win-1\"\ncontroller = \"lab-1\"\nprogram = '%s'\nssh_for_jobs = '%s'\n", filepath.ToSlash(dmc), ssh)
	}
	d.write("fast.toml", config(fast))
	d.write("missing.toml", config(filepath.Join(d.dir, "none.exe")))
	sends := func(config string, args ...string) *process {
		t.Helper()
		p := &process{d: d, ended: make(chan struct{})}
		p.cmd = d.command(context.Background(), config, args...)
		p.cmd.Env = append(p.cmd.Env, "DMC_TEST_THERE="+c.dir, waysOf+"="+d.socket, "PATH="+filepath.Join(d.dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
		p.cmd.Stdin = strings.NewReader("a script from here")
		ownGroup(p.cmd)
		return c.watch(p)
	}
	run := func(config, label string) *process {
		t.Helper()
		return sends(config, append([]string{"run", "--project", c.project, "--name", label, "--desc", "Over there", "--cpus", "0.1", "--mem", "64m", "--runner", "linux-1", "--there"}, d.work(label)...)...)
	}
	tried := func(what, want string) {
		t.Helper()
		if got := c.ways(); got != want {
			t.Errorf("%s: it has tried %s, want %s", what, got, want)
		}
	}
	// signs is how often ssh has signed in to the controller since the last time, and what for.
	signs := func(what, want string) {
		t.Helper()
		if got := c.noted("signs"); got != want {
			t.Errorf("%s: it has signed in for %s, want %s", what, got, want)
		}
	}
	// whole is a job to its end, whose command must have run once, over these ways.
	whole := func(config, label, want string, says ...string) {
		t.Helper()
		p := run(config, label)
		if env := d.begins(label); env["stdin"] != "a script from here" {
			t.Errorf("%s: %v", label, env)
		}
		d.end(label, 7)
		p.ends(7, "started=yes state=released exit=7 code=0")
		if !strings.Contains(p.out.String(), "the work is done") {
			t.Errorf("%s: %s", label, p.out.String())
		}
		for _, text := range says {
			if strings.Count(p.text(), text) != 1 {
				t.Errorf("%s: %q is not there once:\n%s", label, text, p.text())
			}
		}
		if len(says) == 0 && (strings.Contains(p.text(), "direct") || strings.Contains(p.text(), "ssh for jobs")) {
			t.Errorf("%s: %s", label, p.text())
		}
		tried(label, want)
	}

	whole("fast.toml", "direct", "fast direct")
	signs("direct", "commands, question")

	// Its line breaks under a job. The next one is through the door, and the job has not noticed.
	p := run("fast.toml", "breaks")
	id := p.id()
	d.begins("breaks")
	c.carries(1)
	c.cutThere()
	d.until("the line is up again", func() string {
		if !strings.Contains(p.text(), "the line is up again") {
			return "it has said: " + p.text()
		}
		return ""
	})
	d.end("breaks", 3)
	p.ends(3, "started=yes state=released exit=3 code=0")
	p.says("the direct connection to linux-1 was cut. From here on the data goes through the controller")
	tried("a line that breaks", "fast direct, fast past dmc")
	d.ended(id, view.ResultFailed)

	// dmc is killed, and somebody comes back to the job; and ends another one, for which a word is enough.
	p = run("fast.toml", "left")
	id = p.id()
	d.begins("left")
	p.kill()
	a := sends("fast.toml", "attach", id)
	d.until("it to be there", func() string {
		if !strings.Contains(a.text(), "from its beginning") {
			return "it has said: " + a.text()
		}
		return ""
	})
	d.until("attach has connected twice: for the list, and to the command", func() string {
		b, _ := os.ReadFile(filepath.Join(c.dir, "ways"))
		if n := strings.Count(string(b), "\n"); n < 3 {
			return fmt.Sprintf("%d connections, with that of the run", n)
		}
		return ""
	})
	if got := c.ways(); !strings.HasPrefix(got, "fast direct, fast direct, fast direct") || strings.Contains(got, "past") || strings.Contains(got, "usual") {
		t.Errorf("attach: it has tried %s", got)
	}
	stop := sends("fast.toml", "stop", id)
	if code := stop.code(); code != 0 {
		t.Errorf("stop: code %d, %s", code, stop.text())
	}
	a.code()
	if got := c.ways(); got == "" || strings.Contains(got, "direct") || strings.Contains(got, "usual") {
		t.Errorf("stop: it has tried %s", got)
	}
	d.ended(id, view.ResultFailed)

	// Only the usual ssh gets in over there, and it does so directly.
	c.desk.write(filepath.Join("there", broken), "")
	whole("fast.toml", "key", "fast direct, usual direct", "the ssh for jobs in client.toml does not get to linux-1, and the usual one takes its place: this ssh is broken")
	if err := os.Remove(filepath.Join(c.dir, broken)); err != nil {
		t.Fatal(err)
	}

	// Another program has the port.
	d.until("the port is closed", func() string { // it was open for the question of attach
		if free, err = net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
			return err.Error()
		}
		return ""
	})
	c.noted("signs")
	whole("fast.toml", "busy", "fast past dmc", "no direct connection to linux-1, so the data goes through the controller: linux-1 says: port")
	signs("busy", "commands, question")
	free.Close()

	// Somebody turns it off while the agent works: then nobody asks, and nothing is said about it. And the ssh for jobs breaks, or is not there.
	c.lists(strings.Replace(on, fmt.Sprintf("direct_port = %d\n", port), "", 1))
	turned(false)
	whole("fast.toml", "off", "fast past dmc")
	signs("off", "commands")             // as if there were no direct connections: none more
	p = sends("fast.toml", "attach", id) // to a job that has ended, only to see its way
	p.code()
	if got := c.ways(); !strings.HasPrefix(got, "fast past dmc") || strings.Contains(got, "direct") || strings.Contains(p.text(), "direct") {
		t.Errorf("attach while it is off: it has tried %s, and says %s", got, p.text())
	}
	if got := c.noted("signs"); strings.Contains(got, "question") {
		t.Errorf("attach while it is off: it has signed in for %s", got)
	}
	c.desk.write(filepath.Join("there", broken), "")
	whole("fast.toml", "broken", "fast past dmc, usual", "the ssh for jobs in client.toml does not get to linux-1, and the usual one takes its place: this ssh is broken")
	whole("missing.toml", "missing", "usual", "the ssh for jobs in client.toml does not get to linux-1, and the usual one takes its place")
	p = sends("fast.toml", "stop", id) // of a job that has ended, only to see its way
	p.code()
	if got := strings.Split(c.ways(), ", "); !slices.Equal(got[:min(2, len(got))], []string{"fast past dmc", "usual"}) {
		t.Errorf("stop with a broken ssh: it has tried %q", got)
	}
	if err := os.Remove(filepath.Join(c.dir, broken)); err != nil {
		t.Fatal(err)
	}
	if got := c.noted("signs"); strings.Contains(got, "question") {
		t.Errorf("while it is off: it has signed in for %s", got)
	}

	// And on again: the next command asks.
	c.lists(on)
	turned(true)
	whole("fast.toml", "again", "fast direct")
	signs("again", "commands, question")
}
