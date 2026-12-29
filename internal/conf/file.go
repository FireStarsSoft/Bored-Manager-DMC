package conf

import (
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// file is one file while it is read. It keeps the first error; what is read after that is not used. Files that are read together share
// it, so that a mistake in one is told and not what follows from it in another.
//
// The values are taken from it one by one and not decoded into a struct: that would lose the order of the tables, take Kind for kind,
// read beat = 30 as 30 nanoseconds, and name types of Go in its errors.
type file struct {
	path string
	keys []toml.Key // as they come in the file
	err  *error
}

// table is one table of the file.
type table struct {
	file   *file
	key    toml.Key // empty: the file itself
	values map[string]any
}

// singleQuotes is for whoever has written "D:\dmc-jobs": in double quotes a \ begins another character.
const singleQuotes = `Write a path of Windows in single quotes, such as 'D:\dmc-jobs'`

func open(path string) (table, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return table{}, err // it names the path
	}
	return parse(path, data)
}

// parse is open for a text that is already here. path is only for what is said about it.
func parse(path string, data []byte) (table, error) {
	t := table{file: &file{path: path, err: new(error)}}
	meta, err := toml.Decode(string(data), &t.values)
	if err != nil {
		err = fmt.Errorf("%s: %w", path, err) // it names the line
		if text := err.Error(); strings.Contains(text, "invalid escape") || strings.Contains(text, "hexadecimal digits after") {
			err = fmt.Errorf("%w. "+singleQuotes, err)
		}
		return table{}, err
	}
	t.file.keys = meta.Keys()
	return t, nil
}

// at is the full name of a key in the table.
func (t table) at(name string) toml.Key { return append(slices.Clone(t.key), name) }

func (t table) fail(name, format string, args ...any) {
	if *t.file.err == nil {
		*t.file.err = fmt.Errorf("%s: %s: %s", t.file.path, t.at(name), fmt.Sprintf(format, args...))
	}
}

func (t table) wrong(name, want string) {
	t.fail(name, "expected %s, found %s", want, describe(t.values[name]))
}

func describe(v any) string {
	switch v := v.(type) {
	case string:
		return fmt.Sprintf("the text %q", v)
	case int64, float64:
		return fmt.Sprintf("the number %v", v)
	case bool:
		return fmt.Sprint(v)
	case []any:
		return "a list"
	case map[string]any:
		return "a table"
	case []map[string]any:
		return "a list of tables"
	}
	return "a date or time"
}

// names returns the keys of the table in the order of the file. A table such as [node.win-1] has no line of its own for node, so the
// longer keys count too.
func (t table) names() []string {
	var names []string
	n := len(t.key)
	for _, k := range t.file.keys {
		if len(k) > n && slices.Equal(k[:n], t.key) && !slices.Contains(names, k[n]) {
			names = append(names, k[n])
		}
	}
	return names
}

// only refuses every key that is not in the list. It comes before the values are read: a misspelt key is not a missing one.
func (t table) only(known ...string) {
	for _, name := range t.names() {
		if slices.Contains(known, name) {
			continue
		}
		if right := Near(name, known); right != "" {
			t.fail(name, "unknown key; did you mean %s?", right)
		} else {
			t.fail(name, "unknown key")
		}
	}
}

// Near returns the known key that was probably meant, or nothing. The commands use it for their flags too.
func Near(name string, known []string) string {
	name = strings.ToLower(name)
	best, least := "", max(1, len(name)/2)+1
	for _, k := range known {
		if d := distance(name, k); d < least {
			best, least = k, d
		}
	}
	if best == "" && len(name) > 2 {
		for _, k := range known {
			if strings.Contains(k, name) { // disk for min_disk_gib
				return k
			}
		}
	}
	return best
}

// distance counts the letters to add, remove or change between two words.
func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		before := row[0]
		row[0] = i + 1
		for j := range len(b) {
			d := before
			if a[i] != b[j] {
				d = min(before, row[j], row[j+1]) + 1
			}
			before, row[j+1] = row[j+1], d
		}
	}
	return row[len(b)]
}

func (t table) has(name string) bool { _, ok := t.values[name]; return ok }

// table returns the table under this one. When it is not there, it is empty.
func (t table) table(name string) table {
	sub := table{file: t.file, key: t.at(name)}
	if t.has(name) {
		var ok bool
		if sub.values, ok = t.values[name].(map[string]any); !ok {
			t.wrong(name, "a table")
		}
	}
	return sub
}

func (t table) text(name string) string {
	s, ok := t.values[name].(string)
	if !ok && t.has(name) {
		t.wrong(name, "text in quotes")
	}
	return s
}

// yes reads true or false. Without the key it is false.
func (t table) yes(name string) bool {
	if !t.has(name) {
		return false
	}
	v, ok := t.values[name].(bool)
	if !ok {
		t.wrong(name, "true or false")
	}
	return v
}

func (t table) texts(name string) []string {
	if !t.has(name) {
		return nil
	}
	list, ok := t.values[name].([]any)
	if !ok {
		t.wrong(name, "a list of texts")
	}
	var texts []string
	for _, v := range list {
		s, ok := v.(string)
		if !ok {
			t.fail(name, "expected only texts in the list, found %s", describe(v))
		}
		texts = append(texts, s)
	}
	return texts
}

// number returns a number from zero on, with or without a fraction.
func (t table) number(name string) float64 {
	var n float64
	switch v := t.values[name].(type) {
	case int64:
		n = float64(v)
	case float64:
		n = v
	default:
		if t.has(name) {
			t.wrong(name, "a number")
		}
	}
	if !(n >= 0 && n <= 1e6) { // also for nan; more than any computer has, and far from what an int64 of bytes can hold
		t.fail(name, "expected a number from 0 to a million, found %v", n)
		return 0
	}
	return n
}

// amount is a number of threads or GiB, in the unit of package sched.
func (t table) amount(name string, unit int64) int64 {
	return int64(math.Round(t.number(name) * float64(unit)))
}

// duration changes d only when the key is there.
func (t table) duration(name string, d *time.Duration) {
	if !t.has(name) {
		return
	}
	s, _ := t.values[name].(string)
	v, err := time.ParseDuration(s)
	switch {
	case err != nil:
		t.wrong(name, `a time such as "90s", "5m" or "24h"`)
	case v <= 0:
		t.fail(name, "%s is not above zero", s)
	}
	*d = v
}
