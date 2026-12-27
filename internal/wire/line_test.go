package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"unicode/utf8"
)

// all reads to the end and returns the lines with the last error. ErrForm counts as a line of its own kind.
func all(r *Reader) (kinds []string, last error) {
	for {
		l, err := r.Next()
		switch err {
		case nil:
			kinds = append(kinds, l.Kind)
		case ErrForm:
			kinds = append(kinds, "?")
		default:
			return kinds, err
		}
	}
}

func TestEveryLineArrives(t *testing.T) {
	file, err := os.ReadFile("testdata/lines.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string]io.Reader{
		"at once": bytes.NewReader(file), "byte by byte": iotest.OneByteReader(bytes.NewReader(file)), "with the end": iotest.DataErrReader(bytes.NewReader(file)),
	} {
		r := NewReader(in, MostAnswer)
		var out bytes.Buffer
		for {
			l, err := r.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			var body any
			if l.Body != nil {
				body = l.Body
			}
			if err := Write(&out, l.Kind, l.N, body); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(out.Bytes(), file) {
			t.Errorf("%s: the lines change on their way", name)
		}
	}
}

// line makes a line of so many bytes, without its end.
func line(size int) string {
	const frame = `{"t":"wait","b":""}`
	return strings.Replace(frame, `""`, `"`+strings.Repeat("x", size-len(frame))+`"`, 1)
}

func TestLongLines(t *testing.T) {
	for _, most := range []int{100, 4095, 4096, 4097, MostCommand, MostReport} {
		if got := len(line(most)); got != most {
			t.Fatalf("the test makes %d bytes, not %d", got, most)
		}
		short := `{"t":"read"}` + "\n"
		kinds, err := all(NewReader(strings.NewReader(short+line(most)+"\n"+short), most))
		if len(kinds) != 3 || err != io.EOF {
			t.Errorf("a line of %d: %v, %v", most, kinds, err)
		}
		r := NewReader(strings.NewReader(short+line(most+1)+"\n"+short), most)
		if kinds, err := all(r); len(kinds) != 1 || err != ErrLong {
			t.Errorf("a line of one more than %d: %v, %v", most, kinds, err)
		}
		if _, err := r.Next(); err != ErrLong {
			t.Errorf("after the long line: %v", err)
		}
		if _, err := NewReader(strings.NewReader(line(most+1)), most).Next(); err != ErrLong {
			t.Errorf("a long line without an end: %v", err)
		}
	}
}

// A list is small on the line and large in memory: "{}," can be a view.Job.
func TestALineWithTooManyItems(t *testing.T) {
	list := func(item string, n int) string {
		return `{"t":"answer","n":7,"b":{"left":[` + strings.TrimSuffix(strings.Repeat(item+",", n), ",") + `]}}`
	}
	short := `{"t":"read"}` + "\n"
	for name, c := range map[string]struct {
		line string
		want error
	}{
		"as many as may be":      {list("{}", MostItems), nil},
		"one more":               {list("{}", MostItems+1), ErrLong},
		"no objects":             {list("0", MostItems+1), ErrLong},
		"in lists of their own":  {list(`{"parts":[{},{}]}`, MostItems/3+1), ErrLong},
		"in lists with one item": {list("[0]", MostItems/2+1), ErrLong},
		"only text":              {`{"t":"answer","b":{"reason":"` + strings.Repeat(`\"[,`, MostItems+1) + `"}}`, nil},
		"only fields":            {`{"t":"answer","b":{"code":0` + strings.Repeat(`,"code":0`, MostItems+1) + `}}`, nil},
	} {
		r := NewReader(strings.NewReader(short+c.line+"\n"+short), MostAnswer)
		r.Next()
		if _, err := r.Next(); err != c.want {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
		if _, err := r.Next(); err != c.want {
			t.Errorf("%s, the next line: %v, want %v", name, err, c.want)
		}
	}
	if _, err := NewReader(strings.NewReader("Hello! "+list("{}", MostItems+1)+"\n"), MostAnswer).First(); err != ErrLong {
		t.Errorf("behind other text: %v", err)
	}
}

func TestTheFirstLine(t *testing.T) {
	const welcome = `{"t":"welcome","n":3,"b":{"t":"x"}}`
	for in, want := range map[string]error{
		welcome: nil, "Welcome! " + welcome: nil, "{ " + welcome: nil, "Welcome!": ErrForm, "": ErrForm, welcome + "x": ErrForm, `{"t":` + welcome: ErrForm,
	} {
		r := NewReader(strings.NewReader(in+"\n"+`{"t":"read"}`+"\n"), 100)
		l, err := r.First()
		if err != want || err == nil && (l.Kind != KindWelcome || l.N != 3 || string(l.Body) != `{"t":"x"}`) {
			t.Errorf("%q: %+v, %v", in, l, err)
		}
		if l, err := r.Next(); err != nil || l.Kind != KindRead {
			t.Errorf("after %q: %+v, %v", in, l, err)
		}
	}
	// Whoever is not a controller has to begin with its message.
	if _, err := NewReader(strings.NewReader("Welcome! "+welcome+"\n"), 100).Next(); err != ErrForm {
		t.Error(err)
	}
}

// The first line says who is there, and what comes after it may already be read.
func TestTheLimitChangesAfterALine(t *testing.T) {
	first := line(50) + "\n"
	for _, size := range []int{100, 101, 9000, 9001} {
		for name, in := range map[string]io.Reader{
			"at once": strings.NewReader(first + line(size) + "\n"), "byte by byte": iotest.OneByteReader(strings.NewReader(first + line(size) + "\n")),
		} {
			for _, most := range []int{100, 9000} {
				r := NewReader(in, 5000)
				if _, err := r.Next(); err != nil {
					t.Fatal(err)
				}
				r.Limit(most)
				var want error
				if size > most {
					want = ErrLong
				}
				if _, err := r.Next(); err != want {
					t.Errorf("a line of %d after the limit became %d, %s: %v, want %v", size, most, name, err, want)
				}
				if size > most {
					break // the rest of in is lost
				}
				in = strings.NewReader(first + line(size) + "\n")
			}
		}
	}
}

// A reader that never gives anything must not hold up its goroutine for ever.
func TestAReaderThatGivesNothing(t *testing.T) {
	if _, err := NewReader(nothing{}, 100).Next(); err != io.ErrNoProgress {
		t.Error(err)
	}
}

type nothing struct{}

func (nothing) Read([]byte) (int, error) { return 0, nil }

// endless gives one byte for ever and counts how many were taken.
type endless struct{ taken int }

func (e *endless) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = 'x'
	}
	e.taken += len(b)
	return len(b), nil
}

