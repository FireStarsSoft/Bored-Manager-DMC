package page

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
)

// desk is the page with a computer that does what the test says, and a client that sends what it is told.
type desk struct {
	*testing.T
	o      Options
	page   *Page
	opened []string // the addresses that a browser would have shown
	secret string
	checks atomic.Int32
	joins  atomic.Int32
	client *http.Client
}

func newDesk(t *testing.T, change func(*desk)) *desk {
	d := &desk{T: t, client: &http.Client{Transport: &http.Transport{}, Timeout: 20 * time.Second}}
	d.o = Options{
		Open:  func(address string) error { d.opened = append(d.opened, address); return nil },
		Now:   func() Now { return Now{Command: "dmc-agent connect"} },
		Look:  func(context.Context, string) Answer { return Answer{Machine: "nobody"} },
		Check: func(context.Context, pin.Join) Answer { return Answer{Machine: "win-2"} },
		Connect: func(_ context.Context, _ pin.Join, _ string, begin func() bool) Answer {
			begin()
			return Answer{Done: "connected as win-2."}
		},
	}
	if change != nil {
		change(d)
	}
	check, connect := d.o.Check, d.o.Connect
	d.o.Check = func(ctx context.Context, code pin.Join) Answer { d.checks.Add(1); return check(ctx, code) }
	d.o.Connect = func(ctx context.Context, code pin.Join, machine string, begin func() bool) Answer {
		d.joins.Add(1)
		return connect(ctx, code, machine, begin)
	}
	d.page = New(d.o)
	t.Cleanup(d.page.Close)
	d.show()
	return d
}

func (d *desk) show() {
	d.Helper()
	if err := d.page.Show(); err != nil {
		d.Fatal(err)
	}
	d.secret = ""
}

// address is that of the page that was opened last, and base is it without the token.
func (d *desk) address() string { return d.opened[len(d.opened)-1] }
func (d *desk) base() string    { return d.address()[:strings.LastIndex(d.address(), "/")] }

var secretIn = regexp.MustCompile(`id="secret" value="([A-Z2-7]{26})"`)

// enter opens the page as the browser does.
func (d *desk) enter() (html string) {
	d.Helper()
	status, _, html := d.send("GET", d.address(), nil, "")
	found := secretIn.FindStringSubmatch(html)
	if status != 200 || found == nil {
		d.Fatalf("status %d, %s", status, html)
	}
	d.secret = found[1]
	return html
}

// send sends one request. A header without a value is left out, and Host is one of them.
func (d *desk) send(method, url string, headers map[string]string, body string) (status int, h http.Header, text string) {
	d.Helper()
	status, h, text, err := d.try(context.Background(), method, url, headers, body)
	if err != nil {
		d.Fatal(err)
	}
	return status, h, text
}

func (d *desk) try(ctx context.Context, method, url string, headers map[string]string, body string) (int, http.Header, string, error) {
	r, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		return 0, nil, "", err
	}
	for name, value := range headers {
		if name == "Host" {
			r.Host = value
		} else if value != "" {
			r.Header[name] = strings.Split(value, "\n")
		}
	}
	a, err := d.client.Do(r)
	if err != nil {
		return 0, nil, "", err
	}
	defer a.Body.Close()
	b, err := io.ReadAll(a.Body)
	return a.StatusCode, a.Header, string(b), err
}

func (d *desk) headers() map[string]string {
	return map[string]string{"Origin": d.base(), "Content-Type": "application/json"}
}

func (d *desk) body(code, address string) string {
	b, _ := json.Marshal(request{d.secret, code, address})
	return string(b)
}

// press is what the script of the page does for a button.
func (d *desk) press(what, code, address string) (status int, r reply) {
	d.Helper()
	status, _, text := d.send("POST", d.base()+"/"+what, d.headers(), d.body(code, address))
	if err := json.Unmarshal([]byte(text), &r); err != nil {
		d.Fatalf("status %d, %q: %v", status, text, err)
	}
	return status, r
}

