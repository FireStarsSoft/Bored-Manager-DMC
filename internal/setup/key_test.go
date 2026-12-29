package setup

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// What stands beside the key is of somebody else: also its comment, which a terminal must not obey.
func TestTheOtherKeysOfAFile(t *testing.T) {
	k, a, b, c, d := publicKey(t, 1), publicKey(t, 2), publicKey(t, 3), publicKey(t, 4), publicKey(t, 5)
	of := func(k PublicKey, options, comment string) string { return options + k.kind + " " + k.text + comment }
	own := of(k, `restrict,command="a ssh-ed25519 b" `, " dmc-jobs")
	file := strings.Join([]string{"# ssh-ed25519 a comment", "", own,
		of(a, "", " anna@win-1"), "  " + of(a, "", " anna@win-1") + "\r",
		of(b, `from="192.0.2.1",command="echo \"x y\" z" `, " \x1b[2J\x1b]0;gone\a\u202eanna   smith "),
		of(c, "", ""), "\t" + strings.Replace(of(d, "cert-authority ", " all"), " ssh-", "\tssh-", 1), "ssh-new ???"}, "\n")
	list, rest := k.others([]byte(file))
	want := []string{a.Fingerprint() + ` "anna@win-1"`, a.Fingerprint() + ` "anna@win-1", again in line 5`, b.Fingerprint() + ` "anna   smith"`, c.Fingerprint() + " without a comment",
		d.Fingerprint() + ` "all", and every key that it has signed`, `line 9, which cannot be read here: "ssh-new ???"`}
	if !slices.Equal(list, want) {
		t.Errorf("they are\n%s\nand not\n%s", strings.Join(list, "\n"), strings.Join(want, "\n"))
	}
	if string(rest) != "# ssh-ed25519 a comment\n\n"+own+"\n" {
		t.Errorf("without them the file is %q", rest)
	}
	if list, rest := k.others([]byte(k.line())); len(list) > 0 || string(rest) != k.line() || len(already(list)) > 0 {
		t.Errorf("a file with only the key has %q", list)
	}

	var many []string
	for n := range 12 {
		many = append(many, fmt.Sprint(n))
	}
	if got := shown(many, mostOthers); len(got) != 11 || got[9] != "  9" || got[10] != "  and 2 more" {
		t.Errorf("of twelve it shows %q", got)
	}
	if count(many) != "12 other keys" || count(many[:1]) != "1 other key" {
		t.Errorf("it says %q and %q", count(many), count(many[:1]))
	}
}

// The server of Windows passes over the mark that an editor can put before the first line: that was tried. Elsewhere such a line does not count.
func TestAByteOrderMark(t *testing.T) {
	const mark = "\ufeff"
	k, a := publicKey(t, 1), publicKey(t, 2)
	if in := k.in([]byte(mark + k.line())); in != onWindows() {
		t.Errorf("behind the mark the key counts: %v", in)
	}
	key := func(a PublicKey) string { return a.Fingerprint() + ` "dmc-jobs"` }
	spoilt := func(n int, a PublicKey) string {
		return fmt.Sprintf(`line %d, which cannot be read because of the byte order mark before it: "%s…"`, n, (a.kind + " " + a.text)[:mostComment-1])
	}
	for _, c := range []struct {
		file             string
		windows, another []string
		stays            string
	}{
		{mark + a.line() + k.line(), []string{key(a)}, []string{spoilt(1, a)}, k.line()},
		{mark + "# a note\n" + k.line(), nil, nil, mark + "# a note\n" + k.line()},
		{k.line() + mark + a.line(), []string{spoilt(2, a)}, []string{spoilt(2, a)}, k.line()},
		{mark + k.line() + a.line(), []string{key(a)}, []string{spoilt(1, k), key(a)}, map[bool]string{true: mark + k.line()}[onWindows()]},
	} {
		want := map[bool][]string{true: c.windows, false: c.another}[onWindows()]
		if list, rest := k.others([]byte(c.file)); !slices.Equal(list, want) || string(rest) != c.stays {
			t.Errorf("of %q it says %q and leaves %q", c.file, list, rest)
		}
	}
}