func TestALineWithoutEndIsNotHeld(t *testing.T) {
	var in endless
	if _, err := NewReader(&in, MostCommand).Next(); err != ErrLong {
		t.Fatal(err)
	}
	if in.taken > MostCommand+1 {
		t.Errorf("%d bytes were read", in.taken)
	}
}

func TestACutConnection(t *testing.T) {
	const text = `{"t":"hold","n":7,"b":{"id":"j142"}}` + "\n" + `{"t":"leave","n":8,"b":{"id":"đ"}}` + "\n"
	first := strings.Index(text, "\n") + 1
	for at := range len(text) + 1 {
		want, end := []string{"hold", "leave"}, io.EOF
		if at < len(text) {
			want = want[:1]
		}
		if at < first {
			want = nil
		}
		if at != 0 && at != first && at != len(text) {
			end = io.ErrUnexpectedEOF
		}
		kinds, err := all(NewReader(strings.NewReader(text[:at]), 100))
		if strings.Join(kinds, " ") != strings.Join(want, " ") || err != end {
			t.Errorf("cut after %d: %v, %v; want %v, %v", at, kinds, err, want, end)
		}
		broken := errors.New("broken")
		if _, err := all(NewReader(io.MultiReader(strings.NewReader(text[:at]), iotest.ErrReader(broken)), 100)); err != broken {
			t.Errorf("broken after %d: %v", at, err)
		}
	}
}

func TestWhatIsNoMessage(t *testing.T) {
	for in, n := range map[string]int64{
		"": 0, "hello": 0, "{": 0, "null": 0, "[]": 0, `"wait"`: 0, "{}": 0, `{"n":3}`: 3, `{"t":"","n":3}`: 3, `{"n":3,"t":5}`: 3,
		`{"t":"wait","n":"3"}`: 0, `{"t":"wait"} {"t":"wait"}`: 0, "{\"t\":\"wait\",\"b\":\"\xff\"}": 0, "{\"t\":\"wait\"\x00}": 0,
		`{"t":"wait","n":1.5}`: 0, `{"t":"wait","n":99999999999999999999}`: 0,
	} {
		r := NewReader(strings.NewReader(in+"\n"+`{"t":"read","n":4,"more":[1]}`+"\r\n"), 100)
		if l, err := r.Next(); err != ErrForm || l.N != n || l.Kind != "" || l.Body != nil {
			t.Errorf("%q: %+v, %v", in, l, err)
		}
		if l, err := r.Next(); err != nil || l.Kind != KindRead || l.N != 4 {
			t.Errorf("after %q: %+v, %v", in, l, err)
		}
	}
}