func aCode(t *testing.T) pin.Join {
	t.Helper()
	k, err := pin.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	j, err := pin.NewJoin("192.0.2.10:7443", k.Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func (d *desk) gone(url string) {
	d.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		c, err := net.DialTimeout("tcp", strings.TrimPrefix(url, "http://"), time.Second)
		if err != nil {
			return
		}
		c.Close()
		if time.Now().After(end) {
			d.Fatalf("%s still answers", url)
		}
	}
}

func wait(t *testing.T, what string, c <-chan bool) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(10 * time.Second):
		t.Fatalf("after 10 s: not %s", what)
	}
}

func TestCheckAndConnect(t *testing.T) {
	code := aCode(t)
	var checked, joined pin.Join
	d := newDesk(t, func(d *desk) {
		d.o.Check = func(_ context.Context, j pin.Join) Answer { checked = j; return Answer{Machine: "win-2"} }
		d.o.Connect = func(_ context.Context, j pin.Join, machine string, begin func() bool) Answer {
			if joined = j; machine != "win-2" || !begin() {
				return Answer{Error: "no"}
			}
			return Answer{Done: "connected as win-2."}
		}
	})
	d.enter()
	status, r := d.press("check", code.Code(), code.Address)
	if status != 200 || r.Connect != "Connect as win-2" || checked != code || d.joins.Load() != 0 {
		t.Fatalf("check: %d, %+v", status, r)
	}
	base := d.base()
	if status, r := d.press("connect", code.Code(), code.Address); status != 200 || r.Done != "Connected as win-2." || r.Connect != "" || joined != code {
		t.Fatalf("connect: %d, %+v", status, r)
	}
	d.gone(base)
}

// Whatever comes from somebody else is refused, does nothing, and does not disturb the page either.
func TestWhatIsRefused(t *testing.T) {
	d := newDesk(t, nil)
	code := aCode(t).Code()
	port := d.base()[strings.LastIndex(d.base(), ":"):]
	try := func(what string, want int, method, url string, change map[string]string, body string) {
		t.Helper()
		headers := d.headers()
		if method == "GET" || method == "HEAD" {
			headers = map[string]string{}
		}
		for name, value := range change {
			headers[name] = value
		}
		status, h, text := d.send(method, url, headers, body)
		if status != want {
			t.Errorf("%s: status %d, want %d", what, status, want)
		}
		if strings.Contains(text, code[20:]) || d.secret != "" && strings.Contains(text, d.secret) {
			t.Errorf("%s: it repeats a secret: %s", what, text)
		}
		for name := range h {
			if strings.HasPrefix(name, "Access-Control") {
				t.Errorf("%s: it lets other pages in: %s", what, name)
			}
		}
	}
	for what, host := range map[string]string{"a name": "localhost" + port, "a name of somebody else": "shop.example" + port, "no port": "127.0.0.1", "another port": "127.0.0.1:1", "another address": "127.0.0.2" + port, "a dot": "127.0.0.1." + port} {
		try("the page with Host "+what, 403, "GET", d.address(), map[string]string{"Host": host}, "")
	}
	try("the page for another page", 403, "GET", d.address(), map[string]string{"Origin": "http://shop.example"}, "")
	try("HEAD", 405, "HEAD", d.address(), nil, "")
	try("POST to the page", 405, "POST", d.address(), nil, "")
	try("no token", 404, "GET", d.base()+"/", nil, "")
	try("another token", 404, "GET", d.base()+"/"+strings.Repeat("A", 26), nil, "")
	d.enter() // all that has not used the token up

	good := d.body(code, "")
	for _, act := range []string{"/check", "/connect"} {
		url := d.base() + act
		try("wrong Host", 403, "POST", url, map[string]string{"Host": "localhost" + port}, good)
		for _, origin := range []string{"", "null", "http://shop.example", "http://localhost" + port, "https://127.0.0.1" + port, "http://127.0.0.1", d.base() + "/", d.base() + "\nhttp://shop.example"} {
			try("Origin "+origin, 403, "POST", url, map[string]string{"Origin": origin}, good)
		}
		for what, body := range map[string]string{
			"no secret": `{"code":"` + code + `"}`, "another secret": strings.Replace(good, d.secret, strings.Repeat("A", 26), 1),
			"the token": strings.Replace(good, d.secret, d.address()[len(d.base())+1:], 1),
		} {
			try(what, 403, "POST", url, nil, body)
		}
		try("a form", 415, "POST", url, map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, "secret="+d.secret+"&code="+code)
		try("plain text", 415, "POST", url, map[string]string{"Content-Type": "text/plain"}, good)
		try("no JSON", 400, "POST", url, nil, good[:len(good)-1])
		try("a long one", 413, "POST", url, nil, d.body(strings.Repeat("x", mostBody), ""))
		try("GET", 405, "GET", url, nil, "")
		try("what a browser asks first", 403, "OPTIONS", url, map[string]string{"Origin": "http://shop.example", "Access-Control-Request-Method": "POST"}, "")
	}
	if d.checks.Load() != 0 || d.joins.Load() != 0 {
		t.Errorf("%d checks and %d connections", d.checks.Load(), d.joins.Load())
	}
	if status, r := d.press("check", code, ""); status != 200 || r.Connect == "" {
		t.Errorf("the page itself: %d, %+v", status, r)
	}
}

