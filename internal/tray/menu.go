package tray

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/host"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// Action is what a line of the menu is for.
type Action int

// The actions. Their numbers are also those of the lines in the menu of the system.
const (
	None Action = iota
	PauseHour
	PauseDay // of work: eight hours
	PauseOpen
	Resume
	Overview
	Log
	Page
	SignIn
	Quit
	Update // to the version that the menu has shown
)

// Line is one of the menu. One that is Info cannot be chosen.
type Line struct {
	Text  string
	Right string // stands at the right edge, where the system can do that
	Rule  bool   // only a line between others
	Head  bool   // the first one
	Info  bool
	Ticks bool // it can have a tick
	Tick  bool // it has one
	Do    Action
	More  []Line // opens beside it

	Version string // for Update: to this one
	Number  int32  // on Linux, see offers; zero: that of Do
}

// One is the line as a single text, for a menu without a right edge.
func (l Line) One() string {
	if l.Right == "" {
		return l.Text
	}
	return l.Text + ": " + l.Right
}

// offers are the versions that the menu of one icon has offered. The desktop of Linux keeps a menu, and says later which number was chosen in it. By
// then the line can have another version, so each version has a number of its own.
type offers []string

// firstOffer is the number of the first one. It is far above those of all other lines.
const firstOffer = 1000

// number gives the lines of a menu their numbers.
func (o *offers) number(list []Line) {
	for i := range list {
		l := &list[i]
		o.number(l.More)
		if l.Do != Update {
			continue
		}
		at := slices.Index(*o, l.Version)
		if at < 0 {
			at, *o = len(*o), append(*o, l.Version)
		}
		l.Number = int32(firstOffer + at)
	}
}

// version is what has this number; empty: nothing.
func (o offers) version(number int32) string {
	if at := int(number) - firstOffer; at >= 0 && at < len(o) {
		return o[at]
	}
	return ""
}

// chosen is the version of the line for this action.
func chosen(list []Line, a Action) string {
	for _, l := range list {
		if l.Do == a && l.Version != "" {
			return l.Version
		}
		if v := chosen(l.More, a); v != "" {
			return v
		}
	}
	return ""
}

// The systems whose menus differ. They are not asked for here, so that each can be tested on both.
const (
	Windows = "windows"
	Linux   = "linux"
)

const (
	mostDrives = 3
	mostJobs   = 10
)

