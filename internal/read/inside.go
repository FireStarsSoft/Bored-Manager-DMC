package read

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// loop runs inside WSL: for each line that it gets it looks once at the kernel. It ends with its input. It is a constant. The path
// of the disk comes as the first line, so it is never a part of the script. One grep reads all files, so a round costs two
// programs, however many containers there are.
const loop = `IFS= read -r disk || exit 1
if [ -z "$disk" ]; then
  disk=/
  [ -d /mnt/docker-desktop-disk ] && disk=/mnt/docker-desktop-disk
fi
while read -r go; do
  cd /sys/fs/cgroup/docker 2>/dev/null || cd /
  stat -f -c 'disk %a %S %b' "$disk" 2>/dev/null
  grep -HsE '^(cpu|MemTotal|MemAvailable|usage_usec|inactive_file|active_file|slab_reclaimable|oom_kill |max|[0-9a-f]+-|[0-9])' /proc/stat /proc/meminfo /proc/sys/kernel/random/boot_id */cpu.stat */cpu.max */memory.current */memory.stat */memory.events */memory.max
  echo end
done`

// insideMost is the longest answer of one round, in bytes. A container has about 700.
const insideMost = 4 << 20

// inside is the loop while it runs. One goroutine owns its output and waits for its end; the Reader owns everything else.
type inside struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	rounds chan []string // closed when it has ended
	why    error         // of the end; to be read after rounds is closed
	quit   chan struct{} // nobody takes a round any more
}

func enter(c *exec.Cmd, disk string) (*inside, error) {
	in, err := c.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := c.StdoutPipe()
	if err != nil {
		return nil, err
	}
	said := &head{}
	c.Stderr = said
	if err := c.Start(); err != nil {
		return nil, err
	}
	i := &inside{cmd: c, in: in, rounds: make(chan []string, 1), quit: make(chan struct{})}
	io.WriteString(in, disk+"\n") // an error shows in the first round
	go i.listen(out, said)
	return i, nil
}

func (i *inside) listen(out io.Reader, said *head) {
	defer close(i.rounds)
	var lines []string
	size := 0
	s := bufio.NewScanner(out)
	for size < insideMost && s.Scan() {
		if s.Text() != "end" {
			lines = append(lines, s.Text())
			size += len(s.Text()) + 1
			continue
		}
		select {
		case i.rounds <- lines:
		case <-i.quit:
		}
		lines, size = nil, 0
	}
	if size >= insideMost || s.Err() != nil {
		i.cmd.Process.Kill() // it says what the loop never says
	}
	err := i.cmd.Wait()
	// wsl.exe writes its own errors to either side.
	text := view.Clean(said.text+" "+strings.Join(lines[:min(len(lines), 3)], " "), 300)
	i.why = fmt.Errorf("the program that reads inside WSL has ended (%v): %s", err, strings.TrimSpace(text))
}

// ask takes one round.
func (i *inside) ask(ctx context.Context) ([]string, error) {
	io.WriteString(i.in, "go\n") // it is so short that it never waits; when the loop has ended, rounds says so
	select {
	case lines, ok := <-i.rounds:
		if !ok {
			return nil, i.why
		}
		return lines, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("the program that reads inside WSL does not answer: %w", ctx.Err())
	}
}

// close lets the loop end by itself, and kills it when it does not.
func (i *inside) close() {
	close(i.quit)
	i.in.Close()
	patience := time.After(time.Second)
	for {
		select {
		case _, more := <-i.rounds:
			if !more {
				return
			}
		case <-patience:
			i.cmd.Process.Kill()
			return
		}
	}
}

// vmKernel understands what the loop has printed in one round.
func vmKernel(o Options, lines []string) (kernel, error) {
	files := map[string]string{}
	disk, size := int64(-1), int64(0)
	for _, line := range lines {
		if f := strings.Fields(line); len(f) >= 3 && f[0] == "disk" {
			disk = number(f[1]) * number(f[2])
			if len(f) > 3 { // it is only shown, so a round goes without it
				size = number(f[3]) * number(f[2])
			}
			continue
		}
		if name, text, ok := strings.Cut(line, ":"); ok {
			files[name] += text + "\n"
		}
	}
	k, err := linuxKernel(func(path string) string { return files[path] })
	if err != nil {
		return k, err
	}
	if disk < 0 {
		return k, noSpace(o.Disk, errors.New("there is no answer from inside "+o.Distro))
	}
	k.disk, k.size = disk, size
	k.containers = map[string]group{}
	for name := range files {
		id, ok := strings.CutSuffix(name, "/cpu.stat")
		if !ok || !isID(id) {
			continue
		}
		if g, ok := linuxGroup(func(file string) string { return files[id+"/"+file] }); ok {
			k.containers[id] = g
		}
	}
	return k, nil
}

// head keeps the begin of what is written.
type head struct{ text string }

func (h *head) Write(p []byte) (int, error) {
	h.text += string(p[:min(len(p), 1000-len(h.text))])
	return len(p), nil
}