func TestWhatThePageMayDo(t *testing.T) {
	d := newDesk(t, nil)
	_, h, html := d.send("GET", d.address(), nil, "")
	for name, want := range map[string]string{"X-Frame-Options": "DENY", "Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff", "Content-Type": "text/html; charset=utf-8", "Set-Cookie": ""} {
		if h.Get(name) != want {
			t.Errorf("%s: %q", name, h.Get(name))
		}
	}
	rules := h.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "frame-ancestors 'none'", "form-action 'none'", "base-uri 'none'", "connect-src 'self'"} {
		if !strings.Contains(rules, want) {
			t.Errorf("no %s in %s", want, rules)
		}
	}
	if strings.Contains(rules, "unsafe") || strings.Contains(rules, "http") || strings.Contains(rules, "*") {
		t.Error(rules)
	}
	// Nothing in it comes from elsewhere, and what a form without the script would send has no name.
	for _, no := range []string{" src=", " href=", "url(", "@import", " name=\"code", "https:", " style="} {
		if strings.Contains(html, no) {
			t.Errorf("the page has %q", no)
		}
	}
	if left := strings.ReplaceAll(html, "http://www.w3.org/2000/svg", ""); strings.Contains(left, "http:") {
		t.Error("the page has an address")
	}
	if strings.Contains(html, d.address()[len(d.base())+1:]) {
		t.Error("the page has its token in it")
	}
}

// The second who comes with the token gets no page, and the first one loses his.
func TestTheTokenTwice(t *testing.T) {
	d := newDesk(t, nil)
	d.enter()
	code := aCode(t).Code()
	if _, r := d.press("check", code, ""); r.Connect == "" {
		t.Fatalf("%+v", r)
	}
	base := d.base()
	status, _, html := d.send("GET", d.address(), nil, "")
	if status != 410 || !strings.Contains(html, "This page was opened already") || secretIn.MatchString(html) || strings.Contains(html, "A connection was being made") {
		t.Errorf("%d, %s", status, html)
	}
	d.gone(base)
	if d.joins.Load() != 0 {
		t.Error("it was connected")
	}
}

