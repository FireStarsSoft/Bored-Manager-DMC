package tui

import (
	"regexp"
	"strings"
	"testing"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

func TestColours(t *testing.T) {
	for _, c := range []struct {
		env  string
		want Colours
	}{
		{"", Sixteen}, {"TERM=xterm", Sixteen}, {"TERM=xterm-256color", Many}, {"TERM=xterm-256color COLORTERM=truecolor", True},
		{"COLORTERM=24bit", True}, {"WT_SESSION=1", True}, {"TERM=dumb COLORTERM=truecolor", None}, {"NO_COLOR=1 COLORTERM=truecolor", None},
	} {
		got := colours(func(name string) string {
			for _, f := range strings.Fields(c.env) {
				if v, ok := strings.CutPrefix(f, name+"="); ok {
					return v
				}
			}
			return ""
		})
		if got != c.want {
			t.Errorf("%q: %d, want %d", c.env, got, c.want)
		}
	}
}

// Without its orders the output is the text, in all numbers of colours: colour never carries something that the text does not.
func TestAnsi(t *testing.T) {
	s := drawings[0].model(t).Draw(120, 30)
	order := regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
	row := regexp.MustCompile(`\x1b\[\d+;1H`)
	for c, has := range map[Colours]string{None: "\x1b[0;1m", Sixteen: ";96;40m", Many: ";38;5;75;48;5;235m", True: ";38;2;108;182;240;48;2;26;37;48m"} {
		b := string(s.Ansi(c))
		var text strings.Builder
		for _, r := range row.Split(b, -1)[1:] {
			text.WriteString(strings.TrimRight(order.ReplaceAllString(r, ""), " ") + "\n")
		}
		if text.String() != s.Text() {
			t.Errorf("%d colours: the text is\n%s", c, text.String())
		}
		if !strings.Contains(b, has) {
			t.Errorf("%d colours: no %q", c, has)
		}
	}
	if b := string(s.Ansi(None)); regexp.MustCompile(`\x1b\[[0-9;]*[34][0-9;]*m`).MatchString(b) {
		t.Error("colours although there are none")
	}
	if b := string(s.Ansi(True)); !strings.Contains(b, ";48;2;47;68;88m") {
		t.Error("the selected row has no ground of its own")
	}
}

func TestWhichTerminalsHaveOnlyASCII(t *testing.T) {
	for _, c := range []struct {
		env, system string
		want        bool
	}{
		{"", "linux", false}, {"LANG=C", "linux", false}, {"LANG=en_US.UTF-8", "linux", false}, {"LANG=C.utf8", "linux", false}, {"LANG=en_US.ISO-8859-1", "linux", true},
		{"LANG=de_DE.ISO-8859-15@euro", "linux", true}, {"LANG=en_US.ISO-8859-1 LC_ALL=C.UTF-8", "linux", false}, {"LANG=en_US.UTF-8 LC_CTYPE=en_US.ISO-8859-1", "linux", true},
		{"LANG=en_US.ISO-8859-1 LC_CTYPE=en_US.UTF-8@x", "linux", false}, {"TERM=dumb LANG=en_US.UTF-8", "linux", true}, {"TERM=dumb LANG=en_US.ISO-8859-1", "windows", false},
	} {
		got := onlyASCII(func(name string) string {
			for _, f := range strings.Fields(c.env) {
				if v, ok := strings.CutPrefix(f, name+"="); ok {
					return v
				}
			}
			return ""
		}, c.system)
		if got != c.want {
			t.Errorf("%q on %s: %v", c.env, c.system, got)
		}
	}
}

// Every scene in ASCII: each row keeps its width, and nothing else is left.
func TestPlainly(t *testing.T) {
	for name, m := range scenes(t) {
		s := m.Draw(100, 40)
		for i, r := range s {
			for _, p := range r {
				got := string(plainly([]byte(p.Text)))
				if len(got) != view.Cells(p.Text) || strings.ContainsFunc(got, func(r rune) bool { return r >= 0x80 }) {
					t.Fatalf("%s, row %d: %q became %q", name, i+1, p.Text, got)
				}
			}
		}
	}
	for sign, stand := range signs {
		if view.Cells(string(sign)) != 1 || stand >= 0x80 {
			t.Errorf("%q becomes %q", sign, stand)
		}
	}
}

// The ground of a chart, and of a cell in which what jobs hold goes on above the other load.
func TestTheGroundOfACell(t *testing.T) {
	s := Screen{{{Text: "▁", Tone: Chart, Under: Held}, {Text: " ", Tone: Chart, Under: Plot}}}
	for c, want := range map[Colours]string{None: "\x1b[0m▁\x1b[0m ", Sixteen: "\x1b[0;90;106m▁\x1b[0;90;40m ", Many: "\x1b[0;38;5;243;48;5;75m▁\x1b[0;38;5;243;48;5;236m ",
		True: "\x1b[0;38;2;106;123;138;48;2;108;182;240m▁\x1b[0;38;2;106;123;138;48;2;34;48;60m "} {
		if got := string(s.Ansi(c)); !strings.Contains(got, want) {
			t.Errorf("%d colours: %q, want %q", c, got, want)
		}
	}
}
