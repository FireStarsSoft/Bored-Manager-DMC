package view

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

func TestClean(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"plain", "Checkout smoke test, 3 × \"fast\"", "Checkout smoke test, 3 × \"fast\""},
		{"accents of their own", "Tie\u0302\u0301ng Vie\u0323\u0302t", "Tie\u0302\u0301ng Vie\u0323\u0302t"},
		{"white space", "a\nb\r\nc\td\u00a0e\u2028f\u0085g\u3000h", "a b  c d e f g h"},
		{"control", "a\x00b\x07c\x7fd\x08e\u0080f", "abcdef"},
		{"colour", "a\x1b[31;1mred\x1b[0m b", "ared b"},
		{"colour with colons", "\x1b[38:2::1:2:3mx", "x"},
		{"clear the screen", "\x1b[2J\x1b[Hx", "x"},
		{"private mode", "\x1b[?1049hx\x1b[!p", "x"},
		{"title", "a\x1b]0;evil\x07b", "ab"},
		{"link", "\x1b]8;;https://example.com\x1b\\text\x1b]8;;\x1b\\!", "text!"},
		{"clipboard, ended by one character", "a\x1b]52;c;ZXZpbA==\u009cb", "ab"},
		{"device string", "a\x1bPq#0\x1b\\b", "ab"},
		{"title without an end", "a\x1b]0;rest", "a0;rest"},
		{"title that another sequence cuts", "a\x1b]0;b\x1b[31mc", "a0;bc"},
		{"one character for ESC [", "a\u009b31mb", "ab"},
		{"one character for ESC ]", "a\u009d0;evil\x07b", "ab"},
		{"character set", "a\x1b(0b", "ab"},
		{"reset", "a\x1bcb", "ab"},
		{"sequence without an end", "a\x1b[31", "a31"},
		{"two ESC", "a\x1b\x1b[31mb\x1b", "ab"},
		{"a sequence that is made by taking one out", "\x1b\x1b[0m[31mx", "[31mx"},
		{"direction", "a\u202eb\u202cc\u2066d\u2069e\u200ef\u061cg", "abcdefg"},
		{"no width", "a\u200bb\u200dc\ufeffd\u00ade\u2060f\U000e0041g", "abcdefg"},
		{"looks like nothing", "a\u3164b\u034fc\ufe0fd\U000e0100e", "abcde"},
		{"private use", "a\ue0b0b", "ab"},
		{"not UTF-8", "a\xffb\x9bc", "a\ufffdb\ufffdc"},
	} {
		if got := Clean(c.in, 200); got != c.want {
			t.Errorf("%s: %q becomes %q, want %q", c.name, c.in, got, c.want)
		}
	}
	for most, want := range map[int]string{-1: "", 0: "", 1: "…", 3: "Vi…", 4: "Việt"} {
		if got := Clean("Việt", most); got != want {
			t.Errorf("at most %d: %q, want %q", most, got, want)
		}
	}
}

// Only the beginning is looked at, and the end says so even when it is all that was seen of a long text.
func TestCleanOfALongText(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"letters", strings.Repeat("x", 4<<20), strings.Repeat("x", 299) + "…"},
		{"nothing to see, then letters", "ab" + strings.Repeat("\u200b", 1<<20) + "c", "ab…"},
		{"as many as fit, then nothing to see", strings.Repeat("x", 300) + strings.Repeat("\u200b", 1<<20), strings.Repeat("x", 299) + "…"},
		{"cut inside a letter", "ab" + strings.Repeat("\u200b", 300*64/3-1) + "\u0111" + strings.Repeat("x", 100), "ab…"},
		{"no letters at all", strings.Repeat("\x9b", 1<<20), "…"},
	} {
		if got := Clean(c.in, 300); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// It takes no longer than a text of which just a little is not looked at. The best of some counts, since other work takes time away too.
	takes := func(bytes int) time.Duration {
		text, best := strings.Repeat("\x1b]a", bytes/3), time.Hour
		for range 5 {
			start := time.Now()
			Clean(text, 300)
			best = min(best, time.Since(start))
		}
		return best
	}
	if short, long := takes(301*64+64), takes(1<<20); long > 10*short { // it is 54 times as long
		t.Errorf("took %s, and a short one %s", long, short)
	}
}