func TestTheTokenTwiceDuringACheck(t *testing.T) {
	began, stopped := make(chan bool, 1), make(chan bool, 1)
	d := newDesk(t, func(d *desk) {
		d.o.Check = func(ctx context.Context, _ pin.Join) Answer {
			began <- true
			<-ctx.Done()
			stopped <- true
			return Answer{Machine: "win-2"}
		}
	})
	d.enter()
	type end struct {
		status int
		r      reply
	}
	got := make(chan end, 1)
	go func() {
		status, r := d.press("check", aCode(t).Code(), "")
		got <- end{status, r}
	}()
	wait(t, "begun", began)
	if status, _, html := d.send("GET", d.address(), nil, ""); status != 410 || !strings.Contains(html, "opened already") {
		t.Errorf("%d, %s", status, html)
	}
	wait(t, "stopped", stopped)
	if e := <-got; e.status != 410 || !e.r.Over || e.r.Connect != "" {
		t.Errorf("the first page: %+v", e)
	}
}

// Before the code is used up nothing comes of it, and after that it goes on to its end; the second one hears of that.
func TestTheTokenTwiceDuringAConnection(t *testing.T) {
	for _, late := range []bool{false, true} {
		asked, answer, allowed := make(chan bool, 1), make(chan bool, 1), make(chan bool, 1)
		d := newDesk(t, func(d *desk) {
			d.o.Connect = func(ctx context.Context, _ pin.Join, _ string, begin func() bool) Answer {
				if late {
					allowed <- begin()
				}
				asked <- true
				<-answer
				if !late {
					if ctx.Err() == nil {
						t.Error("it does not hear of the end")
					}
					allowed <- begin()
					return Answer{Error: "nothing was changed"}
				}
				return Answer{Done: "connected"}
			}
		})
		d.enter()
		code := aCode(t).Code()
		d.press("check", code, "")
		got := make(chan reply, 1)
		go func() { _, r := d.press("connect", code, ""); got <- r }()
		wait(t, "asked", asked)
		_, _, html := d.send("GET", d.address(), nil, "")
		if !strings.Contains(html, "opened already") || strings.Contains(html, "A connection was being made") != late {
			t.Errorf("late %v: %s", late, html)
		}
		answer <- true
		if yes := <-allowed; yes != late {
			t.Errorf("late %v: it may begin: %v", late, yes)
		}
		if r := <-got; late && r.Done != "Connected" || !late && (!r.Over || r.Error != "Nothing was changed") {
			t.Errorf("late %v: the first page hears %+v", late, r)
		}
	}
}

// The menu opens the page again: the one before is of no use any more, and its secret neither.
func TestTwoPages(t *testing.T) {
	d := newDesk(t, nil)
	d.enter()
	old, secret := d.base(), d.secret
	d.show()
	d.gone(old)
	d.enter()
	if d.base() == old || d.secret == secret {
		t.Error("the new page is the old one")
	}
	fresh := d.secret
	d.secret = secret
	if status, _ := d.press("check", aCode(t).Code(), ""); status != 403 {
		t.Errorf("the old secret: %d", status)
	}
	d.secret = fresh
	if status, r := d.press("check", aCode(t).Code(), ""); status != 200 || r.Connect == "" {
		t.Errorf("the new page: %d, %+v", status, r)
	}
}

func TestAnOldPage(t *testing.T) {
	d := newDesk(t, func(d *desk) { d.o.times = usualTimes; d.o.times.life = 300 * time.Millisecond })
	d.enter()
	base := d.base()
	time.Sleep(300 * time.Millisecond)
	d.gone(base)
	if usualTimes.life != 15*time.Minute {
		t.Error("a page lives for", usualTimes.life)
	}
}

