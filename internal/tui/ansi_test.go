package tui

import (
	"regexp"
	"strings"
	"testing"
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
