package read

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// likely checks only what holds on every machine.
func likely(t *testing.T, r Round) {
	t.Helper()
	if r.Boot == "" || r.Disk <= 0 || r.DiskSize < r.Disk {
		t.Errorf("boot %q, disk %d of %d", r.Boot, r.Disk, r.DiskSize)
	}
	if r.Total.CPU < 1000 || r.Total.CPU%1000 != 0 || r.Used.CPU < 0 || r.Used.CPU > r.Total.CPU {
		t.Errorf("CPU %d of %d", r.Used.CPU, r.Total.CPU)
	}
	if r.Total.Mem < 256<<20 || r.Used.Mem <= 0 || r.Used.Mem >= r.Total.Mem {
		t.Errorf("memory %d of %d", r.Used.Mem, r.Total.Mem)
	}
	for _, c := range r.Containers {
		if !isID(c.ID) || c.Use.CPU > r.Total.CPU || c.Use.Mem > r.Total.Mem || !c.Running && c.Use != (view.Amount{}) {
			t.Errorf("container %+v", c)
		}
	}
}

func twice(t *testing.T, r Reader) Round {
	t.Helper()
	if _, err := r.Read(t.Context(), false); !errors.Is(err, ErrFirst) {
		t.Fatalf("the first round gives %v", err)
	}
	time.Sleep(Usual)
	got, err := r.Read(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	likely(t, got)
	return got
}

func TestThisMachine(t *testing.T) {
	t.Parallel()
	r, err := Here(Options{Temp: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got := twice(t, r)
	if windows := runtime.GOOS == "windows"; windows != (got.Total.Commit > 0) || windows != (got.Used.Commit > 0) {
		t.Errorf("commit %d of %d", got.Used.Commit, got.Total.Commit)
	}
	if runtime.GOOS == "windows" && (got.Docker != "" || got.NoDocker != nil || got.Containers != nil) {
		t.Error("Windows itself says something about Docker")
	}
	gone, err := Here(Options{Disk: "/dmc-test-not-there/x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gone.Read(t.Context(), false); err == nil || errors.Is(err, ErrFirst) || !strings.Contains(err.Error(), "dmc-test-not-there") {
		t.Errorf("a disk that is not there: %v", err)
	}
}

// The real virtual machine, when it runs. It is only read, with the calls that the agent uses.
func TestThisWSL(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		if _, err := WSL(Options{Distro: "docker-desktop"}); err == nil {
			t.Error("WSL can be read from inside")
		}
		return
	}
	if _, err := exec.LookPath("wsl.exe"); err != nil {
		t.Skip("no WSL here")
	}
	r, err := WSL(Options{Distro: "docker-desktop"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	names, err := r.(*vm).running(t.Context())
	if err != nil || !strings.Contains(strings.Join(names, " "), "docker-desktop") {
		t.Skip("docker-desktop is not running: ", err)
	}
	got := twice(t, r)
	if got.NoDocker != nil || got.Docker == "" {
		t.Errorf("Docker %q: %v", got.Docker, got.NoDocker)
	}
	if got.Total.Commit != 0 {
		t.Error("the virtual machine has a commit")
	}
	in := r.(*vm).inside
	r.Close()
	if _, more := <-in.rounds; more || in.cmd.ProcessState == nil {
		t.Error("the program inside still runs after Close")
	}
}

// Not run without DMC_TEST_COMPARE: it takes ten seconds and prints numbers to put beside those of the system.
func TestCompare(t *testing.T) {
	if os.Getenv("DMC_TEST_COMPARE") == "" {
		t.Skip("only by hand")
	}
	readers := map[string]Reader{}
	here, err := Here(Options{Temp: true})
	if err != nil {
		t.Fatal(err)
	}
	readers["here"] = here
	if runtime.GOOS == "windows" {
		if readers["wsl"], err = WSL(Options{Distro: "docker-desktop"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range readers {
		r.Read(context.Background(), false)
		defer r.Close()
	}
	time.Sleep(10 * time.Second)
	for name, r := range readers {
		got, err := r.Read(context.Background(), false)
		if err != nil {
			t.Fatal(err)
		}
		sum := view.Amount{}
		for _, c := range got.Containers {
			sum.CPU += c.Use.CPU
			sum.Mem += c.Use.Mem
		}
		t.Logf("%s: CPU %.1f%% of %d, memory used %d of %d, commit %d of %d, disk %d, temp %.1f, %d containers with %+v, %d units, no Docker: %v", name,
			float64(got.Used.CPU)*100/float64(got.Total.CPU), got.Total.CPU, got.Used.Mem, got.Total.Mem, got.Used.Commit, got.Total.Commit,
			got.Disk, got.TempC, len(got.Containers), sum, len(got.Units), got.NoDocker)
		for range 20 { // without asking Docker
			r.Read(context.Background(), false)
		}
		n, start := 100, time.Now()
		for range n {
			if _, err := r.Read(context.Background(), false); err != nil && !errors.Is(err, ErrFirst) {
				t.Fatal(err)
			}
		}
		t.Logf("%s: a round takes %v", name, time.Since(start)/time.Duration(n))
		start = time.Now()
		if _, err := r.Read(context.Background(), true); err != nil && !errors.Is(err, ErrFirst) {
			t.Fatal(err)
		}
		t.Logf("%s: a round with Docker takes %v", name, time.Since(start))
	}
}
