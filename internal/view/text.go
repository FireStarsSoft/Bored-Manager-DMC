package view

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// escapes are the sequences that a terminal takes as an order: ESC [ and what belongs to it; the strings that set a title or a
// link, up to their end; and ESC with one more character. Each also begins with a single character from U+0080 to U+009F. A string
// without an end only loses its beginning: the rest is harmless text.
var escapes = regexp.MustCompile(`(?:\x1b\[|\x{9b})[0-?]*[ -/]*[@-~]` +
	`|(?:\x1b[\]PX^_]|[\x{90}\x{98}\x{9d}-\x{9f}])[^\x00-\x1f\x7f-\x{9f}]*(?:\x07|\x1b\\|\x{9c})` +
	`|\x1b[ -/]*[0-~]`)

// Clean makes text from somewhere else fit for one line of a terminal: without control, format and bidirectional characters, escape
// sequences and characters of unknown width. Every kind of white space becomes a space. A text of more than most characters is
// cut and ends with "…", which counts too. So does one of more than 64 times as many bytes: only its beginning is looked at.
func Clean(text string, most int) string {
	if most <= 0 {
		return ""
	}
	cut := len(text)/64 > most
	if cut {
		end := 64 * most
		for end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
		text = text[:end]
	}
	if strings.ContainsFunc(text, unicode.IsControl) {
		text = escapes.ReplaceAllString(text, "")
	}
	var out []rune
	for _, r := range text { // a byte that is not UTF-8 comes as U+FFFD
		switch {
		case unicode.IsSpace(r):
			r = ' '
		case !unicode.IsPrint(r) || unicode.In(r, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point):
			continue
		}
		if len(out) == most {
			cut = true
			break
		}
		out = append(out, r)
	}
	if cut {
		out = append(out[:min(len(out), most-1)], '…')
	}
	return string(out)
}

// Escape makes a line of JSON fit for a terminal without changing what it says: the control, format and bidirectional characters
// that JSON lets stand in a string become \uXXXX. It is for --json, where [Clean] would take something away. Those below U+0020 are
// escaped in every JSON; between the values they are only white space, and stay.
func Escape(line []byte) []byte {
	var out []byte
	for _, r := range string(line) {
		if r < 0x7f || !unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			out = utf8.AppendRune(out, r)
			continue
		}
		for _, u := range utf16.AppendRune(nil, r) {
			out = fmt.Appendf(out, `\u%04x`, u)
		}
	}
	return out
}

// Cells is the width of a clean text in a terminal.
func Cells(text string) int {
	n := 0
	for _, r := range text {
		n += width(r)
	}
	return n
}

// Cut returns the text when it fits in so many cells, else its beginning and "…".
func Cut(text string, cells int) string {
	if cells <= 0 {
		return ""
	}
	n, end := 0, -1 // end: where the text stops when it is cut; accents behind the last letter stay with it
	for i, r := range text {
		if n += width(r); n > cells-1 && end < 0 {
			end = i
		}
		if n > cells {
			return strings.TrimRight(text[:end], " ") + "…"
		}
	}
	return text
}

func width(r rune) int {
	switch {
	case r < 0x20 || r >= 0x7f && r < 0xa0:
		return 0
	case r < 0x300:
		return 1
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) || r >= 0x1160 && r <= 0x11ff || r >= 0xd7b0 && r <= 0xd7ff:
		return 0 // it joins the letter before it, also as a part of a Korean one
	}
	_, found := slices.BinarySearchFunc(wide, r, func(w [2]rune, r rune) int {
		if r < w[0] {
			return 1
		} else if r > w[1] {
			return -1
		}
		return 0
	})
	if found {
		return 2
	}
	return 1
}

// wide are the characters that take two cells: Chinese, Japanese, Korean and emoji. From the property East_Asian_Width of Unicode,
// W and F, with small gaps closed where no character is.
var wide = [][2]rune{
	{0x1100, 0x115f}, {0x231a, 0x231b}, {0x2329, 0x232a}, {0x23e9, 0x23ec}, {0x23f0, 0x23f0}, {0x23f3, 0x23f3}, {0x25fd, 0x25fe}, {0x2614, 0x2615},
	{0x2630, 0x2637}, {0x2648, 0x2653}, {0x267f, 0x267f}, {0x268a, 0x268f}, {0x2693, 0x2693}, {0x26a1, 0x26a1}, {0x26aa, 0x26ab}, {0x26bd, 0x26be},
	{0x26c4, 0x26c5}, {0x26ce, 0x26ce}, {0x26d4, 0x26d4}, {0x26ea, 0x26ea}, {0x26f2, 0x26f3}, {0x26f5, 0x26f5}, {0x26fa, 0x26fa}, {0x26fd, 0x26fd},
	{0x2705, 0x2705}, {0x270a, 0x270b}, {0x2728, 0x2728}, {0x274c, 0x274c}, {0x274e, 0x274e}, {0x2753, 0x2755}, {0x2757, 0x2757}, {0x2795, 0x2797},
	{0x27b0, 0x27b0}, {0x27bf, 0x27bf}, {0x2b1b, 0x2b1c}, {0x2b50, 0x2b50}, {0x2b55, 0x2b55}, {0x2e80, 0x303e}, {0x3041, 0x3247}, {0x3250, 0xa4c6},
	{0xa960, 0xa97c}, {0xac00, 0xd7a3}, {0xf900, 0xfad9}, {0xfe10, 0xfe19}, {0xfe30, 0xfe6b}, {0xff01, 0xff60}, {0xffe0, 0xffe6}, {0x16fe0, 0x1b2fb},
	{0x1d300, 0x1d376}, {0x1f004, 0x1f004}, {0x1f0cf, 0x1f0cf}, {0x1f18e, 0x1f18e}, {0x1f191, 0x1f19a}, {0x1f200, 0x1f320}, {0x1f32d, 0x1f335}, {0x1f337, 0x1f37c},
	{0x1f37e, 0x1f393}, {0x1f3a0, 0x1f3ca}, {0x1f3cf, 0x1f3d3}, {0x1f3e0, 0x1f3f0}, {0x1f3f4, 0x1f3f4}, {0x1f3f8, 0x1f43e}, {0x1f440, 0x1f440}, {0x1f442, 0x1f4fc},
	{0x1f4ff, 0x1f53d}, {0x1f54b, 0x1f54e}, {0x1f550, 0x1f567}, {0x1f57a, 0x1f57a}, {0x1f595, 0x1f596}, {0x1f5a4, 0x1f5a4}, {0x1f5fb, 0x1f64f}, {0x1f680, 0x1f6c5},
	{0x1f6cc, 0x1f6cc}, {0x1f6d0, 0x1f6d2}, {0x1f6d5, 0x1f6df}, {0x1f6eb, 0x1f6ec}, {0x1f6f4, 0x1f6fc}, {0x1f7e0, 0x1f7f0}, {0x1f90c, 0x1f93a}, {0x1f93c, 0x1f945},
	{0x1f947, 0x1f9ff}, {0x1fa70, 0x1faf8}, {0x20000, 0x323af},
}
