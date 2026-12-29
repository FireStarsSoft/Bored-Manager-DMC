package cli

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/conf"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// typed is a conversation in which these lines are typed.
func typed(lines ...string) (*talk, *bytes.Buffer) {
	var e bytes.Buffer
	return newTalk(streams{strings.NewReader(strings.Join(append(lines, ""), "\n")), &bytes.Buffer{}, &e}), &e
}

func TestAMenu(t *testing.T) {
	system := menu{ask: "What?", options: []option{{"windows", "Windows"}, {"linux", "Linux"}}}
	usual := menu{ask: "What?", options: []option{{text: "This"}, {text: "That"}}, usual: 1, under: []string{"A line."}}
	const again = "Type a number from 1 to 2.\n"
	for name, c := range map[string]struct {
		m     menu
		lines []string
		n     int
		err   error
		says  string
	}{
		"a number":                {system, []string{"2"}, 2, nil, "What?\n  1  Windows\n  2  Linux\nYour choice: "},
		"a word":                  {system, []string{" LINUX "}, 2, nil, ""},
		"wrong, then right":       {system, []string{"3", "0", "mac", "-1", "99999999999999999999", "1"}, 1, nil, "Your choice: " + strings.Repeat(again+"Your choice: ", 5)},
		"Enter without a default": {system, []string{"", "", "1"}, 1, nil, "Your choice: Your choice: Your choice: "},
		"nobody":                  {system, nil, 0, errNobody, ""},
		"Enter with a default":    {usual, []string{""}, 1, nil, "What?\n  1  This\n  2  That\nA line.\nYour choice [1]: "},
		"the other one":           {usual, []string{"2"}, 2, nil, ""},
		"no word":                 {usual, []string{"that", "2"}, 2, nil, again + "Your choice [1]: "},
		"nobody at a default":     {usual, nil, 0, errNobody, ""},
		"nobody after a mistake":  {usual, []string{"x"}, 0, errNobody, again},
	} {
		talk, says := typed(c.lines...)
		n, err := talk.choose(context.Background(), c.m)
		if n != c.n || !errors.Is(err, c.err) || !strings.Contains(says.String(), c.says) {
			t.Errorf("%s: %d, %v\n%s", name, n, err, says)
		}
	}
	ctx, stop := context.WithCancel(context.Background())
	stop()
	talk, _ := typed("1")
	if _, err := talk.choose(ctx, usual); !errors.Is(err, context.Canceled) {
		t.Errorf("after Ctrl+C: %v", err)
	}
}

// The menus have taught him to type numbers, and 1 is no answer to a question with [y/N].
func TestYesOrNo(t *testing.T) {
	const again = "Type y or n.\n"
	for typedText, want := range map[string]struct {
		yes  bool
		err  error
		asks int
	}{
		"y": {true, nil, 1}, "YES": {true, nil, 1}, "n": {false, nil, 1}, "No": {false, nil, 1}, "": {false, nil, 1},
		"1\ny": {true, nil, 2}, "1\n2\nyep\nn": {false, nil, 4}, "1\n": {false, nil, 2}, "1": {false, errNobody, 2},
	} {
		talk, says := typed(strings.Split(typedText, "\n")...)
		yes, err := talk.yes(context.Background(), "Create it?")
		if yes != want.yes || !errors.Is(err, want.err) || strings.Count(says.String(), "Create it? [y/N] ") != want.asks || strings.Count(says.String(), again) != want.asks-1 {
			t.Errorf("%q: %v, %v\n%s", typedText, yes, err, says)
		}
	}
	talk, _ := typed()
	if yes, err := talk.yes(context.Background(), "Create it?"); yes || !errors.Is(err, errNobody) {
		t.Errorf("nobody: %v, %v", yes, err)
	}
}

