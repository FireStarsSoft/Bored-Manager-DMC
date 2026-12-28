package pin

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// quiet fails when an error, or how a value is printed, gives away a piece of what is secret.
func quiet(t *testing.T, said, secret string) {
	t.Helper()
	const piece = 8
	for i := 0; i+piece <= len(secret); i++ {
		if strings.Contains(said, secret[i:i+piece]) {
			t.Errorf("%q gives away a piece of the secret", said)
			return
		}
	}
}

func newJoin(t *testing.T, address string) Join {
	t.Helper()
	j, err := NewJoin(address, newKey(t).Fingerprint())
	must(t, err)
	return j
}

func TestJoinCode(t *testing.T) {
	for _, address := range []string{
		"192.0.2.10:7443",
		"dmc.example.net:443",
		"linux-1:7443",
		"[2001:db8::10]:7443",
		strings.Repeat(strings.Repeat("a", 62)+".", 4) + "a:65535", // the longest name that there can be
	} {
		j := newJoin(t, address)
		code := j.Code()
		if !strings.HasPrefix(code, "dmc-join-1.") {
			t.Fatalf("it begins with %q", code[:11])
		}
		for _, text := range []string{
			code,
			" \t" + code + "\r\n",
			`powershell -NoProfile -Command ".\dmc-agent.exe install --join ` + code + ` --jobs AAAAC3NzaC1lZDI1NTE5" }`,
			"./dmc-agent install --join '" + code + "'",
			"./dmc-agent install --join=" + code + ".",
		} {
			got, err := ReadJoin(text)
			if err != nil {
				t.Errorf("%s: %v", strings.ReplaceAll(text, code, "<code>"), err)
			} else if got != j {
				t.Errorf("%s: read as %v, want %v", strings.ReplaceAll(text, code, "<code>"), got, j)
			}
		}
	}

	if a, b := newJoin(t, "linux-1:1"), newJoin(t, "linux-1:1"); a.Secret == b.Secret || a.Secret == (Secret{}) {
		t.Error("the secret is not a new one each time")
	}
}

// The form is written down in codes that are on their way, so it must not change.
func TestTheFormOfACode(t *testing.T) {
	j := Join{Address: "192.0.2.10:7443"}
	for i := range j.Door {
		j.Door[i] = byte(i)
	}
	for i := range j.Secret {
		j.Secret[i] = byte(0xf0 + i)
	}
	const want = "dmc-join-1.MTkyLjAuMi4xMDo3NDQzAAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh_w8fLz9PX29_j5-vv8_f7_Wt9R1g"
	if got := j.Code(); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// So is how a secret goes to the door, and what an agent keeps of it.
func TestTheTextOfASecret(t *testing.T) {
	var s Secret
	for i := range s {
		s[i] = byte(0xf0 + i)
	}
	const text = "8PHy8_T19vf4-fr7_P3-_w"
	if got := s.Text(); got != text {
		t.Errorf("the text is %s, want %s", got, text)
	}
	const hash = "sha256:96053d1a0f5e0b02950c81282738484c5d28c6e250e8ad0315fe1d38cf0473a5"
	if got := s.Hash(); got != hash {
		t.Errorf("the hash is %s, want %s", got, hash)
	}
	if got, err := ParseSecret(text); err != nil || got != s {
		t.Errorf("read back: %t, %v", got == s, err)
	}
	for _, wrong := range []string{"", text[1:], text + "A", text + "=", text[:21] + "x", text[:10] + "\n" + text[10:], text[:21] + "!", strings.Repeat("A", 5000)} {
		_, err := ParseSecret(wrong)
		if err == nil {
			t.Fatalf("%q was taken", wrong)
		}
		quiet(t, err.Error(), text)
	}
}

func TestAWrongCharacter(t *testing.T) {
	// The three addresses leave 0, 1 and 2 bytes at the end of the last group of the base64.
	for _, address := range []string{"192.0.2.1:7443", "192.0.2.10:7443", "192.0.2.100:7443"} {
		code := newJoin(t, address).Code()
		for i := range code {
			for _, c := range "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.!\u00e9 " {
				wrong := code[:i] + string(c) + code[i+1:]
				if wrong == code {
					continue
				}
				_, err := ReadJoin(wrong)
				if err == nil {
					t.Fatalf("%q at %d of %d was not seen", c, i, len(code))
				}
				quiet(t, err.Error(), code[len("dmc-join-1."):])
			}
			if _, err := ReadJoin(code[:i]); err == nil {
				t.Fatalf("a code of %d characters was taken for one of %d", i, len(code))
			}
			if i > 0 && code[i] != code[i-1] {
				if _, err := ReadJoin(code[:i-1] + string(code[i]) + string(code[i-1]) + code[i+1:]); err == nil {
					t.Fatalf("two characters that changed places at %d were not seen", i)
				}
			}
		}
	}
}

func TestNotACodeOfToday(t *testing.T) {
	code := newJoin(t, "192.0.2.10:7443").Code()
	body := code[len("dmc-join-1."):]
	made := func(address string) string { return Join{Address: address}.Code() }
	for _, c := range []struct{ name, text, want string }{
		{"nothing", "", "no join code"},
		{"an install line without one", "./dmc-agent install --jobs AAAAC3NzaC1lZDI1NTE5", "no join code"},
		{"version 2", "dmc-join-2." + body, "this code needs a newer dmc-agent"},
		{"version 12, of another form", "--join dmc-join-12.~", "this code needs a newer dmc-agent"},
		{"version 2, very long", "dmc-join-2." + strings.Repeat("A", 5000), "this code needs a newer dmc-agent"},
		{"no version", "dmc-join-." + body, "wrong or is missing"},
		{"only the beginning", "dmc-join-1.", "wrong or is missing"},
		{"something behind it", code + "A", "wrong or is missing"},
		{"too long", "dmc-join-1." + strings.Repeat("A", 1<<20), "too long"},
		{"no address", made(""), "address"},
		{"an address without a port", made("192.0.2.10"), "address"},
		{"a line break in the address", made("linux-1\n:7443"), "address"},
	} {
		_, err := ReadJoin(c.text)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want something with %q", c.name, err, c.want)
			continue
		}
		quiet(t, err.Error(), body)
	}
}

