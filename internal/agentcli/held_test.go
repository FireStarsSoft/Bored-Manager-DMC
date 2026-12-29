package agentcli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/agent"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/hold"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/wire"
)

// The agent sees the records of the commands here, and names one that it cannot use once.
func TestTheHeldForTheAgent(t *testing.T) {
	home, said := t.TempDir(), []string{}
	write := func(name, text string) {
		t.Helper()
		dir := filepath.Join(home, "dmc-jobs", ".dmc", name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "job.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	look := held(hold.Options{Home: home, Config: filepath.Join(home, "agent.toml")}, func(text string) { said = append(said, text) })
	if list := look(); len(list) != 0 || len(said) != 0 {
		t.Errorf("no folder: %+v, %q", list, said)
	}
	since := time.Date(2026, 12, 28, 3, 2, 15, 0, time.UTC)
	write("shop-j2", `{"hold":1,"project":"shop","job":"j2","nonce":"0123456789abcdef0123456789abcdef","machine":"win-2/wsl","state":"ended","since":"2026-12-28T03:02:15Z","end":{"code":1,"limit_s":86400}}`)
	write("maps-j3", `{"hold":99}`)
	list := look()
	if len(list) != 1 || list[0].Project != "shop" || list[0].Job != "j2" || list[0].Machine != "win-2/wsl" || list[0].Unit == "" || !list[0].Over || list[0].Working || !list[0].Since.Equal(since) {
		t.Errorf("%+v", list)
	}
	look()
	if len(said) != 1 || !strings.Contains(said[0], "maps-j3") || !strings.Contains(said[0], "version 99") {
		t.Errorf("it says %q", said)
	}
	write("maps-j3", `{}`)
	look()
	if len(said) != 2 || slices.Contains(said[1:], said[0]) {
		t.Errorf("it says %q", said)
	}
}

// The jobs of every drive are seen, each with what becomes of it without its caller: that is in agent.toml, but not of one that stays.
func TestTheHeldOnEveryDrive(t *testing.T) {
	home := t.TempDir()
	config, roots := filepath.Join(home, "agent.toml"), []string{filepath.Join(home, "one"), filepath.Join(home, "two")}
	for i, root := range roots {
		job := fmt.Sprintf("j%d", i+1)
		dir := filepath.Join(root, ".dmc", "shop-"+job)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		more := ""
		if i == 1 {
			more = `,"stays":true,"drive":"e","drive_kind":"hdd"`
		}
		if err := os.WriteFile(filepath.Join(dir, "job.json"), []byte(`{"hold":1,"project":"shop","job":"`+job+`","machine":"win-2","state":"running"`+more+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
		holds(t, dir)
	}
	drives := fmt.Sprintf("[[drive]]\nname = \"d\"\nfolder = %q\n[[drive]]\nname = \"e\"\nfolder = %q\n", roots[0], roots[1])
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Without an answer of the system the lock of a record counts.
	look := held(hold.Options{Home: home, Config: config, Lives: func(string) (bool, bool) { return false, false }}, func(text string) { t.Error(text) })
	s := func(d time.Duration) *int64 { n := int64(d / time.Second); return &n }
	usual := &view.Held{Suspend: s(30 * time.Minute), End: s(24 * time.Hour)}
	for _, c := range []struct {
		text  string
		want  *view.Held
		never bool // so that is the reason also for the one that stays
	}{
		{text: drives, want: usual},
		{text: "job_suspend_after = \"0\"\njob_end_after = \"never\"\n" + drives, want: &view.Held{Suspend: s(0)}},
		{text: "[[drive]\n", want: &view.Held{Suspend: s(0)}}, // a slip: those from before count, for the drives too
		{"job_suspend_after = \"never\"\n" + drives, &view.Held{}, true},
		{text: "", want: usual}, // both have left the list
	} {
		write(c.text)
		list := look()
		if len(list) != 2 || !list[0].Working || !list[1].Working || !reflect.DeepEqual(list[0].Then, c.want) || !reflect.DeepEqual(list[1].Then, &view.Held{Stays: !c.never}) || list[0].Drive != "" || list[1].Drive != "e" || list[1].Kind != "hdd" {
			b, _ := json.Marshal(list)
			t.Errorf("%q: %s", c.text, b)
		}
	}
}

// A seat has a command on a drive that nobody can look at. As long as that works, or nobody knows, the seat is not over, whatever has become of
// the others in it. When the system knows of no such command any more, it keeps the seat no longer.
func TestTheSeatOfWhatCannotBeSeen(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	at := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	for name, out := range map[string]func(t *testing.T, root, dir string){
		"its drive is away":   func(t *testing.T, root, _ string) { os.RemoveAll(root) },
		"its folder is gone":  func(t *testing.T, _, dir string) { os.RemoveAll(filepath.Dir(dir)) },
		"its record is gone":  func(t *testing.T, _, dir string) { os.RemoveAll(dir) },
		"its record is wrong": func(t *testing.T, _, dir string) { os.WriteFile(filepath.Join(dir, "job.json"), []byte("half"), 0o600) },
	} {
		for _, two := range []bool{false, true} { // commands in the seat: the other one was ended by the limit
			for _, seen := range []bool{false, true} { // before that, by the same agent
				home, works, known := t.TempDir(), true, true
				list := ""
				put := func(file, text string) {
					t.Helper()
					if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				begin := func(drive, step string, since time.Duration, state string) (root, dir string) {
					root = filepath.Join(home, drive)
					list += fmt.Sprintf("[[drive]]\nname = %q\nfolder = %q\n", drive, root)
					tail := ""
					if step != "" {
						tail = "-" + step
					}
					put(filepath.Join(home, "jobs", "shop-j7", "where"+tail+".json"), fmt.Sprintf(`{"hold":1,"project":"shop","job":"j7","step":%q,"machine":"win-2","key":"k","made":%q,"drive":{"name":%q,"folder":%q}}`, step, at(-time.Hour), drive, root))
					dir = filepath.Join(root, ".dmc", "shop-j7"+tail)
					put(filepath.Join(dir, "job.json"), fmt.Sprintf(`{"hold":1,"project":"shop","job":"j7","step":%q,"machine":"win-2","key":"k","made":%q,"since":%q,%s}`, step, at(-time.Hour), at(since), state))
					return root, dir
				}
				root, dir := begin("e", "s1", -time.Minute, `"state":"suspended","cut":"`+at(-2*time.Minute)+`"`)
				if two {
					begin("d", "", 0, `"state":"ended","end":{"what":"ended","exit":1,"limit_s":60}`)
				}
				put(filepath.Join(home, "agent.toml"), list)
				look := held(hold.Options{Home: home, Config: filepath.Join(home, "agent.toml"), Lives: func(unit string) (bool, bool) {
					return known && works && unit == "dmc-shop-j7-s1", known
				}}, func(string) {})
				stands := func(what string, work int, over bool) {
					t.Helper()
					s, working := agent.Stand(wire.Watch{ID: "j7", Project: "shop", Machine: "win-2", Started: now.Add(-2 * time.Hour)}, look())
					if len(working) != work || s.Over != over {
						t.Errorf("%s, two commands %v, seen before %v: %s: %d work, over %v; want %d, %v", name, two, seen, what, len(working), s.Over, work, over)
					}
					if work > 0 && s.Suspended.IsZero() == seen {
						t.Errorf("%s, seen before %v: suspended since %v", name, seen, s.Suspended)
					}
					if work > 0 && (s.Held != nil) != seen { // a new agent does not know what becomes of it
						t.Errorf("%s, seen before %v: %s: %+v", name, seen, what, s.Held)
					}
				}
				if seen {
					stands("before", 1, false)
				}
				out(t, root, dir)
				stands("it works", 1, false)
				known = false
				stands("nobody knows", 0, false)
				known = true
				stands("it works after all", 1, false)
				works = false
				stands("it has ended", 0, two)
			}
		}
	}
}