func TestTheNumbersThatStayFree(t *testing.T) {
	for typedText, want := range map[string][3]int{
		"": {2, 10, 20}, "1": {2, 10, 20}, "4 16 50": {4, 16, 50}, "4, 16,50": {4, 16, 50}, "2\n\n1 2\n0 1 2": {0, 1, 2}, "4 16\n1": {2, 10, 20}, "4 x 5\n3\n5 6 7": {5, 6, 7},
	} {
		talk, says := typed(strings.Split(typedText, "\n")...)
		p := conf.Propose("win-2", view.KindWindows)
		if err := (&adding{talk: talk, name: "win-2"}).askReserve(context.Background(), &p); err != nil || [3]int{p.CPU, p.RAM, p.Disk} != want {
			t.Errorf("%q: %v, %+v\n%s", typedText, err, p, says)
		}
	}
	talk, says := typed("4 16", "1")
	p := conf.Propose("win-2", view.KindWindows)
	if err := (&adding{talk: talk, name: "win-2"}).askReserve(context.Background(), &p); err != nil {
		t.Error(err)
	}
	see(t, says.String(), "Your choice [1]: Type a number from 1 to 2.\nYour choice [1]: ")
	talk, says = typed("2", "1 2")
	p = conf.Propose("win-2", view.KindWindows)
	if err := (&adding{talk: talk, name: "win-2"}).askReserve(context.Background(), &p); !errors.Is(err, errNobody) {
		t.Error(err)
	}
	see(t, says.String(), "What stays free for the person at win-2?\n  1  2 threads, 10 GiB of RAM, 20 GiB of each drive\n  2  Other numbers\n", "Threads, GiB of RAM and GiB of each drive, such as 2 10 20: Write three numbers in this order, such as: 2 10 20\n")
}

// used makes the controller know these projects: the ones of its runners, of jobs that are there, and of those that have ended, each a minute
// before the next.
func (y *yard) used(allowed []string, now []string, ended ...string) {
	answers := y.asked.answer
	y.asked.answer = func(kind string, body []byte) (wire.Answer, error) {
		if kind != wire.KindRead || !bytes.Contains(body, []byte(`"queue"`)) && !bytes.Contains(body, []byte(`"history"`)) {
			return answers(kind, body)
		}
		a := &view.Answer{Format: view.Version, Made: time.Now()}
		if bytes.Contains(body, []byte(`"history"`)) {
			if !bytes.Contains(body, []byte(`"limit":200`)) {
				y.Errorf("asked was %s", body)
			}
			for i, name := range ended {
				a.Ended = append(a.Ended, view.Job{Project: name, Ended: a.Made.Add(time.Duration(i-len(ended)) * time.Minute)})
			}
			return pack(a), nil
		}
		for _, name := range allowed {
			a.Runners = append(a.Runners, view.Runner{Name: "pc", Allow: []view.Allow{{Project: name}}})
		}
		for i, name := range now {
			if i == 0 {
				a.Running = append(a.Running, view.Job{Project: name})
			} else {
				a.Waiting = append(a.Waiting, view.Job{Project: name})
			}
		}
		return pack(a), nil
	}
}

func TestTheProjectsThatAreKnown(t *testing.T) {
	ask := func(t *testing.T, y *yard, kind string, lines ...string) (p conf.Plan, says string, err error) {
		talk, e := typed(lines...)
		a, err := newAdding(context.Background(), talk.streams, "win-2")
		if err != nil {
			t.Fatal(err)
		}
		defer a.close()
		a.talk, a.kind = talk, kind
		err = a.askProjects(context.Background(), &p)
		if y.asked.open {
			t.Error("the connection to the controller is open while a person is asked")
		}
		return p, e.String(), err
	}
	y := newYard(t)
	y.used([]string{"shop", "never"}, []string{"wiki", "chat"}, "old", "shop", "chat", "new")
	const list = "Which projects may send jobs there?\n  1  wiki\n  2  chat\n  3  new\n  4  shop\n  5  old\n  6  never\nNumbers or names, with commas: "
	for typedText, want := range map[string]string{
		"1": "wiki", "4, 1": "shop wiki", "game": "game", "2,game , 4": "chat game shop", "shop,4": "shop", "\n5": "old",
	} {
		p, says, err := ask(t, y, view.KindWindows, strings.Split(typedText, "\n")...)
		if err != nil || strings.Join(p.Projects, " ") != want || !strings.HasPrefix(says, list) {
			t.Errorf("%q: %q, %v\n%s", typedText, p.Projects, err, says)
		}
	}
	for _, wrong := range []string{"7", "0", "1,7", "99999999999999999999"} {
		p, says, err := ask(t, y, view.KindWindows, wrong, "2")
		see(t, says, "Type a number from 1 to 6, or a name.\nNumbers or names, with commas: ")
		if err != nil || !slices.Equal(p.Projects, []string{"chat"}) {
			t.Errorf("%q: %q, %v", wrong, p.Projects, err)
		}
	}
	p, says, err := ask(t, y, view.KindWindows, "Big Shop", "aux", "1")
	see(t, says, `"Big Shop" is no name of a project`, "no folder with the name aux")
	if err != nil || !slices.Equal(p.Projects, []string{"wiki"}) {
		t.Errorf("%q, %v", p.Projects, err)
	}
	if _, _, err := ask(t, y, view.KindWindows); !errors.Is(err, errNobody) {
		t.Errorf("nobody: %v", err)
	}

	// Names that are not good there, and more than nine.
	y = newYard(t)
	y.used([]string{"3d-shop", "aux", "*"}, nil, "p1", "p2", "p3", "p4", "p5", "p6", "p7", "p8", "nul", "p9", "p10", "Big")
	_, says, _ = ask(t, y, view.KindWindows, "1")
	see(t, says, "  1  p10\n  2  p9\n  3  p8\n", "  9  p2\nNumbers")
	_, says, _ = ask(t, y, view.KindLinux, "1")
	see(t, says, "  3  nul\n") // there it is a name as any other

	// Without a list it is the question from before.
	for name, breaks := range map[string]func(y *yard){
		"no projects": func(y *yard) { y.used(nil, nil, "Big") },
		"no history": func(y *yard) {
			y.used([]string{"shop"}, nil)
			usual := y.asked.answer
			y.asked.answer = func(kind string, body []byte) (wire.Answer, error) {
				if bytes.Contains(body, []byte(`"history"`)) {
					return wire.Answer{Code: codeWrong, Reason: "the history cannot be read"}, nil
				}
				return usual(kind, body)
			}
		},
		"no controller": func(y *yard) { y.away = 2 },
	} {
		y := newYard(t)
		breaks(y)
		p, says, err := ask(t, y, view.KindWindows, "1", "chat")
		if err != nil || !slices.Equal(p.Projects, []string{"chat"}) || !strings.HasPrefix(says, "Projects that may send jobs there, with commas: \"1\" is no name") {
			t.Errorf("%s: %q, %v\n%s", name, p.Projects, err, says)
		}
	}
}

