package agentcli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/FireStarsSoft/DevMachinesController/internal/conf"
	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/pin"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

// connect is dmc-agent connect: it takes a code, checks, asks, and joins. The code comes over stdin: the words of a program can be seen by
// others.
func connect(p *program, args []string) int {
	f := flag.NewFlagSet("connect", flag.ContinueOnError)
	page := f.Bool(pageFlag, false, "")
	if _, ok := p.words(f, args, 0); !ok {
		return codeWrong
	}
	files, home, err := places()
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	own, err := conf.LoadOwnAgent(files.Config)
	if err != nil {
		return p.fail(codeWrong, "%v. Nothing was changed", err)
	}
	in := bufio.NewReader(p.in)
	fmt.Fprint(p.out, `Invite code or whole line, from "dmc agent add" on your PC: `)
	text, err := p.hidden(in)
	if err != nil {
		return p.fail(codeWrong, "no code has come: %v", err)
	}
	code, err := pin.ReadJoin(text)
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	if own.HasJoined() && own.Joined == code.Secret.Hash() {
		p.say(joinedAlready, own.Machine, p.typed(home))
		return codeOK
	}
	key, err := pin.OpenKey(files.Key)
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	j := host.Joining{Files: files, Home: home, Place: p.Place, Times: p.Times, Code: code, Key: key, Conf: own, Typed: p.typed(home)}
	p.say("Checking %s", code.Address)
	steps, machine := j.Check(ctx)
	if *page {
		json.NewEncoder(p.out).Encode(looked{steps, machine})
	} else {
		p.steps(steps)
	}
	if machine == "" {
		p.hint(steps, code.Address)
		return p.fail(codeAway, "this computer cannot connect like this. Nothing was changed")
	}
	if own.HasJoined() {
		p.say("Until now this computer is %s at %s. The new connection takes the place of that one.", own.Machine, own.Address)
	}
	if !*page {
		fmt.Fprintf(p.out, "Connect this computer as %s? [y/N] ", view.Clean(machine, 200))
	}
	if answer := p.answer(ctx, in); answer != "y" && answer != "yes" {
		p.say("Nothing was changed, and the code is still good.")
		return codeNo
	}
	machine, since, err := j.Connect(ctx)
	if err != nil {
		return p.fail(codeAway, "%v", err)
	}
	p.say("Connected as %s. The controller took the first report at %s.", machine, since.Local().Format("15:04:05"))
	return codeOK
}

// answer reads a line, and is empty when ctx ends before.
func (p *program) answer(ctx context.Context, in *bufio.Reader) string {
	typed := make(chan string, 1)
	go func() { // it stays when nobody types: nothing ends a read of a terminal
		text, err := in.ReadString('\n')
		if err != nil {
			fmt.Fprintln(p.out)
		}
		typed <- text
	}()
	select {
	case text := <-typed:
		if ctx.Err() == nil {
			return strings.ToLower(strings.TrimSpace(text))
		}
	case <-ctx.Done():
		fmt.Fprintln(p.out)
	}
	return ""
}

// mostPaste is more than the longest line that installs an agent.
const mostPaste = 16 << 10

// hidden reads a line. In a terminal it is not shown, only how long it was: whoever sees the code can use it.
func (p *program) hidden(in *bufio.Reader) (string, error) {
	show := func() {}
	if f, ok := p.in.(*os.File); ok {
		show = hide(f)
	}
	sudden := make(chan os.Signal, 1)
	signal.Notify(sudden, os.Interrupt)
	over := make(chan struct{})
	go func() {
		select {
		case <-sudden: // a terminal that shows nothing must not stay behind
			show()
			fmt.Fprintln(p.out)
			os.Exit(130)
		case <-over:
		}
	}()
	var line []byte
	var err error
	for len(line) < mostPaste {
		var b byte
		if b, err = in.ReadByte(); err != nil || b == '\n' {
			break
		}
		line = append(line, b)
	}
	signal.Stop(sudden)
	close(over)
	show()
	text := strings.TrimSpace(string(line))
	if text == "" {
		fmt.Fprintln(p.out)
		if err == nil || errors.Is(err, io.EOF) {
			err = errors.New("the line is empty")
		}
		return "", err
	}
	p.say("[hidden, %d characters]", len(text))
	return text, nil
}
