package site

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/FireStarsSoft/DevMachinesController/internal/link"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
	"github.com/FireStarsSoft/DevMachinesController/internal/wire"
)

// unitName is the service of the controller, as in the folder packaging.
const unitName = "dmc-controller.service"

// unit is the user service.
type unit struct{ version string }

func systemctl(ctx context.Context, words ...string) error {
	ctx, stop := context.WithTimeout(ctx, 90*time.Second) // as long as systemd itself gives a service to stop
	defer stop()
	cmd := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, words...)...)
	if os.Getenv("XDG_RUNTIME_DIR") == "" { // a command that ssh starts does not always have it
		cmd.Env = append(os.Environ(), "XDG_RUNTIME_DIR=/run/user/"+strconv.Itoa(os.Getuid()))
	}
	out, err := cmd.CombinedOutput()
	if said := strings.TrimSpace(string(out)); err != nil && said != "" {
		err = fmt.Errorf("%w: %s", err, said)
	}
	return err
}

func (unit) Runs(ctx context.Context) error {
	if err := systemctl(ctx, "is-active", unitName); err != nil {
		return fmt.Errorf("the controller does not run as the user service %s here, so dmc cannot restart it (%w)", unitName, err)
	}
	return nil
}

func (unit) Restart(ctx context.Context) error {
	// A controller that could not start has used up its tries, and then systemd refuses this one too. It is no error when there is nothing
	// to forget.
	_ = systemctl(ctx, "reset-failed", unitName)
	if err := systemctl(ctx, "restart", unitName); err != nil {
		return fmt.Errorf("%s cannot be restarted: %w", unitName, err)
	}
	return nil
}

func (u unit) Pause(ctx context.Context, machine string, left time.Duration) error {
	_, err := u.ask(ctx, wire.KindPause, wire.Pause{Machine: machine, Paused: true, For: int64((left + time.Second - 1) / time.Second)})
	return err
}

func (u unit) ask(ctx context.Context, kind string, body any) (wire.Answer, error) {
	ctx, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	a, err := link.Local(ctx, wire.Hello{Proto: wire.Proto, Version: u.version}, kind, body)
	if err == nil && a.Code != 0 {
		err = errors.New(a.Reason)
	}
	return a, err
}

// Seats is the question for the machines and for all jobs with a seat; every version of the controller answers it. The plain one, without a limit,
// can get an answer that was made some seconds ago. Here a limit has no other meaning.
var Seats = wire.Read{What: "queue", Limit: 1}

func (u unit) Look(ctx context.Context) (*view.Answer, error) {
	a, err := u.ask(ctx, wire.KindRead, Seats)
	if err != nil {
		return nil, err
	}
	v := &view.Answer{}
	return v, json.Unmarshal(a.View, v)
}