func TestEscape(t *testing.T) {
	for in, want := range map[string]string{
		"{\n\t\"a\": \"Việt 日本 🚀 \\u001b\"}\r\n": "{\n\t\"a\": \"Việt 日本 🚀 \\u001b\"}\r\n",
		"\"a\x7fb\u009b31mc\u202ed\"":            `"a\u007fb\u009b31mc\u202ed"`,
		"\"\u2028\U000e0041\ufeff\"":             `"\u2028\udb40\udc41\ufeff"`,
		"\"a\x9bb\"":                             "\"a\ufffdb\"",
		"":                                       "",
	} {
		got := string(Escape([]byte(in)))
		if got != want {
			t.Errorf("%q becomes %q, want %q", in, got, want)
		}
	}
	// Who reads the JSON gets the same text, and a second time changes nothing.
	all := ""
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if utf8.ValidRune(r) {
			all += string(r)
		}
		if len(all) < 4<<10 && r < unicode.MaxRune {
			continue
		}
		b, err := json.Marshal(all)
		if err != nil {
			t.Fatal(err)
		}
		out := Escape(b)
		var back string
		if err := json.Unmarshal(out, &back); err != nil || back != all {
			t.Fatalf("%q does not come back: %v", all, err)
		}
		for _, r := range string(out) {
			if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Bidi_Control, unicode.Zl, unicode.Zp) {
				t.Fatalf("%U is left", r)
			}
		}
		if again := Escape(out); string(again) != string(out) {
			t.Fatalf("%q, then %q", out, again)
		}
		all = ""
	}
}

// Whatever comes in, the result cannot steer a terminal, is short enough, and stays the same when it is cleaned again.
func FuzzClean(f *testing.F) {
	f.Add("a\x1b]8;;x\x1b\\b\u009b1m\u202e\xff", 5)
	f.Add("\x1b[\x1b[31mm Việt 日本", 100)
	f.Fuzz(func(t *testing.T, text string, most int) {
		got := Clean(text, most)
		if !utf8.ValidString(got) || utf8.RuneCountInString(got) > max(most, 0) {
			t.Fatalf("%q, at most %d: %q", text, most, got)
		}
		for _, r := range got {
			if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Bidi_Control, unicode.Zl, unicode.Zp) {
				t.Fatalf("%q leaves %U", text, r)
			}
		}
		if again := Clean(got, most); again != got {
			t.Fatalf("%q, then %q", got, again)
		}
	})
}

func TestCells(t *testing.T) {
	for text, want := range map[string]int{
		"": 0, "j142": 4, "Việt": 4, "Vie\u0323\u0302t": 4, "日本語": 6, "한국": 4, "\u1112\u1161\u11ab": 2, "カナ": 4, "ｶﾅ": 2, "，": 2, "🚀 go": 5,
		"✅": 2, "✓": 1, "…": 1, "█▒·": 3, "↑ ↓": 3, "é": 1, "\U00020000": 2, "\ufffd": 1, "\x1b": 0, "ab\u200b": 2,
	} {
		if got := Cells(text); got != want {
			t.Errorf("%q has %d cells, want %d", text, got, want)
		}
	}
	if !slices.IsSortedFunc(wide, func(a, b [2]rune) int { return int(a[1] - b[0]) }) {
		t.Error("the table is not in order, so the search in it can miss")
	}
}

func TestCut(t *testing.T) {
	for _, c := range []struct {
		text  string
		cells int
		want  string
	}{
		{"preflight", 9, "preflight"},
		{"preflight", 8, "preflig…"},
		{"API tests against", 11, "API tests…"}, // no space before the …
		{"日本語", 6, "日本語"},
		{"日本語", 5, "日本…"},
		{"日本語", 4, "日…"}, // half a character does not fit
		{"Vie\u0323\u0302t", 4, "Vie\u0323\u0302t"},
		{"Vie\u0323\u0302t!", 4, "Vie\u0323\u0302…"},
		{"ab", 1, "…"},
		{"a", 1, "a"},
		{"日", 1, "…"},
		{"ab", 0, ""},
		{"ab", -1, ""},
		{"", 5, ""},
	} {
		if got := Cut(c.text, c.cells); got != c.want {
			t.Errorf("Cut(%q, %d) = %q, want %q", c.text, c.cells, got, c.want)
		}
	}
	long := "Test 日本語 🚀 Vie\u0323\u0302t, once more"
	for cells := range Cells(long) + 2 {
		got := Cut(long, cells)
		if Cells(got) > cells || !strings.HasPrefix(long, strings.TrimSuffix(got, "…")) {
			t.Errorf("Cut to %d: %q has %d cells", cells, got, Cells(got))
		}
	}
}