// Somebody closes the page while it works.
func TestAPageThatIsClosedHalfWay(t *testing.T) {
	began, stopped, may := make(chan bool, 1), make(chan bool, 1), make(chan bool)
	hold := true
	early := true
	d := newDesk(t, func(d *desk) {
		d.o.Check = func(ctx context.Context, _ pin.Join) Answer {
			if hold {
				began <- true
				<-ctx.Done()
				stopped <- true
			}
			return Answer{Machine: "win-2"}
		}
		d.o.Connect = func(ctx context.Context, _ pin.Join, _ string, begin func() bool) Answer {
			if !early && !begin() {
				t.Error("it may not begin")
			}
			began <- true
			<-ctx.Done()
			if early && begin() {
				t.Error("it begins without a page")
			}
			if <-may; early {
				return Answer{Error: "nothing"}
			}
			stopped <- true
			return Answer{Done: "connected"}
		}
	})
	d.enter()
	code := aCode(t).Code()
	leave := func(what string) {
		t.Helper()
		ctx, stop := context.WithCancel(context.Background())
		over := make(chan bool, 1)
		go func() { d.try(ctx, "POST", d.base()+"/"+what, d.headers(), d.body(code, "")); over <- true }()
		wait(t, "begun", began)
		stop()
		wait(t, "left", over)
	}
	leave("check")
	wait(t, "stopped", stopped)
	hold = false
	if status, _ := d.press("connect", code, ""); status != 409 {
		t.Errorf("a check without an end counts: %d", status)
	}
	d.press("check", code, "")
	leave("connect")
	may <- true
	// The same page can still do it, when the browser brings it back.
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, r := d.press("check", code, ""); r.Connect != "" {
			break
		} else if time.Now().After(end) {
			t.Fatalf("%+v", r)
		}
	}
	early = false
	base := d.base()
	leave("connect")
	may <- true
	wait(t, "at its end", stopped)
	d.gone(base)
}

// Only what was checked last, and was good, can be connected.
func TestConnectNeedsTheCheck(t *testing.T) {
	good := true
	d := newDesk(t, func(d *desk) {
		d.o.Check = func(context.Context, pin.Join) Answer {
			if good {
				return Answer{Machine: "win-2"}
			}
			return Answer{Steps: []host.Step{{Name: "Port", State: host.StepFail, Text: "7443 is closed"}}}
		}
		d.o.Connect = func(context.Context, pin.Join, string, func() bool) Answer { return Answer{Error: "it is away"} }
	})
	d.enter()
	a, b := aCode(t), aCode(t)
	refused := func(what string, code, address string) {
		t.Helper()
		before := d.joins.Load()
		if status, r := d.press("connect", code, address); status != 409 || !strings.HasPrefix(r.Error, "Check first.") || d.joins.Load() != before {
			t.Errorf("%s: %d, %+v", what, status, r)
		}
	}
	refused("without a check", a.Code(), "")
	d.press("check", a.Code(), "")
	refused("another code", b.Code(), "")
	refused("another address", a.Code(), "192.0.2.11:7443")
	refused("no code", "", a.Address)
	d.press("check", "", a.Address)
	refused("only an address was checked", a.Code(), "")
	d.press("check", a.Code(), "")
	good = false
	if _, r := d.press("check", a.Code(), ""); r.Connect != "" {
		t.Errorf("%+v", r)
	}
	refused("the last check was not good", a.Code(), "")
	good = true
	d.press("check", a.Code(), "")
	if status, r := d.press("connect", a.Code(), ""); status != 200 || r.Error != "It is away" || r.Connect != "" {
		t.Errorf("one that fails: %d, %+v", status, r)
	}
	refused("again without a check", a.Code(), "")
}

func TestOneThingAtATime(t *testing.T) {
	began, go_on := make(chan bool, 2), make(chan bool)
	first := atomic.Bool{}
	first.Store(true)
	d := newDesk(t, func(d *desk) {
		d.o.Check = func(ctx context.Context, _ pin.Join) Answer {
			if first.CompareAndSwap(true, false) {
				began <- true
				<-ctx.Done()
			}
			return Answer{Machine: "win-2"}
		}
		d.o.Connect = func(context.Context, pin.Join, string, func() bool) Answer {
			began <- true
			<-go_on
			return Answer{Done: "x"}
		}
	})
	d.enter()
	code := aCode(t).Code()
	old := make(chan int, 1)
	go func() { status, _ := d.press("check", aCode(t).Code(), ""); old <- status }()
	wait(t, "begun", began)
	if status, r := d.press("check", code, ""); status != 200 || r.Connect == "" {
		t.Errorf("a new check: %d, %+v", status, r)
	}
	if status := <-old; status != 409 {
		t.Errorf("the one before: %d", status)
	}
	go func() { status, _ := d.press("connect", code, ""); old <- status }()
	wait(t, "connecting", began)
	for _, what := range []string{"check", "connect"} {
		if status, _ := d.press(what, code, ""); status != 409 {
			t.Errorf("%s meanwhile: %d", what, status)
		}
	}
	go_on <- true
	if status := <-old; status != 200 || d.joins.Load() != 1 {
		t.Errorf("%d, %d connections", status, d.joins.Load())
	}
}