// Lines is the menu for what was seen, at this moment, on this system.
func Lines(s Seen, system string, now time.Time) (list []Line) {
	info := func(text, right string) { list = append(list, Line{Text: text, Right: right, Info: true}) }
	rule := func() { list = append(list, Line{Rule: true}) }
	head := func(text, right string) { list = append(list, Line{Text: text, Right: right, Info: true, Head: true}) }
	if s.Newer {
		info("Sign out and in again to update this icon", "")
		return list
	}

	st := s.Status
	typed := "Use: " + cmp.Or(s.Self, "dmc-agent") + " connect"
	fresh := st == nil && !s.Joined || st != nil && st.State == host.New // it has never been connected
	switch {
	case fresh:
		head("This computer", "Not connected")
		if st != nil {
			list = append(list, load(st)...)
		}
	case st == nil:
		head("The agent does not run", "")
	case st.State == host.Up:
		word := "Connected"
		if held(st, now) {
			word = "Paused"
		}
		if ms := ping(st.Ping); ms != "" {
			word += ", " + ms
		}
		head(name(st), word)
		list = append(list, load(st)...)
	default:
		head(name(st), "Lost for "+view.Ago(now.Sub(st.Since)))
		info("Tries Again", "by itself")
		if st.Why != "" {
			info("Reason", reason(st))
		}
	}

	if st != nil && !fresh {
		rule()
		list = append(list, jobs(st, now)...)
		list = append(list, closed(st, now)...)
		_, here := st.paused(now)
		switch {
		case here:
			rule()
			list = append(list, Line{Text: "Resume New Jobs", Do: Resume})
		case st.State == host.Up && !held(st, now):
			rule()
			list = append(list, Line{Text: "Pause New Jobs", More: []Line{{Text: "For 1 Hour", Do: PauseHour}, {Text: "For 8 Hours", Do: PauseDay}, {Text: "Until I Resume", Do: PauseOpen}}})
		}
	}
	if s.Failed != "" {
		rule()
		info(view.Clean(s.Failed, 120), "")
	}
	if fresh {
		rule()
		if s.Page && !s.PageGone {
			list = append(list, Line{Text: "Connect to a Controller\u2026", Do: Page})
		} else {
			info(typed, "")
		}
	}
	rule()
	before := len(list)
	if s.Overview && system == Windows && !fresh {
		list = append(list, Line{Text: "Open Overview", Do: Overview})
	}
	if s.Log && system == Windows {
		list = append(list, Line{Text: "Open Log", Do: Log})
	}
	switch {
	case !s.Page || fresh:
	case s.PageGone:
		info(typed, "")
	default:
		list = append(list, Line{Text: "Connection\u2026", Do: Page})
	}
	if s.SignIn != nil {
		text := "Start at Sign-In" // the agent and this icon
		if system == Linux {
			text = "Show This Icon at Sign-In"
		}
		list = append(list, Line{Text: text, Do: SignIn, Ticks: true, Tick: *s.SignIn})
	}
	if len(list) > before {
		rule()
	}
	info("dmc-agent "+host.Version, "")
	if s.Status != nil && s.Status.Update != nil { // also one from a file that somebody has brought, or with a yes from afar
		switch u := s.Status.Update; {
		case u.Step != host.Changes:
			info("Updates to "+clean(u.Version)+" When No Job Runs", "")
		case u.Version != host.Version: // else it is this one, and is looked at
			info("Updates to "+clean(u.Version)+" Now", "")
		}
	} else if v := newer(s); v != "" {
		list = append(list, Line{Text: "Update to " + v, More: []Line{{Text: "Update When No Job Runs", Do: Update, Version: v}}})
	} else if s.Status != nil && s.Status.Offer != nil && s.Status.Offer.Agreed {
		info("Updates to "+clean(s.Status.Offer.Version)+" When No Job Runs", "")
	}
	if s.Status != nil && s.Status.Loads != nil && s.Status.Loads.Why != "" {
		info(clean(s.Status.Loads.Version)+" does not come yet: "+view.Clean(s.Status.Loads.Why, 120), "")
	}
	if s.Status != nil && s.Status.Update == nil && s.Status.Updated != nil && !s.Status.Updated.Done { // another yes says how that one stands
		info(clean(s.Status.Updated.Version)+" was not put in place: "+view.Clean(s.Status.Updated.Why, 120), "")
	}
	quit := "Quit"
	if system == Linux { // the agent goes on there
		quit = "Hide This Icon"
	}
	return append(list, Line{Text: quit, Do: Quit})
}

// newer is the version at the door to which this computer can be updated with a yes; empty: none.
func newer(s Seen) string {
	if s.Status == nil || s.Status.Offer == nil || s.Status.Offer.Agreed || s.Status.Offer.Broken {
		return ""
	}
	return clean(s.Status.Offer.Version)
}

// name is this computer: its ID, when the controller has said it, and its name.
func name(st *Status) string {
	return strings.TrimSpace(clean(here(st).ID) + " " + clean(st.Machine))
}

// reason is why the connection is not there. What an error of the network begins with is known here, and would leave no room for the rest.
func reason(st *Status) string {
	why := st.Why
	if !strings.HasPrefix(why, "the door says: ") { // those are words of the controller
		for _, u := range usual {
			if strings.Contains(why, u.long) {
				return u.short
			}
		}
	}
	for _, known := range []string{"cannot connect to " + st.Address + ": ", "dial tcp " + st.Address + ": ", "connectex: ", "connect: "} {
		why = strings.TrimPrefix(why, known)
	}
	return view.Clean(why, 120)
}

