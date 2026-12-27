// Package golden holds the test that a stored or sent form stays as it is. Only tests import it.
package golden

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// File reads a file with one JSON value, however it is laid out.
func File(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Lines reads a file with one JSON value on each line.
func Lines(t *testing.T, path string) [][]byte {
	t.Helper()
	return bytes.Split(bytes.TrimSpace(File(t, path)), []byte("\n"))
}

// Trip reads data into v, which is a pointer, and writes it again. The result must be the same, and data must have no field
// that v does not know.
func Trip(t *testing.T, data []byte, v any) {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		t.Fatalf("%T: %v", v, err)
	}
	var want bytes.Buffer
	if err := json.Compact(&want, data); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want.Bytes()) {
		at := 0
		for at < len(got) && at < want.Len() && got[at] == want.Bytes()[at] {
			at++
		}
		from := max(0, at-60)
		t.Errorf("%T changes on its way, at byte %d:\n got %.120s\nwant %.120s", v, at, got[from:], want.Bytes()[from:])
	}
}

// Full fails for each field that has no value in any of the values and what they hold: what the files leave out is not guarded by
// them. It looks only at types from the package of the first value.
func Full(t *testing.T, values ...any) {
	t.Helper()
	home := reflect.Indirect(reflect.ValueOf(values[0])).Type().PkgPath()
	set, order := map[string]bool{}, []string{}
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer, reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Slice, reflect.Array:
			for i := range v.Len() {
				walk(v.Index(i))
			}
		case reflect.Map:
			for _, k := range v.MapKeys() {
				walk(v.MapIndex(k))
			}
		case reflect.Struct:
			if v.Type() == reflect.TypeFor[time.Time]() {
				return
			}
			for i := range v.NumField() {
				f := v.Type().Field(i)
				name := fmt.Sprintf("%s.%s", v.Type(), f.Name)
				if _, known := set[name]; !known && v.Type().PkgPath() == home {
					set[name], order = false, append(order, name)
				}
				if !v.Field(i).IsZero() {
					set[name] = true
				}
				walk(v.Field(i))
			}
		}
	}
	for _, v := range values {
		walk(reflect.ValueOf(v))
	}
	var missing []string
	for _, name := range order {
		if !set[name] {
			missing = append(missing, name)
		}
	}
	if missing != nil {
		t.Errorf("no file has a value for: %s", strings.Join(missing, ", "))
	}
}