// Somebody pastes all that dmc agent add has printed. Only the code is used, and nothing of the rest comes back.
func TestAWholeLine(t *testing.T) {
	code := aCode(t)
	windows := `powershell -NoProfile -Command "cd ~; curl.exe -fsSo dmc-agent.exe http://192.0.2.10:7443/w; if ((Get-FileHash dmc-agent.exe).Hash -eq 'AB12') { .\dmc-agent.exe install --join ` + code.Code() + ` --jobs AAAAC3Nz } else { 'Not the file' }"` + "\r\n"
	linux := "cd ~ && rm -f dmc-agent && u=http://192.0.2.10:7443/l && (curl -fsS $u || wget -qO- $u) > dmc-agent && echo '" + strings.Repeat("ab", 32) +
		"  dmc-agent' | sha256sum -c && chmod +x dmc-agent && ./dmc-agent install --join " + code.Code() + " --jobs AAAAC3Nz\n"
	for _, line := range []string{windows, linux, "  " + code.Code() + "\n"} {
		var got pin.Join
		d := newDesk(t, func(d *desk) {
			d.o.Check = func(_ context.Context, j pin.Join) Answer { got = j; return Answer{Machine: "win-2"} }
		})
		d.enter()
		body := strings.TrimSuffix(d.body(line, ""), "}") + `,"drive":"D:","drives":["D:"],"machine":"shop"}`
		status, _, text := d.send("POST", d.base()+"/check", d.headers(), body)
		if status != 200 || got != code || !strings.Contains(text, "Connect as win-2") {
			t.Errorf("%d, %s", status, text)
		}
		for _, no := range []string{"dmc-join-", "AAAAC3Nz", "powershell", "D:", code.Secret.Text()} {
			if strings.Contains(text, no) {
				t.Errorf("the answer has %q in it: %s", no, text)
			}
		}
	}
}

func TestWrongFields(t *testing.T) {
	d := newDesk(t, nil)
	d.enter()
	code := aCode(t).Code()
	for _, c := range []struct{ what, code, address, want string }{
		{"nothing", " ", "", "Paste the code first"},
		{"a line without a code", "sudo rm secret-word", "", "There is no join code in this text."},
		{"a slip", code[:30] + "x" + code[31:], "", "A character of the join code is wrong"},
		{"a part", code[:len(code)-9], "", "A character of the join code is wrong"},
		{"the code as an address", "", code, "A code belongs into the field Invite Code"},
		{"no address", "", "secret-word", "This is not the address of a controller."},
		{"another address", code, "192.0.2.11:7443", "This code is for the controller at 192.0.2.10:7443."},
	} {
		status, r := d.press("check", c.code, c.address)
		if status != 200 || !strings.HasPrefix(r.Error, c.want) || r.Connect != "" || strings.Contains(r.Error, "secret-word") || strings.Contains(r.Error, code[20:60]) {
			t.Errorf("%s: %d, %+v", c.what, status, r)
		}
	}
	if d.checks.Load() != 0 {
		t.Error("it was checked")
	}
	if status, r := d.press("check", "", "192.0.2.10:7443"); status != 200 || r.Error != "" || r.Connect != "" {
		t.Errorf("an address alone: %d, %+v", status, r)
	}
}

