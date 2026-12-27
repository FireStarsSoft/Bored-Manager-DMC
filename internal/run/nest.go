package run

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// sizes are those of package sched. A size of auto is not known here, so it is not compared.
var sizes = map[string]view.Amount{
	"s": {CPU: 2000, Mem: 2 << 30},
	"m": {CPU: 8000, Mem: 6 << 30},
	"l": {CPU: 12000, Mem: 12 << 30},
}

// nest makes a dmc run inside the work of another one a further command in that seat, and refuses a dmc lease there. A second seat
// could never come when the first one has to go before it.
func (r *runner) nest() *result {
	if r.o.Ticket != "" || r.o.Lease != "" {
		return nil
	}
	job := os.Getenv("DMC_JOB")
	if job == "" {
		return nil
	}
	if r.o.Child == nil {
		r.note(fmt.Sprintf("this runs inside %s, and the seat of that job is there already: run steps in it with dmc run --lease %s -- <command>. When %s is over, unset DMC_JOB to ask for a new seat", job, job, job))
		return &result{state: refused, code: 2}
	}
	if in, want := os.Getenv("DMC_RUNNER"), r.o.Submit.Runner; in != "" && want != "" && in != want {
		r.note(fmt.Sprintf("this runs inside %s, which has its seat on %s, but asks for the runner %s. Leave --runner out, or start it outside of %s", job, in, want, job))
		return &result{state: refused, code: 2}
	}
	asked := r.o.Submit.Asked
	if s, ok := sizes[r.o.Submit.Size]; ok {
		asked = s
	}
	for _, l := range []struct {
		name  string
		asked int64
		read  func(string) (int64, error)
		write func(int64) string
	}{
		{"DMC_CPUS", asked.CPU, readCPUs, cpus},
		{"DMC_MEM", asked.Mem, readMem, mem},
	} {
		text := os.Getenv(l.name)
		if text == "" {
			continue
		}
		given, err := l.read(text)
		switch {
		case err != nil:
			r.note(fmt.Sprintf("%s=%s is not an amount as dmc run sets it. Leave it as it was, or unset DMC_JOB to ask for a new seat", l.name, text))
			return &result{state: refused, code: 2}
		case l.asked > given:
			r.note(fmt.Sprintf("this runs inside %s, which has %s=%s, but asks for %s. Ask for less, or for more in the outer dmc run", job, l.name, text, l.write(l.asked)))
			return &result{state: refused, code: 2}
		}
	}
	if need := r.o.Submit.Need; len(need) > 0 { // what the runner of the seat has is not known here
		r.note(fmt.Sprintf("this runs inside %s: --need %s is not looked at", job, strings.Join(need, ",")))
	}
	r.o.Lease, r.nested = job, true
	return nil
}

func readCPUs(text string) (int64, error) {
	f, err := strconv.ParseFloat(text, 64)
	return int64(f*1000 + 0.5), err
}

// readMem reads what mem has written.
func readMem(text string) (int64, error) {
	size := int64(1)
	for _, u := range units {
		if text[len(text)-1:] == u.name {
			text, size = text[:len(text)-1], u.size
			break
		}
	}
	n, err := strconv.ParseInt(text, 10, 64)
	return n * size, err
}
