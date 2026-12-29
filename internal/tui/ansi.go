package tui

import (
	"bytes"
	"cmp"
	"fmt"
	"strings"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// Text is the picture without colours, and without the spaces at the end of a row.
func (s Screen) Text() string {
	var out strings.Builder
	for _, r := range s {
		var text strings.Builder
		for _, p := range r {
			text.WriteString(p.Text)
		}
		out.WriteString(strings.TrimRight(text.String(), " ") + "\n")
	}
	return out.String()
}

// colour has the numbers of a tone in each kind of terminal: red, green and blue; one of 256; and one of the first sixteen, which
// people choose themselves, as the number that sets it.
type colour struct {
	rgb  uint32
	many uint8
	few  int
}

// The first sixteen come with a black ground of our own: on that of the terminal, which may be light, they could not be read.
var (
	ground = colour{0x1A2530, 235, 40}
	tones  = [...]colour{
		Text: {0xE6ECF1, 255, 97}, Rule: {0x435566, 240, 90}, Dim: {0xA9B7C3, 250, 37}, Held: {0x6CB6F0, 75, 96}, Outside: {0x8896A3, 246, 37},
		Reserve: {0x5C6E7E, 242, 90}, Warn: {0xF5B25E, 215, 93}, Bad: {0xFFA08F, 210, 91}, Selected: {0x2F4458, 238, 44},
		Chart: {0x6A7B8A, 243, 90}, Plot: {0x22303C, 236, 40},
	}
)

// code sets one colour. what is 38 for text and 48 for the ground.
func (c colour) code(what int, n Colours) string {
	switch n {
	case True:
		return fmt.Sprintf(";%d;2;%d;%d;%d", what, c.rgb>>16, c.rgb>>8&255, c.rgb&255)
	case Many:
		return fmt.Sprintf(";%d;5;%d", what, c.many)
	case Sixteen:
		if what == 48 && (c.few < 40 || c.few >= 90) { // the number is that of a text
			return fmt.Sprintf(";%d", c.few+10)
		}
		return fmt.Sprintf(";%d", c.few)
	}
	return ""
}

// Ansi draws the picture from the upper left corner. Each row goes to its place by its number and first wipes it, so a character
// that is wider or narrower than expected spoils only its own row.
func (s Screen) Ansi(c Colours) []byte {
	var out bytes.Buffer
	for i, r := range s {
		fmt.Fprintf(&out, "\x1b[%d;1H\x1b[0%sm\x1b[K", i+1, ground.code(48, c))
		for _, p := range r {
			if p.Text == "" {
				continue
			}
			bold, back := "", ground
			if p.Bold {
				bold = ";1"
			}
			switch {
			case p.Back:
				back = tones[Selected]
			case p.Under != Text:
				back = tones[p.Under]
			}
			fmt.Fprintf(&out, "\x1b[0%s%s%sm%s", bold, tones[p.Tone].code(38, c), back.code(48, c), p.Text)
		}
	}
	out.WriteString("\x1b[0m")
	return out.Bytes()
}

// signs stand in for the characters of the picture where a terminal has only those of ASCII. Each is as wide.
var signs = map[rune]rune{
	'█': '#', '▒': '=', '·': '.', '─': '-', '…': '~', '▁': '_', '▂': '_', '▃': '_', '▄': '=', '▅': '=', '▆': '=', '▇': '=',
	'↑': '^', '↓': 'v', '←': '<', '→': '>', '−': '-', '°': '*',
}

// plainly writes a picture with ASCII alone. What has no sign of its own, such as a letter in a name, becomes a question mark for each cell.
func plainly(b []byte) []byte {
	var out bytes.Buffer
	for _, r := range string(b) {
		switch s := signs[r]; {
		case r < 0x80:
			out.WriteRune(r)
		case s != 0:
			out.WriteRune(s)
		default:
			out.WriteString(strings.Repeat("?", view.Cells(string(r))))
		}
	}
	return out.Bytes()
}

// onlyASCII tells whether the terminal shows nothing else: the environment names another charset than UTF-8, or the terminal is a dumb one. That of
// Windows takes UTF-8 whatever is set.
func onlyASCII(env func(string) string, system string) bool {
	if system == "windows" {
		return false
	}
	if env("TERM") == "dumb" {
		return true
	}
	_, charset, _ := strings.Cut(cmp.Or(env("LC_ALL"), env("LC_CTYPE"), env("LANG")), ".")
	charset, _, _ = strings.Cut(charset, "@")
	return charset != "" && !strings.EqualFold(strings.ReplaceAll(charset, "-", ""), "utf8")
}

// colours says how many colours the terminal has, by the environment.
func colours(env func(string) string) Colours {
	term, more := env("TERM"), env("COLORTERM")
	switch {
	case env("NO_COLOR") != "" || term == "dumb":
		return None
	case more == "truecolor" || more == "24bit" || env("WT_SESSION") != "": // the last is set by Windows Terminal
		return True
	case strings.Contains(term, "256color"):
		return Many
	}
	return Sixteen
}