// usual are the reasons that come most often, in the few words that a menu has room for. dmc-agent status and the log have all of them. long is a
// part of what package far or the system says; the first one that fits counts.
var usual = []struct{ long, short string }{
	{" gave no answer in ", "no answer from the port"},
	{"connected party did not properly respond", "no answer from the port"}, // Windows
	{"connection timed out", "no answer from the port"},
	{"connection refused", "the port is closed"},
	{"actively refused it", "the port is closed"}, // Windows
	{"there is no computer with the name in ", "no computer has its name"},
	{" cannot be looked up: ", "its name cannot be looked up"},
	{"network is unreachable", "its network cannot be reached"},
	{"unreachable network", "its network cannot be reached"}, // Windows
	{"no route to host", "its network cannot be reached"},
	{"unreachable host", "its network cannot be reached"}, // Windows
	{"what answers at ", "no dmc door at this port"},
	{" has another key than the one ", "the door has another key"},
	{" speaks another version of the language", "the door has another version"},
	{" takes connections, and then says nothing", "no answer from the door"},
	{" did not answer in ", "no answer from the door"},
	{" has closed the connection ", "the door ends the connection"},
	{"the door does not know the key of this computer", "the door does not know this computer"},
}

// here is what the controller says of this computer itself, without the machines inside it.
func here(st *Status) wire.Here {
	for _, h := range st.Here {
		if h.Machine == st.Machine {
			return h
		}
	}
	return wire.Here{}
}

// held tells whether somebody has paused this computer, here or on the controller.
func held(st *Status, now time.Time) bool {
	_, paused := st.paused(now)
	return paused || here(st).Closed == "paused"
}

func ping(us int64) string {
	switch {
	case us <= 0:
		return ""
	case us < 1000:
		return "less than 1 ms"
	}
	return fmt.Sprintf("%d ms", us/1000)
}

// load is what is used of this computer. What is free for jobs only the controller knows.
func load(st *Status) (list []Line) {
	info := func(text, right string) { list = append(list, Line{Text: text, Right: right, Info: true}) }
	if st.Used != nil && st.Total != nil {
		info("CPU in Use", fmt.Sprintf("%s of %s threads", view.Threads(st.Used.CPU), strings.TrimSuffix(view.Threads(st.Total.CPU), ".0")))
		info("RAM in Use", fmt.Sprintf("%s of %d GiB", view.GiB(st.Used.Mem), (st.Total.Mem+1<<29)>>30))
	}
	if len(st.Drives) == 0 && st.Disk != nil {
		info("Disk Free", fmt.Sprintf("%d GiB", *st.Disk>>30))
	}
	for i, d := range st.Drives {
		if i == mostDrives {
			break
		}
		drive := clean(d.Name)
		if len(drive) == 1 {
			drive = strings.ToUpper(drive) // a letter of Windows
		}
		text := "Disk Free"
		if len(st.Drives) > 1 {
			text = "Disk " + drive + " Free"
		}
		switch {
		case d.Gone:
			info("Disk "+drive+" is not there", "")
		case d.Free != nil && d.Size > 0:
			info(text, fmt.Sprintf("%d of %d GiB", *d.Free>>30, d.Size>>30))
		case d.Free != nil:
			info(text, fmt.Sprintf("%d GiB", *d.Free>>30))
		}
	}
	return list
}

