package setup

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// A newer dmc-agent at the door, which the controller offers. Nothing is loaded before somebody at this computer has said yes, and that yes is for one
// file: the agent loads it to the place where it would lie if somebody had brought it, and all goes on from there as with that one.

// NewArrives says where a program from the door goes. It is nil for an agent that is not the one which is installed here: nothing takes its place.
func NewArrives(o Options) *host.Arrives {
	target := (&setup{Options: o}).target()
	if !sameFile(o.Self, target) {
		return nil
	}
	return &host.Arrives{
		To: stagedName(target),
		Room: func() error {
			folder := existing(filepath.Dir(target))
			free, err := space(folder)
			if err == nil && free < room {
				err = fmt.Errorf("%d MB are free in %s, and %d are needed", free>>20, folder, room>>20)
			}
			return err
		},
		Turn: func() (func(), error) {
			free, err := takeTurn(target, o.Home)
			if errors.Is(err, errTaken) {
				err = errors.New("an install or an update works here just now")
			}
			return free, err
		},
		Try: func(ctx context.Context, version string) error {
			return try(ctx, o.System, stagedName(target), version)
		},
	}
}

// try runs the program that has come from the door, to see that it runs here and is the version that somebody has agreed to.
func try(ctx context.Context, y System, program, version string) error {
	ctx, stop := context.WithTimeout(ctx, trialMost)
	defer stop()
	out, err := y.Run(ctx, program, "version")
	said := saysVersion.FindStringSubmatch(strings.TrimSpace(out))
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("the program from the door does not say its version within %s", view.Ago(trialMost))
	case err != nil:
		return fmt.Errorf("the program from the door does not run here: %w", err)
	case said == nil:
		return fmt.Errorf("the program from the door is no dmc-agent: it says %q", view.Clean(strings.TrimSpace(out), 100))
	case said[3] != runtime.GOOS || said[4] != runtime.GOARCH:
		return fmt.Errorf("the program from the door is for %s/%s, and this computer is %s/%s", said[3], said[4], runtime.GOOS, runtime.GOARCH)
	case said[1] != version:
		return fmt.Errorf("the door has %s, and not %s. Whoever looks after the controller puts the files of its release there, and starts it again after that", said[1], version)
	}
	return nil
}

// atDoor tells whether somebody means the program at the door: it fits what he has typed, and the file is not here already. Without a version a
// file that somebody has brought comes first. One that the agent has loaded after a yes is that of the door for as long as the yes counts.
func (s *setup) atDoor(st *host.Status, u conf.Update, want conf.Program) bool {
	if st == nil || st.State != host.Up || st.Offer == nil {
		return false
	}
	p := st.Offer.Program()
	if st.Offer.Agreed && u.Agreed != nil && u.Agreed.Program == p && u.Agreed.Load != 0 && (want.Version == "" || want.Version == p.Version) && (want.SHA256 == "" || want.SHA256 == p.SHA256) {
		return true
	}
	is, err := sum(stagedName(s.target()))
	if want.Version == "" {
		return errors.Is(err, os.ErrNotExist)
	}
	return want.Version == st.Offer.Version && (want.SHA256 == "" || want.SHA256 == st.Offer.Sum) && (err != nil || hex.EncodeToString(is) != st.Offer.Sum)
}

// offered is dmc-agent update for the program at the door, when atDoor has said so. It loads nothing itself. want and look are those of the command.
func (s *setup) offered(ctx context.Context, st *host.Status, u conf.Update, want conf.Program, look bool) int {
	p := st.Offer.Program()
	if want.Version != "" && want.SHA256 == "" && !st.Offer.Agreed {
		staged := stagedName(s.target())
		is, err := sum(staged) // of another file than the one at the door, as atDoor has seen
		if err == nil {
			os.Chmod(staged, 0o755) // whoever has brought it may have left that out; Windows does not know it
			err = try(ctx, s.System, staged, p.Version)
		}
		if err == nil {
			s.say("There are two files of dmc-agent %s: %s has the SHA-256 %s, and the one at the door %s. Nothing was changed. Say which one: %s <SHA-256>",
				p.Version, staged, hex.EncodeToString(is), p.SHA256, s.typed("update "+p.Version))
			return Wrong
		}
	}
	broken := slices.Contains(u.Broken, p)
	why := "."
	if u.Last != nil && u.Last.Program == p && u.Last.Why != "" {
		why = ": " + view.Clean(strings.TrimSuffix(u.Last.Why, "."), 500) + "."
	}
	if broken {
		s.say("dmc-agent %s was tried here before and did not work%s", p.Version, why)
	}
	switch {
	case look:
		s.say("The door has dmc-agent %s, which can take the place of %s. It is loaded, and tried here, after a yes.", p.Version, host.Version)
		return OK
	case st.Offer.Agreed && u.Agreed != nil && u.Agreed.Program == p:
		s.say("Somebody has said yes to dmc-agent %s already. How it stands: %s", p.Version, s.typed("status"))
		return OK
	case want.Version != "":
	case broken:
		s.say("It is still at the door. To try it once more all the same: %s", s.typed("update "+p.Version))
		return OK
	case !s.Terminal:
		s.say("The door has dmc-agent %s, and %s runs here. To put it in its place when no job runs here: %s", p.Version, host.Version, s.typed("update "+p.Version))
		return OK
	case !s.yes(ctx, fmt.Sprintf("dmc-agent %s runs here, and the door has %s. Load it, and put it in its place when no job runs here?", host.Version, p.Version)):
		s.say("Nothing was loaded or changed.")
		return Failed
	}
	a := conf.Agreed{Program: p, At: time.Now().UTC(), Load: st.Offer.Size}
	late := false
	_, err := conf.ChangeUpdate(ctx, s.Files.Update, func(u *conf.Update) bool {
		if late = u.Agreed != nil && !u.Agreed.Begun.IsZero(); !late {
			u.Agreed = &a
		}
		return !late
	})
	switch {
	case err != nil:
		s.say("The yes cannot be written: %v. Nothing was changed.", err)
		return Failed
	case late:
		s.say("Another update has begun just now. Nothing was changed.")
		return Failed
	}
	s.say("The agent loads dmc-agent %s from the door now. It takes the place of %s as soon as no job runs here and nobody works here over SSH, until %s.",
		p.Version, host.Version, host.Until(a.At.Add(conf.LongestWait), a.At))
	s.say("How it stands: %s. To stop it: %s", s.typed("status"), s.typed("update cancel"))
	return OK
}

// notAtDoor says why the program that is meant is not the one at the door.
func notAtDoor(st *host.Status, want conf.Program) string {
	if st.Offer != nil && st.Offer.Version != want.Version {
		return fmt.Sprintf("The door has dmc-agent %s, and not %s", st.Offer.Version, want.Version)
	}
	return fmt.Sprintf("The door has no dmc-agent %s for this computer", want.Version)
}
