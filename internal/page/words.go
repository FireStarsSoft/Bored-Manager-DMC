package page

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"fmt"
	"html"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/FireStarsSoft/DevMachinesController/internal/host"
	"github.com/FireStarsSoft/DevMachinesController/internal/view"
)

var (
	//go:embed page.html
	pageHTML string
	//go:embed said.html
	saidHTML string
	//go:embed page.css
	style string
	//go:embed page.js
	script string
)

// policy lets the page use what stands in it and speak to its own server, and nothing else.
var policy = sync.OnceValue(func() string {
	hash := func(text string) string {
		sum := sha256.Sum256([]byte(text))
		return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	return "default-src 'none'; style-src " + hash(style) + "; script-src " + hash(script) + "; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
})

// mostName is how much of a name from elsewhere the page shows.
const mostName = 200

// blank is the page before anything is typed.
func blank(n Now, secret string, life time.Duration) string {
	now, machine := "", "<name>"
	if n.Machine != "" {
		machine = view.Clean(n.Machine, mostName)
		now = `<p id="now">` + html.EscapeString(fmt.Sprintf("This computer is %s at %s. A new code takes the place of that connection.", machine, view.Clean(n.Address, mostName))) + "</p>\n"
	}
	return strings.NewReplacer("{style}", style, "{script}", script, "{now}", now,
		"{secret}", html.EscapeString(secret), "{life}", fmt.Sprint(int(life/time.Second)),
		"{machine}", html.EscapeString(machine), "{address}", html.EscapeString(view.Clean(n.Address, mostName)), "{command}", html.EscapeString(n.Command),
	).Replace(pageHTML)
}

// refusal is what somebody sees who comes with a token that is not good any more.
func refusal(twice, begun bool) string {
	title, text := "This page is over", "Open it again from the menu of the icon."
	if twice {
		title, text = "This page was opened already", "It is closed now, wherever it was. Open it again from the menu of the icon."
	}
	if begun {
		text += " A connection was being made just now. The menu says whether this computer is connected. If that was not you, get a new code and connect it again."
	}
	return strings.NewReplacer("{style}", style, "{title}", title, "{text}", text).Replace(saidHTML)
}

// reply is an answer as the script of the page gets it.
type reply struct {
	Error   string `json:"error,omitempty"`
	Steps   []step `json:"steps,omitempty"`
	Notes   []Note `json:"notes,omitempty"`
	Connect string `json:"connect,omitempty"` // stands on the button; absent: it is closed
	Done    string `json:"done,omitempty"`
	Over    bool   `json:"over,omitempty"` // this page can do nothing any more
}

type step struct {
	State string `json:"state"` // the picture
	Mark  string `json:"mark"`  // and its name
	Name  string `json:"name"`
	Text  string `json:"text"`
}

var ended = reply{Error: "This page is over. Open it again from the menu of the icon.", Over: true}

const busy = "Something else goes on just now. Wait for its end."

// written is an answer in the words of the page. The steps are those of the command, which says some more and writes them without capitals.
func written(a Answer) reply {
	r := reply{Error: capital(a.Error), Notes: a.Notes, Done: capital(a.Done)}
	for _, s := range a.Steps {
		mark := map[string]string{host.StepOK: "Good", host.StepFail: "Failed", host.StepNone: "None"}[s.State]
		if s.State == host.StepNone && s.Text == "not checked" {
			mark = "Not checked"
		}
		text := s.Short()
		if s.Name != "Address" { // that may be a name
			text = capital(text)
		}
		var name []string
		for _, word := range strings.Fields(s.Name) {
			name = append(name, capital(word))
		}
		r.Steps = append(r.Steps, step{s.State, mark, strings.Join(name, " "), text})
	}
	if a.Machine != "" {
		r.Connect = "Connect as " + view.Clean(a.Machine, mostName)
	}
	return r
}

func capital(text string) string {
	first, size := utf8.DecodeRuneInString(text)
	if size == 0 {
		return text
	}
	return string(unicode.ToUpper(first)) + text[size:]
}