// The numbers and the words of all menus, through a whole run.
func TestAddingWithOtherAnswers(t *testing.T) {
	y := newYard(t)
	y.used([]string{"shop"}, []string{"chat"})
	y.onCode = func(y *yard) { y.join("linux-2") }
	yes := true
	y.docker = &yes
	_, errs, code := y.add("linux-2", "3", "Linux", "x", "1", "9", "1", "2, wiki", "docker", "2", "2", "3 4 30", "1", "y", "2")
	see(t, errs, "Type a number from 1 to 2.", "Which projects may send jobs there?\n  1  chat\n  2  shop\n",
		"\nlinux-2:\n  System     Linux\n  For        It runs jobs that other computers send\n  Key        ~/.ssh/id_ed25519.pub\n  Projects   shop, wiki\n  Jobs       Commands and scripts, and jobs in containers\n  Kept free  3 threads, 4 GiB of RAM, 30 GiB of each drive\nlinux-2 becomes m5",
		"Create it? [y/N] Type y or n.\nCreate it? [y/N]", "linux-2 is open for jobs")
	see(t, y.file("linux-2.toml"), "cpu = 3, ram = 4", "min_disk_gib = 30", `"docker"`, `["shop", "wiki"]`)
	if code != codeOK {
		t.Errorf("exit code %d", code)
	}
	// One that is only measured has a shorter summary.
	_, errs, _ = y.add("win-2", "1", "2", "", "n")
	see(t, errs, "\nwin-2:\n  System     Windows\n  For        It is only measured\n  Kept free  2 threads, 10 GiB of RAM, 20 GiB of each drive\nwin-2 becomes ")
	// A Windows with its WSL inside has the question about the jobs behind it.
	y = newYard(t)
	y.measured("win-2")
	_, errs, _ = y.add("win-2", "1", "", "shop", "2", "n")
	see(t, errs, "Which jobs?\n  1  Windows jobs\n")
	y.write("machines.d/win-2.toml", y.file("win-2.toml")+"[node.\"win-2/wsl\"]\nid = \"m6\"\nkind = \"wsl-vm\"\nparent = \"win-2\"\nreserve = { cpu = 1, ram = 1 }\n")
	y.Restart(context.Background())
	_, errs, code = y.add("win-2", "1", "", "shop", "n")
	see(t, errs, "win-2 is only measured.", "  Jobs       Windows jobs\n", "Write it? [y/N] Nothing was changed.")
	unseen(t, errs, "Which jobs?")
	if code != codeWrite {
		t.Errorf("exit code %d", code)
	}
}
