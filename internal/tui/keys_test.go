package tui

import (
	"slices"
	"testing"
)

func TestParse(t *testing.T) {
	for in, want := range map[string][]Key{
		"\x1b[A\x1b[B": {KeyUp, KeyDown}, "\x1bOA\x1bOB": {KeyUp, KeyDown}, "\x1b[5~\x1b[6~": {KeyPgUp, KeyPgDn}, "\x1b[1;5A": {KeyUp},
		"\r\t+=-_?qQ\x03": {KeyEnter, KeyTab, KeyFaster, KeyFaster, KeySlower, KeySlower, KeyHelp, KeyQuit, KeyQuit, KeyCtrlC},
		"\x1b":            {KeyEsc}, "\x1b\x1b": {KeyEsc, KeyEsc}, "\x1b\x1b[A": {KeyEsc, KeyUp}, "\x1b[Z": {KeyBack}, "\x1b[C\x1b[D\x1bOC\x1bOD": {KeyRight, KeyLeft, KeyRight, KeyLeft},
		"\x1bq": nil, "\x1b5q": {KeyQuit}, "\x1b[15~\x1b[3~\x1b[H": nil, "xyzé": nil, "\x1b[200~": nil, "\x1b[": nil, "": nil,
	} {
		// In one piece, and cut at every byte: the same keys.
		for at := range len(in) + 1 {
			keys, rest := parse([]byte(in[:at]), false)
			more, end := parse(append(slices.Clone(rest), in[at:]...), true)
			if got := append(keys, more...); !slices.Equal(got, want) || len(end) > 0 {
				t.Errorf("%q cut at %d: %q and %q left, want %q", in, at, got, end, want)
			}
		}
	}
	if keys, rest := parse([]byte("q\x1b"), false); len(keys) != 1 || string(rest) != "\x1b" {
		t.Errorf("an ESC that may go on: %q, %q", keys, rest)
	}
	if _, rest := parse([]byte("\x1b["), false); len(rest) != 2 {
		t.Error("the beginning of a sequence is lost")
	}
	if _, rest := parse([]byte("\x1b[1111111111111111111111111111111111111"), false); rest != nil {
		t.Error("a sequence without an end is kept for ever")
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte("\x1b[1;5A\x1b"), true)
	f.Fuzz(func(t *testing.T, in []byte, last bool) {
		if keys, rest := parse(in, last); len(keys) > len(in) || last && rest != nil || len(rest) >= longestKey {
			t.Errorf("%q: %q, %q", in, keys, rest)
		}
	})
}
