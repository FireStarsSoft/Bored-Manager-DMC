package agentcli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/pin"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/setup"
)

// Installing is what a test changes of install and uninstall.
type Installing struct {
	System   setup.System
	Waits    setup.Waits
	Terminal func(in io.Reader, out io.Writer) bool // somebody can be asked
}

func usualInstalling() Installing {
	return Installing{System: setup.RealSystem(), Waits: setup.UsualWaits(), Terminal: bothTerminals}
}

// bothTerminals: a question that nobody sees must not be answered by what comes over a pipe.
func bothTerminals(in io.Reader, out io.Writer) bool {
	i, ok := in.(*os.File)
	o, is := out.(*os.File)
	return ok && is && isTerminal(i) && isTerminal(o)
}

const installHelp = `
  --join <code>  connect it too, with the code that "dmc agent add" has printed
  --jobs <key>   it is to take jobs: the public SSH key that they sign in with,
                 the long word that begins with AAAA
  --docker       Linux: also jobs in containers
  --wsl          Windows: also jobs in WSL and in containers

What is missing for jobs is named, and each part is installed only after a yes.
The same line again puts right what is not right, and leaves the rest. An option
that is not there takes nothing away.
`

// install is dmc-agent install.
func install(p *program, args []string) int {
	f := flag.NewFlagSet("install", flag.ContinueOnError)
	code := f.String("join", "", "")
	key := f.String("jobs", "", "")
	docker, wsl := f.Bool("docker", false, ""), f.Bool("wsl", false, "")
	f.SetOutput(io.Discard)
	if err := f.Parse(args); err != nil {
		if strings.Contains(err.Error(), "dmc-join-") { // it is not repeated: it is a secret
			err = errors.New("the code stands behind --join, with a space between them")
		}
		return p.fail(codeWrong, "install: %v. Nothing was changed", err)
	}
	if f.NArg() > 0 {
		return p.fail(codeWrong, "install takes only --join, --jobs, --docker and --wsl, and there is a word more. Copy the whole line again. Nothing was changed")
	}
	o, err := p.setup()
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	if *code != "" {
		j, err := pin.ReadJoin(*code)
		if err != nil {
			return p.fail(codeWrong, "%v. Nothing was changed", err)
		}
		o.Join = &j
	}
	if *key != "" {
		if o.Key, err = setup.ReadKey(*key); err != nil {
			return p.fail(codeWrong, "%v. Nothing was changed", err)
		}
	}
	if o.Docker, o.WSL = *docker, *wsl; o.Docker && !onLinux {
		return p.fail(codeWrong, "--docker is for Linux. Here it is --wsl: jobs in WSL and in the containers of Docker Desktop. Nothing was changed")
	} else if o.WSL && onLinux {
		return p.fail(codeWrong, "--wsl is for Windows. Here it is --docker. Nothing was changed")
	}
	ctx, stop := untilStopped()
	defer stop()
	return setup.Install(ctx, o)
}

// untilStopped gives a context that ends with a Ctrl-C, and also when the window is closed, the session is cut or somebody signs out: what was
// begun is taken back then too. The cause tells the two apart, see [setup.ErrGone].
func untilStopped() (ctx context.Context, stop func()) {
	ctx, end := context.WithCancelCause(context.Background())
	heard := make(chan os.Signal, 1)
	signal.Notify(heard, os.Interrupt, syscall.SIGTERM) // Windows: a window that closes is a SIGTERM
	if !signal.Ignored(syscall.SIGHUP) {                // as nohup wants it
		signal.Notify(heard, syscall.SIGHUP)
	}
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE) // a line that nobody can read any more is no reason to end half way
	go func() {
		select {
		case s := <-heard:
			if s == os.Interrupt {
				end(nil)
			} else {
				end(setup.ErrGone)
			}
		case <-ctx.Done():
		}
	}()
	return ctx, func() { signal.Stop(heard); end(nil) }
}

// uninstall is dmc-agent uninstall.
func uninstall(p *program, args []string) int {
	return p.alone("uninstall", args, setup.Uninstall)
}

// swap is started by install, in a unit of its own, and by an agent whose place another version takes: then with the version and the SHA-256 of it.
func swap(p *program, args []string) int {
	if len(args) != 2 {
		return p.alone(setup.SwapWord, args, func(ctx context.Context, o setup.Options) int { return setup.Swap(ctx, o, conf.Program{}) })
	}
	return p.alone(setup.SwapWord, nil, func(ctx context.Context, o setup.Options) int {
		o.Say = record(o.Say, o.Files) // nobody sees what it prints
		return setup.Swap(ctx, o, conf.Program{Version: args[0], SHA256: args[1]})
	})
}

func (p *program) alone(name string, args []string, do func(context.Context, setup.Options) int) int {
	if _, ok := p.words(flag.NewFlagSet(name, flag.ContinueOnError), args, 0); !ok {
		return codeWrong
	}
	o, err := p.setup()
	if err != nil {
		return p.fail(codeWrong, "%v", err)
	}
	ctx, stop := untilStopped()
	defer stop()
	outlive()
	return do(ctx, o)
}

func (p *program) setup() (setup.Options, error) {
	files, home, err := places()
	if err != nil {
		return setup.Options{}, err
	}
	if len(p.Self) == 0 {
		return setup.Options{}, errors.New("cannot tell where this program is")
	}
	in := bufio.NewReader(p.in)
	return setup.Options{
		Self: p.Self[0], Files: files, Home: home, Place: p.Place, Times: p.Times, Waits: p.Installing.Waits, System: p.Installing.System, Awake: p.Awake,
		Terminal: p.Installing.Terminal(p.in, p.out),
		Say:      func(line string) { p.say("%s", line) },
		Ask: func(ctx context.Context, question string) string {
			return p.ask(ctx, in, question)
		},
		Drives: func(own *conf.OwnAgent, program string) []string { return DriveSentence(own, home, program) },
	}, nil
}

// wake starts the agent before a connect, when it is installed and does not run. It returns what is to be said about that.
func (p *program) wake(ctx context.Context, files host.Files, home string) (said string) {
	setup.Wake(ctx, setup.Options{Files: files, Home: home, Waits: p.Installing.Waits, System: p.Installing.System, Say: func(line string) { said += ". " + line }})
	return said
}