func TestAddressOfADoor(t *testing.T) {
	for _, a := range []string{
		"", ":7443", "192.0.2.10", "192.0.2.10:", "192.0.2.10:0", "192.0.2.10:65536", "192.0.2.10:07443", "192.0.2.10:+7443", "192.0.2.10:https",
		"192.0.2.300:7443", "192.0.2:7443", "0.0.0.0:7443", "[::]:7443", "2001:db8::10:7443", "[2001:db8::10]", "[fe80::1%eth0]:7443", "[linux-1]:7443",
		"linux 1:7443", "linux-1..example:7443", ".linux-1:7443", "-linux:7443", "linux-:7443", "caf\u00e9:7443", "linux-1/x:7443", "user@linux-1:7443",
		strings.Repeat("a", 64) + ":7443", strings.Repeat("a.", 127) + "a:7443",
	} {
		if _, err := NewJoin(a, Fingerprint{}); err == nil {
			t.Errorf("%q was taken for an address", a)
		}
	}
}

// Somebody will print one while looking for a fault.
func TestASecretIsNotPrinted(t *testing.T) {
	j, k := newJoin(t, "192.0.2.10:7443"), newKey(t)
	for _, form := range []string{"%v", "%+v", "%#v", "%s", "%x", "%q", "%d"} {
		for _, v := range []any{j, &j, j.Secret, &j.Secret, k, &k, struct{ K Key }{k}} {
			said := fmt.Sprintf(form, v)
			for _, secret := range [][]byte{j.Secret[:], k.secret.Seed()} {
				half := secret[:8]
				for _, as := range []string{fmt.Sprintf("%x", half), fmt.Sprintf("%X", half), strings.Trim(fmt.Sprint(half), "[]"),
					strings.TrimSuffix(strings.TrimPrefix(fmt.Sprintf("%#v", half), "[]byte{"), "}"), string(half), base64.RawURLEncoding.EncodeToString(half)[:10]} {
					if strings.Contains(said, as) {
						t.Errorf("%s of %T gives a secret away", form, v)
					}
				}
			}
		}
	}
}

// Nor does it get into JSON as part of something else.
func TestASecretIsNotInJSON(t *testing.T) {
	j := newJoin(t, "192.0.2.10:7443")
	for _, v := range []any{j, &j, j.Secret, &j.Secret, map[string]any{"join": j}} {
		if b, err := json.Marshal(v); err == nil {
			t.Errorf("%T became %d bytes of JSON", v, len(b))
		} else if strings.Contains(err.Error(), strings.Trim(fmt.Sprint(j.Secret[:4]), "[]")) {
			t.Errorf("the error for %T gives the secret away", v)
		}
	}
	if b, err := json.Marshal(struct{ K Key }{newKey(t)}); err != nil || string(b) != `{"K":{}}` {
		t.Errorf("a key: %d bytes, %v", len(b), err)
	}
}
