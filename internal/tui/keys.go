package tui

import "time"

// escapeTime is how long an ESC waits for more bytes: alone it is the key, else it begins the sequence of another key.
const escapeTime = 50 * time.Millisecond

// longestKey is more than any key sends. A sequence that is still open then is dropped.
const longestKey = 32

// parse takes the keys out of what the terminal sent. rest is the beginning of a sequence that is not complete; with last nothing
// more comes, and an ESC that stands alone is the key. Everything unknown is skipped as a whole, so no part of it counts as a key.
func parse(in []byte, last bool) (keys []Key, rest []byte) {
	for len(in) > 0 {
		if in[0] != 0x1b {
			if k, ok := plain[in[0]]; ok {
				keys = append(keys, k)
			}
			in = in[1:]
			continue
		}
		switch {
		case len(in) == 1:
			if !last {
				return keys, in
			}
			return append(keys, KeyEsc), nil
		case in[1] == 0x1b:
			keys, in = append(keys, KeyEsc), in[1:]
			continue
		case in[1] != '[' && in[1] != 'O': // Alt with a key
			in = in[2:]
			continue
		}
		end := 2
		for end < len(in) && in[end] >= 0x20 && in[end] < 0x40 {
			end++
		}
		if end == len(in) {
			if last || len(in) >= longestKey {
				return keys, nil
			}
			return keys, in
		}
		switch in[end] {
		case 'A':
			keys = append(keys, KeyUp)
		case 'B':
			keys = append(keys, KeyDown)
		case 'C':
			keys = append(keys, KeyRight)
		case 'D':
			keys = append(keys, KeyLeft)
		case 'Z': // Shift and Tab
			keys = append(keys, KeyBack)
		case '~':
			switch in[2] {
			case '5':
				keys = append(keys, KeyPgUp)
			case '6':
				keys = append(keys, KeyPgDn)
			}
		}
		in = in[end+1:]
	}
	return keys, nil
}

// plain are the keys of one byte. + is above = on many keyboards, and - below _.
var plain = map[byte]Key{
	'\r': KeyEnter, '\n': KeyEnter, '\t': KeyTab, '+': KeyFaster, '=': KeyFaster, '-': KeySlower, '_': KeySlower, '?': KeyHelp,
	'q': KeyQuit, 'Q': KeyQuit, 0x03: KeyCtrlC,
}