func jobs(st *Status, now time.Time) []Line {
	many := "None"
	if len(st.Jobs) > 0 {
		many = fmt.Sprint(len(st.Jobs))
	}
	list := []Line{{Text: "Jobs Here", Right: many, Info: true}}
	for i, j := range st.Jobs {
		if i == mostJobs {
			list = append(list, Line{Text: fmt.Sprintf("and %d more", len(st.Jobs)-i), Info: true})
			break
		}
		l := Line{Text: clean(j.ID) + ", " + clean(j.Project), Info: true}
		if j.Name != "" { // a controller of before does not say it
			l.Text = clean(j.ID) + " " + clean(j.Name) + ", " + clean(j.Project)
		}
		switch {
		case !j.Suspended.IsZero():
			l.Right = "suspended"
		case !j.Cut.IsZero():
			l.Right = "cut off"
		case !j.Started.IsZero():
			l.Right = view.Ago(now.Sub(j.Started))
		}
		list = append(list, l)
		if !j.Suspended.IsZero() && !j.Ends.IsZero() {
			list = append(list, Line{Text: "Ends by Itself", Right: clock(j.Ends, now), Info: true})
		}
	}
	return list
}

// closed says why this computer takes no new job.
func closed(st *Status, now time.Time) (list []Line) {
	info := func(text, right string) { list = append(list, Line{Text: text, Right: right, Info: true}) }
	until, paused := st.paused(now)
	switch {
	case paused && until.IsZero():
		info("Paused Until", "I Resume")
	case paused:
		info("Paused Until", clock(until, now))
	}
	if st.State != host.Up {
		return list // what the controller has said last may be old
	}
	switch h := here(st); h.Closed {
	case "":
	case "paused":
		text := "Paused on the controller"
		if !h.Until.IsZero() {
			text += " until " + clock(h.Until, now)
		}
		info(text, "")
	case "trouble":
		if !paused { // the agent says it as a trouble that somebody has paused it here
			info("Takes no new job", reasons[h.Closed])
		}
	default:
		info("Takes no new job", reasons[h.Closed])
	}
	for i := range list {
		if l := &list[i]; l.Text == "Takes no new job" && l.Right != "" { // one text on both systems, as a sentence
			l.Text, l.Right = l.One(), ""
		}
	}
	return list
}

// reasons are the words for why a machine is closed, by the kind that the controller sends. Another kind has none, and so has "trouble":
// that is also a pause here which has just ended, until the controller has heard of it.
var reasons = map[string]string{
	"disk":           "disk is full",
	"duplicate":      "two computers report as this one",
	"hot":            "it is too hot",
	"no-temperature": "its temperature is not known",
	"off":            "it does not run",
	"resting":        "it waits some minutes after a start",
	"silent":         "its reports do not arrive",
	"untested":       "it is not tested yet by dmc agent add",
}

// clock is a time of day for this user, with the day when that is not today.
func clock(at, now time.Time) string {
	at, now = at.Local(), now.Local()
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }
	switch text := at.Format("15:04"); day(at).Sub(day(now)) {
	case 0:
		return text
	case 24 * time.Hour:
		return text + " tomorrow"
	default:
		return text + " on " + at.Format("2 Jan")
	}
}

// Picture is the one for what was seen.
func Picture(s Seen, now time.Time) string {
	switch st := s.Status; {
	case st == nil || st.State != host.Up:
		return Lost
	case held(st, now), here(st).Closed != "" && here(st).Closed != "resting": // that one is over by itself in some minutes
		return Paused
	case len(st.Jobs) > 0:
		return Busy
	}
	return Idle
}

// Tip is the text beside the pointer.
func Tip(s Seen, now time.Time) string {
	st := s.Status
	switch {
	case s.Newer:
		return "Sign out and in again to update this icon"
	case st == nil && s.Joined:
		return "The agent does not run"
	case st == nil || st.State == host.New:
		return "This computer: not connected"
	}
	words := []string{"lost for " + view.Ago(now.Sub(st.Since))}
	if st.State == host.Up {
		words[0] = "connected"
		if held(st, now) {
			words[0] = "paused"
		}
		if ms := ping(st.Ping); ms != "" {
			words = append(words, ms)
		}
	}
	switch len(st.Jobs) {
	case 0:
		words = append(words, "no job")
	case 1:
		words = append(words, "1 job")
	default:
		words = append(words, fmt.Sprintf("%d jobs", len(st.Jobs)))
	}
	return clean(st.Machine) + ": " + strings.Join(words, ", ")
}