// A check may take longer than a request to arrive.
func TestASlowCheck(t *testing.T) {
	d := newDesk(t, func(d *desk) {
		d.o.times = times{life: time.Minute, most: time.Minute, read: 100 * time.Millisecond, write: 100 * time.Millisecond}
		d.o.Check = func(ctx context.Context, _ pin.Join) Answer {
			select {
			case <-ctx.Done():
				return Answer{Error: "cut"}
			case <-time.After(700 * time.Millisecond):
				return Answer{Machine: "win-2"}
			}
		}
	})
	d.enter()
	if _, r := d.press("check", aCode(t).Code(), ""); r.Connect == "" {
		t.Errorf("%+v", r)
	}
}

func TestTooManyConnections(t *testing.T) {
	d := newDesk(t, func(d *desk) { d.o.times = usualTimes; d.o.times.read = 2 * time.Second })
	to := strings.TrimPrefix(d.base(), "http://")
	var all []net.Conn
	for range mostGuests + 4 {
		c, err := net.Dial("tcp", to)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		all = append(all, c)
	}
	var closed atomic.Int32
	var looks sync.WaitGroup
	for _, c := range all {
		looks.Go(func() {
			c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			var late net.Error
			if _, err := c.Read(make([]byte, 1)); !errors.As(err, &late) || !late.Timeout() {
				closed.Add(1)
			}
		})
	}
	if looks.Wait(); closed.Load() != 4 {
		t.Errorf("%d are closed at once", closed.Load())
	}
	for _, c := range all { // those that say nothing go by themselves, and leave their place
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		c.Read(make([]byte, 1))
	}
	d.enter()
}

func TestALongHead(t *testing.T) {
	d := newDesk(t, nil)
	c, err := net.Dial("tcp", strings.TrimPrefix(d.base(), "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	go c.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\nCookie: " + strings.Repeat("x", 2*mostHead)))
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, _ := bufio.NewReader(c).ReadString('\n')
	if line != "" && !strings.Contains(line, " 431 ") { // or the connection is reset before it can be read
		t.Errorf("%q", line)
	}
}

func TestNobodyElse(t *testing.T) {
	yes := atomic.Bool{}
	d := newDesk(t, func(d *desk) { d.o.mine = func(net.Conn) bool { return yes.Load() } })
	if status, _, text, err := d.try(context.Background(), "GET", d.address(), nil, ""); err == nil {
		t.Errorf("%d, %s", status, text)
	}
	yes.Store(true)
	d.enter() // the token is still good
}

func TestNoBrowser(t *testing.T) {
	address := ""
	p := New(Options{Open: func(a string) error { address = a; return errors.New("none is here") }})
	err := p.Show()
	if err == nil || !strings.Contains(err.Error(), "none is here") || strings.Contains(err.Error(), address[len("http://"):]) {
		t.Error(err)
	}
	d := &desk{T: t}
	d.gone(address[:strings.LastIndex(address, "/")])
}

var (
	unseen = regexp.MustCompile(`(?s)<head>.*</head>|<noscript>.*?</noscript>|<script>.*</script>`)
	hint   = regexp.MustCompile(`placeholder="([^"]*)"[^>]*>`)
	block  = regexp.MustCompile(`</?(h1|p|label|textarea|input|button|div|form)\b[^>]*>`)
	tag    = regexp.MustCompile(`<[^>]*>`)
)

