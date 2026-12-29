package agentcli

import (
	"context"
	"flag"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/setup"
)

const updateHelp = `Usage: dmc-agent update
       dmc-agent update <version> [<sha256>]
       dmc-agent update --look <version> [<sha256>]
       dmc-agent update cancel

A new dmc-agent takes the place of this one as soon as no job runs here and
nobody works here over SSH. Until then new jobs still come. When the new one
gets no connection within a few minutes, this one comes back.

The new one is the file that somebody has put beside this one. When there is
none, it is the one at the door, if that is newer: dmc-agent status says so, and
the menu of the icon. The agent loads it only after a yes.

  dmc-agent update          show the new version, and ask
  dmc-agent update 0.4.1    agree to that one; with the SHA-256 of its file, to
                            no other file
  --look                    only see whether it runs here; agree to nothing
  dmc-agent update cancel   take the yes back, and the new file away

A yes counts for one file, once, for 24 hours, and until the agent starts again.
dmc-agent status says how an update stands, and how the last one has ended.
`

var isSum = regexp.MustCompile(`^[0-9a-f]{64}$`)

// update is dmc-agent update. The agent at work makes the update; this only looks at the new program and writes down what was agreed to.
func update(p *program, args []string) int {
	do := setup.Cancel
	if len(args) != 1 || args[0] != "cancel" {
		f := flag.NewFlagSet("update", flag.ContinueOnError)
		look := f.Bool("look", false, "")
		f.SetOutput(io.Discard)
		if err := f.Parse(args); err != nil {
			return p.fail(codeWrong, "update: %v. See dmc-agent update --help", err)
		}
		if f.NArg() > 2 || *look && f.NArg() == 0 {
			return p.fail(codeWrong, "update takes a version, and behind it the SHA-256 of its file. See dmc-agent update --help")
		}
		want := conf.Program{Version: f.Arg(0), SHA256: strings.ToLower(f.Arg(1))}
		if f.NArg() == 2 && !isSum.MatchString(want.SHA256) {
			return p.fail(codeWrong, "update: %q is no SHA-256, which has 64 digits and letters from a to f", f.Arg(1))
		}
		do = func(ctx context.Context, o setup.Options) int { return setup.Update(ctx, o, want, *look) }
	}
	o, err := p.setup()
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	ctx, stop := untilStopped()
	defer stop()
	return do(ctx, o)
}

// renewing says how a new version stands, and what is not as this one would set it up.
func (p *program) renewing(s *host.Status, now time.Time) {
	const cancel = " To stop that: dmc-agent update cancel"
	switch u := s.Update; {
	case u == nil:
	case u.Step == host.Waits:
		p.say("dmc-agent %s takes the place of %s when nothing runs here. It waits, until %s at most: %s.%s", u.Version, s.Version, host.Until(u.Until, now), u.Why, cancel)
	case u.Step == host.Closes:
		p.say("dmc-agent %s takes the place of %s now, and no new job comes until then.%s", u.Version, s.Version, cancel)
	case u.Version == s.Version:
		p.say("dmc-agent %s is new here. It stays when the controller uses its reports; else the one before comes back.", u.Version)
	default:
		p.say("dmc-agent %s takes the place of %s just now.", u.Version, s.Version)
	}
	if l := s.Updated; l != nil && !l.Done && s.Update == nil {
		p.say("dmc-agent %s was not put in place (%s): %s", l.Version, host.Until(l.At, now), strings.TrimSuffix(l.Why, ".")+".")
	}
	for _, text := range s.Lacks {
		p.say("%s. To put it right, type at this computer: dmc-agent install", text)
	}
}