func TestABodyStays(t *testing.T) {
	r := NewReader(strings.NewReader(`{"t":"a","b":"first"}`+"\n"+`{"t":"b","b":"other"}`+"\n"), 100)
	a, _ := r.Next()
	if r.Next(); string(a.Body) != `"first"` {
		t.Errorf("the next line has changed it to %s", a.Body)
	}
}

// writes counts the calls and can fail.
type writes struct {
	bytes.Buffer
	calls int
	err   error
}

func (w *writes) Write(b []byte) (int, error) {
	if w.calls++; w.err != nil {
		return 0, w.err
	}
	return w.Buffer.Write(b)
}

func TestWrite(t *testing.T) {
	for want, send := range map[string]func(w io.Writer) error{
		`{"t":"bye","b":{"again":false,"reason":"a\nb"}}` + "\n": func(w io.Writer) error { return Write(w, KindBye, 0, Bye{Reason: "a\nb"}) },
		`{"t":"hold","n":7,"b":{"id":"j142"}}` + "\n":            func(w io.Writer) error { return Write(w, KindHold, 7, &Hold{ID: "j142"}) },
		`{"t":"read","n":1}` + "\n":                              func(w io.Writer) error { return Write(w, KindRead, 1, nil) },
		// Even a body that is laid out over several lines is sent as one.
		`{"t":"answer","n":2,"b":{"code":0,"view":{"format":1}}}` + "\n": func(w io.Writer) error {
			return Write(w, KindAnswer, 2, Answer{View: json.RawMessage("{\n \"format\": 1\n}")})
		},
	} {
		var w writes
		if err := send(&w); err != nil || w.String() != want || w.calls != 1 {
			t.Errorf("%v, in %d calls: %swant %s", err, w.calls, w.String(), want)
		}
	}
	var w writes
	if err := Write(&w, KindRead, 1, make(chan int)); err == nil || w.calls != 0 {
		t.Errorf("a body that is no JSON: %v, %d calls", err, w.calls)
	}
	w.err = errors.New("broken")
	if err := Write(&w, KindRead, 1, nil); err != w.err {
		t.Errorf("a broken connection: %v", err)
	}
}

// The reader gives the same as a plain look at all the bytes at once.
func FuzzReader(f *testing.F) {
	f.Add([]byte(`{"t":"wait","n":2,"b":{"id":"j143"}}`+"\n\n{\n"), 40, true)
	f.Add([]byte(`{"t":"wait"}`+"\n"+`{"t":"read"}`), 11, false)
	f.Fuzz(func(t *testing.T, data []byte, most int, slow bool) {
		if most < 1 || most > 1<<16 {
			return
		}
		var in io.Reader = bytes.NewReader(data)
		if slow {
			in = iotest.HalfReader(in)
		}
		r := NewReader(in, most)
		for rest := data; ; {
			l, err := r.Next()
			raw, after, ended := bytes.Cut(rest, []byte("\n"))
			var want error
			switch {
			case len(raw) > most:
				want = ErrLong
			case !ended && len(raw) > 0:
				want = io.ErrUnexpectedEOF
			case !ended:
				want = io.EOF
			case !message(raw):
				want = ErrForm
			}
			if err != want {
				t.Fatalf("%q, at most %d: %v, want %v", raw, most, err, want)
			}
			if want == nil {
				var out bytes.Buffer
				if err := Write(&out, l.Kind, l.N, l.Body); err != nil || bytes.Count(out.Bytes(), []byte("\n")) != 1 {
					t.Fatalf("%q cannot be written again: %v, %q", raw, err, out.Bytes())
				}
			}
			if want != nil && want != ErrForm {
				return
			}
			rest = after
		}
	})
}

func message(raw []byte) bool {
	var l Line
	return utf8.Valid(raw) && json.Unmarshal(raw, &l) == nil && l.Kind != ""
}
