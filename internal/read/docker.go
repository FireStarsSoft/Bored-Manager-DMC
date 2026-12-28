package read

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

const (
	dockerEvery = time.Minute            // asked again after this time also when nothing seems to have changed
	dockerAgain = 2 * Usual              // for so long it is asked again, while the kernel has one more than it
	dockerPause = 900 * time.Millisecond // between two such questions: about a second
	dockerWait  = 2 * time.Second        // for all answers of one round: the other numbers must not come too late because of Docker
	dockerMost  = 16 << 20               // bytes of one answer
)

// docker asks Docker, and keeps what it said about its containers: asking takes it far longer than reading the kernel. It belongs
// to the goroutine of its Reader.
type docker struct {
	client *http.Client

	asked   time.Time // zero: ask in any case
	running []string  // the containers that the kernel had then
	again   time.Time // until then it is still asked because they did not agree
	id      string    // of Docker
	list    []Container
	last    []Container // of the last round, with what the kernel says
}

func newDocker(dial func(ctx context.Context) (net.Conn, error)) *docker {
	return &docker{client: &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
			// Mostly it is asked once a minute. No connection stays open for that.
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// name adds what Docker knows to the containers that the kernel has, and those that are stopped.
//
// The kernel was asked first, and Docker says "created" for a moment after the cgroup is there. So a container with a cgroup runs,
// whatever Docker says. One without runs when Docker says so: it may have its cgroup in another place.
func (d *docker) name(ctx context.Context, r *Round, now time.Time, fresh bool) {
	seen := map[string]Container{}
	for _, c := range r.Containers {
		seen[c.ID] = c
	}
	r.Containers, d.last = nil, nil
	running := slices.Sorted(maps.Keys(seen))
	due := fresh || d.asked.IsZero() || now.Sub(d.asked) >= dockerEvery || !slices.Equal(running, d.running)
	// While one runs whose cgroup is somewhere else, others like it can come and go, and the kernel shows nothing of it.
	hidden := now.Sub(d.asked) >= Usual-Jitter && slices.ContainsFunc(d.list, func(c Container) bool { return c.Running && !seen[c.ID].Running })
	again := !now.After(d.again) && now.Sub(d.asked) >= dockerPause
	if due || hidden || again {
		if err := d.ask(ctx); err != nil {
			d.asked = time.Time{}
			r.NoDocker = err
			return
		}
		d.asked, d.running = now, running
		// Docker was too early for a container that starts. When it never comes to know it, this has an end.
		if due {
			d.again = now.Add(dockerAgain + Jitter)
		}
		if d.agrees(running) {
			d.again = time.Time{}
		}
	}
	r.Docker = d.id
	for _, c := range d.list {
		k := seen[c.ID]
		c.Running = c.Running || k.Running
		c.New, c.Measured, c.Use, c.Limit, c.OOM = k.New, k.Measured, k.Use, k.Limit, k.OOM
		r.Containers = append(r.Containers, c)
	}
	d.last = r.Containers
}

// agrees tells whether the containers that run are the same for Docker and for the kernel.
func (d *docker) agrees(running []string) bool {
	var said []string
	for _, c := range d.list {
		if c.Running {
			said = append(said, c.ID)
		}
	}
	slices.Sort(said)
	return slices.Equal(said, running)
}

// ask gets the identity of Docker and all its containers.
func (d *docker) ask(ctx context.Context) error {
	wait := dockerWait
	if end, ok := ctx.Deadline(); ok {
		wait = min(wait, time.Until(end)/2)
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	base, err := d.base(ctx)
	if err != nil {
		return err
	}
	var info struct{ ID, OSType string }
	if err := d.call(ctx, http.MethodGet, base+"/info", nil, &info); err != nil {
		return err
	}
	if info.ID == "" {
		return errors.New("Docker does not say its ID")
	}
	if info.OSType != "linux" {
		return fmt.Errorf("Docker runs containers of %q, only those of linux can be read", info.OSType)
	}
	var found []struct {
		ID     string `json:"Id"`
		Names  []string
		Labels map[string]string
		State  string
	}
	if err := d.call(ctx, http.MethodGet, base+"/containers/json?all=1", nil, &found); err != nil {
		return err
	}
	list := make([]Container, 0, len(found))
	for _, f := range found {
		if !isID(f.ID) {
			continue
		}
		c := Container{ID: f.ID, Job: f.Labels["dmc.job"], Compose: f.Labels["com.docker.compose.project"]}
		c.Running = f.State == "running" || f.State == "paused" || f.State == "restarting"
		for _, n := range f.Names {
			// A name with one more slash is what another container calls it.
			if n = strings.TrimPrefix(n, "/"); !strings.Contains(n, "/") {
				c.Name = n
				break
			}
		}
		list = append(list, c)
	}
	d.id, d.list = info.ID, list
	return nil
}

var version = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}$`)

// base asks which version of the API Docker speaks, and returns what the addresses begin with. The host stands for nothing: the
// connection is there already.
func (d *docker) base(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/_ping", nil)
	if err != nil {
		return "", err
	}
	res, err := d.client.Do(req)
	if err != nil {
		return "", plain(err)
	}
	defer res.Body.Close()
	v := res.Header.Get("Api-Version")
	if res.StatusCode != http.StatusOK || !version.MatchString(v) {
		return "", fmt.Errorf("Docker is not ready: %s", res.Status)
	}
	return "http://docker/v" + v, nil
}

// call sends one request. in and out are JSON.
func (d *docker) call(ctx context.Context, method, address string, in, out any) error {
	var body io.Reader
	if in != nil {
		text, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(text)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := d.client.Do(req)
	if err != nil {
		return plain(err)
	}
	defer res.Body.Close()
	text, err := io.ReadAll(io.LimitReader(res.Body, dockerMost+1))
	if err != nil {
		return err
	}
	if len(text) > dockerMost {
		return errors.New("the answer of Docker is too long")
	}
	if res.StatusCode != http.StatusOK {
		var said struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(text, &said) != nil || said.Message == "" {
			said.Message = res.Status
		}
		return fmt.Errorf("Docker says: %s", view.Clean(said.Message, 300))
	}
	if err := json.Unmarshal(text, out); err != nil {
		return fmt.Errorf("cannot understand Docker: %w", err)
	}
	return nil
}

// limit sets what is above 0 on a container that was measured, and nothing else: Docker keeps what the request does not name.
func (d *docker) limit(ctx context.Context, id string, to view.Amount) error {
	if to.CPU < 0 || to.Mem < 0 || to == (view.Amount{}) {
		return errors.New("a limit has to be above 0")
	}
	// The ID becomes part of the address, so it has to be one that Docker itself gave.
	if !slices.ContainsFunc(d.last, func(c Container) bool { return c.ID == id && c.Measured }) {
		return errors.New("no such container was measured in the last round")
	}
	base, err := d.base(ctx)
	if err != nil {
		return err
	}
	// Swap is counted together with memory there. The same number means none: the job has asked for so much and not for more.
	in := struct {
		Memory     int64 `json:",omitempty"`
		MemorySwap int64 `json:",omitempty"`
		NanoCpus   int64 `json:",omitempty"` // billionths of a thread
	}{to.Mem, to.Mem, to.CPU * 1e6}
	var out struct{ Warnings []string }
	if err := d.call(ctx, http.MethodPost, base+"/containers/"+id+"/update", in, &out); err != nil {
		return err
	}
	for _, w := range out.Warnings {
		if strings.Contains(w, "discarded") {
			return fmt.Errorf("Docker says: %s", view.Clean(w, 300))
		}
	}
	return nil
}

// killed asks why a container has stopped. Of all that Docker says about it, only this one word is taken.
func (d *docker) killed(ctx context.Context, id string) bool {
	if !slices.ContainsFunc(d.last, func(c Container) bool { return c.ID == id }) { // it becomes part of the address, as in limit
		return false
	}
	base, err := d.base(ctx)
	if err != nil {
		return false
	}
	var is struct{ State struct{ OOMKilled bool } }
	return d.call(ctx, http.MethodGet, base+"/containers/"+id+"/json", nil, &is) == nil && is.State.OOMKilled
}

// plain takes the made-up address out of an error.
func plain(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}
