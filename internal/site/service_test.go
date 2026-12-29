package site

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// The controller says who has a seat only when it is asked for the queue.
func TestTheLookBringsTheJobsWithASeat(t *testing.T) {
	dir, err := os.MkdirTemp("", "dmc-site-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("LocalAppData", dir)
	path, err := link.SocketPath()
	if err != nil {
		t.Fatal(err)
	}
	l, err := link.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		for {
			text, err := r.ReadBytes('\n')
			var in wire.Line
			if err != nil || json.Unmarshal(text, &in) != nil {
				return
			}
			switch in.Kind {
			case wire.KindHello:
				wire.Write(c, wire.KindWelcome, 0, wire.Welcome{Proto: wire.Proto, Version: "0.1.0", Beat: 30000, Answer: 20000, Round: 5000})
			case wire.KindRead:
				var q wire.Read
				json.Unmarshal(in.Body, &q)
				a := view.Answer{Machines: []view.Machine{{Name: "linux-9"}}}
				if q.What == "queue" && q.Limit > 0 { // without a limit the answer can be an old one, see TestAHotController
					a.Running = []view.Job{{ID: "j7", Machine: "linux-9"}}
				}
				b, _ := json.Marshal(a)
				wire.Write(c, wire.KindAnswer, in.N, wire.Answer{View: b})
			}
		}
	}()
	a, err := unit{"9.9.9"}.Look(context.Background())
	if err != nil || len(a.Machines) != 1 || len(a.Running) != 1 || a.Running[0].Machine != "linux-9" {
		t.Errorf("%+v, %v", a, err)
	}
}
