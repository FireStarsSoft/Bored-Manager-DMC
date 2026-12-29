package speed

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestDay(t *testing.T) {
	const gb = 1_000_000_000
	path := filepath.Join(t.TempDir(), "new", "speed.json")
	text := func() string { b, _ := os.ReadFile(path); return string(b) }
	synctest.Test(t, func(t *testing.T) {
		day := func() string { return time.Now().Format("2006-01-02") }
		reserve := func(limit, want int64) func(int64) {
			t.Helper()
			room, done, err := NewDay(path).Reserve(limit, gb, 1) // each time as after a restart
			if err != nil || room != want || (done == nil) != (want == 0) {
				t.Fatalf("%d, %v, want %d; the file: %s", room, err, want, text())
			}
			return done
		}
		done := reserve(3*gb, gb)
		if got, want := text(), fmt.Sprintf(`{"format":1,"day":"%s","bytes":1000000000}`+"\n", day()); got != want {
			t.Errorf("before anything was measured the file has %s, want %s", got, want)
		}
		done(5_000_000)
		reserve(3*gb, gb) // and it is killed now, so all of it counts
		reserve(3*gb, gb)(400_000_000)
		reserve(3*gb, gb)(gb)
		reserve(3*gb, 595_000_000)(500_000_000)
		reserve(3*gb, 0) // 95 MB are left
		reserve(0, 0)
		reserve(4*gb, gb)(0) // more is allowed now

		time.Sleep(24 * time.Hour)
		late := reserve(gb, gb)
		time.Sleep(24 * time.Hour)
		reserve(3*gb, gb)(7)
		late(500_000_000) // of yesterday
		if got, want := text(), fmt.Sprintf(`{"format":1,"day":"%s","bytes":7}`+"\n", day()); got != want {
			t.Errorf("the file has %s, want %s", got, want)
		}

		// The clock is set forward, and back again. That gives nothing new, and what is used up is so only until the next day.
		write := func(day string, bytes int64) {
			t.Helper()
			if err := os.WriteFile(path, fmt.Appendf(nil, `{"format":1,"day":%q,"bytes":%d}`, day, bytes), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		write("2999-01-01", 3*gb)
		reserve(3*gb, 0)
		reserve(3*gb, 0)
		time.Sleep(24 * time.Hour)
		reserve(3*gb, gb)
		write("2999-01-01", 5*gb/2)
		reserve(3*gb, gb/2)(1)
		if got, want := text(), fmt.Sprintf(`{"format":1,"day":"%s","bytes":2500000001}`+"\n", day()); got != want {
			t.Errorf("the file has %s, want %s", got, want)
		}
		time.Sleep(24 * time.Hour)

		// The first of two ways gets no more than half, and nothing when that is too little.
		for _, c := range []struct{ left, first int64 }{{3 * gb, gb}, {2 * gb, gb}, {gb, gb / 2}, {200_000_000, 100_000_000}, {199_999_999, 0}} {
			write(day(), 5*gb-c.left)
			room, done, err := NewDay(path).Reserve(5*gb, gb, 2)
			if err != nil || room != c.first {
				t.Errorf("%d left: the first way gets %d, %v", c.left, room, err)
			}
			if room > 0 {
				done(room)
				reserve(5*gb, min(gb, c.left-room))
			}
		}
		time.Sleep(24 * time.Hour)

		// A file that cannot be read says nothing, and that is no way around the limit. It is right again the next day.
		for _, bad := range []string{"", "nonsense", `{"format":2,"day":"` + day() + `","bytes":0}`, `{"format":1,"day":"` + day() + `","bytes":-1}`} {
			if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
				t.Fatal(err)
			}
			reserve(3*gb, 0)
			reserve(3*gb, 0)
			time.Sleep(24 * time.Hour)
			reserve(3*gb, gb)(0)
		}
	})
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 2 { // the lock is the other one
		t.Errorf("beside it: %v", left)
	}

	// Where nothing can be written down, nothing is measured.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if room, _, err := NewDay(filepath.Join(file, "speed.json")).Reserve(3*gb, gb, 1); err == nil || room != 0 {
		t.Errorf("%d, %v", room, err)
	}
}