// seen is the text of a page as somebody reads it, with what stands in an empty field in brackets.
func seen(html string) string {
	html = unseen.ReplaceAllString(html, "")
	html = hint.ReplaceAllString(html, ">\n[$1]\n")
	html = tag.ReplaceAllString(block.ReplaceAllString(html, "\n"), "")
	html = strings.NewReplacer("&hellip;", `\u2026`, "&lt;", "<", "&gt;", ">", "&#34;", `"`, "&#39;", "'", "&amp;", "&").Replace(html)
	var lines []string
	for line := range strings.Lines(html) {
		if line = strings.TrimSpace(line); line != "" && line != ">" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// said is an answer as the script of the page writes it.
func said(r reply) string {
	var b bytes.Buffer
	for _, s := range r.Steps {
		b.WriteString(s.Mark + " | " + s.Name + " | " + s.Text + "\n")
	}
	for _, n := range r.Notes {
		b.WriteString(n.Text + n.Code + n.After + "\n")
	}
	if r.Connect != "" {
		b.WriteString(r.Connect + "\n")
	}
	return b.String()
}

// page.txt has the page as it was drawn, word for word but for the path of the program. The steps are given here in the words of the command.
func TestThePageAsDrawn(t *testing.T) {
	b, err := os.ReadFile("testdata/page.txt")
	if err != nil {
		t.Fatal(err)
	}
	drawn := map[string]string{}
	for _, part := range strings.Split(strings.TrimPrefix(string(b), "== "), "\n== ") {
		title, lines, _ := strings.Cut(part, "\n")
		drawn[title] = strings.TrimSpace(lines) + "\n"
	}
	good := []host.Step{{Name: "Address", State: "ok", Text: "192.0.2.10"}, {Name: "Port", State: "ok", Text: "7443 answers in 2 ms"}, {Name: "Identity", State: "ok", Text: "the controller of this code, door 0.3.0"},
		{Name: "Controller", State: "ok", Text: "runs"}, {Name: "Invite code", State: "ok", Text: "for win-2, 11 min left; checking does not use it up"}, {Name: "This computer", State: "ok", Text: "16 threads, 64 GiB of RAM, 96 GiB of disk free on C:"},
		{Name: "Jobs", State: "none", Text: "none, only measured"}}
	over, stop := context.WithCancel(t.Context())
	stop() // so nothing goes out, and the steps are those of a port where nobody answers
	closed, _ := host.Port(over, "192.0.2.10:7443")
	closed = append(closed, []host.Step{{Name: "Identity", State: "none", Text: "not checked"}, {Name: "Controller", State: "none", Text: "not checked"},
		{Name: "Invite code", State: "none", Text: "not checked"}, {Name: "This computer", State: "ok", Text: "16 threads, 64 GiB of RAM, 208 GiB of disk free on D:"}, {Name: "Jobs", State: "ok", Text: "SSH server answers on 127.0.0.1:7422"}}...)
	got := map[string]string{
		"paste the code": strings.Replace(seen(blank(Now{}, "x", time.Minute)), "<name>", "win-2", 1),
		"check, then connect": said(written(Answer{Steps: good, Machine: "win-2", Notes: []Note{
			{Text: "This computer will be measured. For jobs, type ", Code: "dmc agent add win-2", After: " on your PC and paste its line into a terminal here."}}})),
		"when the port is closed": said(written(Answer{Steps: closed, Notes: []Note{
			{Kind: Set, Text: "Drives for jobs: D (NVMe), E (HDD)"}, {Text: "To change them, type in a terminal here: ", Code: `D:\apps\dmc-agent.exe drive`},
			{Kind: Advice, Text: "Does dmc-door run on the controller, and does the firewall there let this network in on port 7443?"}}})),
	}
	if !reflect.DeepEqual(got, drawn) {
		for title := range drawn {
			if got[title] != drawn[title] {
				t.Errorf("%s:\n%s\nwant\n%s", title, got[title], drawn[title])
			}
		}
		if len(got) != len(drawn) {
			t.Error("not all is tried")
		}
	}
}

func TestAPageOfAConnection(t *testing.T) {
	html := blank(Now{Machine: `win-2"><b>`, Address: "192.0.2.10:7443", Command: `& 'C:\a b\dmc-agent.exe' connect`}, "x", time.Minute)
	if strings.Contains(html, "<b>") || !strings.Contains(html, `value="192.0.2.10:7443"`) {
		t.Error(html)
	}
	if text := seen(html); !strings.Contains(text, `This computer is win-2"><b> at 192.0.2.10:7443. A new code takes the place of that connection.`+"\n") {
		t.Error(text)
	}
}
