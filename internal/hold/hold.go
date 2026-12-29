// Package hold keeps a command alive on the computer on which its job has the seat, while the one who sent it comes and goes.
//
// Three programs take part. [Call] is dmc run --there, where the command was typed. [Job] is what it starts over ssh: it only copies
// between its stdin and stdout and the holder. [Hold] is the holder, one for each command: it starts the command, owns every process
// that comes of it, and keeps what it prints and its exit code on the disk. A connection that is cut means nothing to it.
//
// A command runs at most once. Its name and a random key stand on the disk before it is started, and for days after its end: the same key
// comes back to it, another one is refused, and when it stands there as started and has no holder, it is lost and not started again. The
// states are those of [record].
package hold

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
)

// Options are what [Job] and [Hold] work with.
type Options struct {
	Home    string   // jobs work in its folder conf.JobsFolder when agent.toml names no drive
	Config  string   // agent.toml, for the drives and for how long a job may go on alone. Beside it stands where each command is
	Self    []string // how this program is started, without the word for what it does
	Agent   int      // Windows: the process of the agent of this computer; 0: none runs
	Version string
	Times   Times
	Look    func([]conf.Drive) []Seen             // measures drives now, see [Seen]; nil: each is there, with all the room that there can be
	Lives   func(unit string) (works, known bool) // asks the system whether something of a command runs; nil: it is really asked

	base  string // the folder for jobs on one drive, see on; empty: that in Home
	drive string // the name of that drive
	kind  string // and its kind; empty: not known

	test func(*holder) // only tests of this package: something in it is replaced before the command starts
}

// Times are how often and how long.
type Times struct {
	Beat    time.Duration   // each side says something at least so often
	Silence time.Duration   // when nothing comes for so long, the connection is cut
	First   time.Duration   // for the first greeting, and for the command to come to a new holder
	Again   []time.Duration // between two tries to connect; the last one counts for all further ones
	Grace   time.Duration   // from the request to end until the processes are killed
	Look    time.Duration   // between two looks at whether to suspend, and at agent.toml
	Inside  time.Duration   // between two looks at what could not be suspended
	Sure    time.Duration   // so long a new time for the end has to stand in agent.toml before it can end a job
	Room    time.Duration   // between two tries to write when the disk is full
	Drive   time.Duration   // so long a drive may keep somebody waiting who comes back to a command, or asks for it
	Keep    time.Duration   // the output after the end, when nobody comes for it
}

// DefaultTimes are the usual ones.
func DefaultTimes() Times {
	return Times{
		Beat: 15 * time.Second, Silence: time.Minute, First: time.Minute,
		Again: []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second},
		Grace: 10 * time.Second, Look: 2 * time.Second, Inside: 10 * time.Second, Sure: 30 * time.Second, Room: time.Second, Drive: 20 * time.Second, Keep: 7 * 24 * time.Hour,
	}
}

// Name is that of one command. Step is empty for the command of the seat itself.
type Name struct {
	Project string `json:"project"`
	Job     string `json:"job"`
	Step    string `json:"step,omitempty"`
}

func (n Name) String() string {
	text := n.Project + "-" + n.Job
	if n.Step != "" {
		text += "-" + n.Step
	}
	return text
}

var (
	jobName  = regexp.MustCompile(`^j[0-9]{1,18}$`)
	stepName = regexp.MustCompile(`^(s[a-z0-9]{1,20})?$`) // it never looks like the ID of a job: the agent tells works by their names
)

// check refuses what is no name: it becomes that of a folder, of a unit and of a job object here.
func (n Name) check() error {
	if conf.WrongProject(n.Project) != "" || !jobName.MatchString(n.Job) || !stepName.MatchString(n.Step) {
		return fmt.Errorf("%q is no name of a job", n.String())
	}
	if !filepath.IsLocal(n.Project) { // such as con and nul on Windows
		return fmt.Errorf("no folder can have the name %s on this computer, so this project cannot work here", n.Project)
	}
	return nil
}

var recordName = regexp.MustCompile(`^(.+)-(j[0-9]+)(?:-(s[a-z0-9]+))?$`)

// NameOf reads the name of a command from the folder of its record, which is the word behind hold when a holder is started.
func NameOf(dir string) (n Name, ok bool) {
	m := recordName.FindStringSubmatch(filepath.Base(dir))
	if m == nil {
		return n, false
	}
	n = Name{Project: m[1], Job: m[2], Step: m[3]}
	return n, n.check() == nil
}

// unit is the name of the systemd unit and of the job object. The agent finds the work of a job by it.
func (n Name) unit() string { return "dmc-" + n.String() }

// Records is the folder with the records in a folder for jobs. No project has a dot in its name.
const Records = ".dmc"

// Where things are, below the folder for jobs of one drive.
func (o Options) root() string {
	if o.base != "" {
		return o.base
	}
	return filepath.Join(o.Home, conf.JobsFolder)
}
func (o Options) records() string        { return filepath.Join(o.root(), Records) }
func (o Options) record(n Name) string   { return filepath.Join(o.records(), n.String()) }
func (o Options) work(n Name) string     { return filepath.Join(o.root(), n.Project) }
func (o Options) self(w string) []string { return append(o.Self[:len(o.Self):len(o.Self)], w) }

// outside are the programs whose real work goes on elsewhere, in WSL or in a container. To suspend one stops only the program in front:
// nobody would read what the work prints, and nobody would see its end.
var outside = []string{"wsl", "docker"}

func isOutside(name string) bool {
	name = strings.TrimSuffix(strings.ToLower(name), ".exe")
	for _, o := range outside {
		if name == o {
			return true
		}
	}
	return false
}

// tree is a command with every process that comes of it.
type tree interface {
	start(*exec.Cmd) error
	ask() error               // to end by itself: Ctrl-Break, or SIGINT
	kill()                    // all of it, also when it is suspended. It returns when nothing is left, or after some seconds
	freeze(on bool) error     // errFirm: this computer cannot do it
	probe() error             // the same answer, and nothing happens
	names() ([]string, error) // of the programs in it
	strays() []int            // processes of the command that have left it: freeze does not reach them
	close()                   // when it has ended
}

// errNotStarted is what ask says without a process: its number would be 0, and for both systems that is the holder itself.
var errNotStarted = errors.New("nothing was started")

var errFirm = errors.New("cannot suspend jobs on this computer")

// How long the system may take to end, or to stop, all of a tree.
const killTime = 10 * time.Second

func isFolder(dir string) error {
	i, err := os.Stat(dir)
	if err == nil && !i.IsDir() {
		err = fmt.Errorf("%s is no folder", dir)
	}
	return err
}

// killed is the exit code of a command that had to be ended by force. A shell on Linux gives the same.
const killed = 137
