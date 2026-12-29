package view

import (
	"math"
	"testing"
	"time"
)

func TestResult(t *testing.T) {
	code := func(n int64) *int64 { return &n }
	for _, c := range []struct {
		cause   string
		started bool
		exit    *int64
		want    string
	}{
		{"released", true, code(0), ResultFinished},
		{"released", true, code(1), ResultFailed},
		{"released", true, code(0xC000013A), ResultFailed},
		{"released", true, nil, ResultReleased},
		{"released", false, nil, ResultReleased},
		{"released", false, code(0), ResultReleased}, // it did no work, so it did not finish any
		{"idle", true, nil, ResultIdle},
		{"never-started", false, nil, ResultNeverStarted},
		{"lost", true, code(0), ResultLost},
		{"expired", false, nil, ResultExpired},
		{"cancelled", false, nil, ResultCancelled},
		{"dropped", true, code(1), ResultDropped},
		{"", true, nil, ""},
		{"a new word", true, code(0), "a new word"},
	} {
		if got := Result(c.cause, c.started, c.exit); got != c.want {
			t.Errorf("Result(%q, %v, %v) = %q, want %q", c.cause, c.started, c.exit, got, c.want)
		}
	}
}

func TestAgo(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Hour: "0 s", 0: "0 s", 8900 * time.Millisecond: "8 s", 59 * time.Second: "59 s", time.Minute: "1 min",
		14*time.Minute + 59*time.Second: "14 min", 59*time.Minute + 59*time.Second: "59 min", time.Hour: "1 h 00",
		125 * time.Minute: "2 h 05", 72*time.Hour + 30*time.Minute: "72 h 30",
	} {
		if got := Ago(d); got != want {
			t.Errorf("Ago(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestLasts(t *testing.T) {
	for want, d := range map[string]time.Duration{"0 s": 0, "0.2 s": 200 * time.Millisecond, "5 s": 5 * time.Second, "90 s": 90 * time.Second, "1 min": time.Minute, "10 min": 10 * time.Minute, "24 h": 24 * time.Hour} {
		if got := Lasts(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}

func TestThreadsAndGiB(t *testing.T) {
	for n, want := range map[int64]string{
		0: "0.0", 7500: "7.5", 8000: "8.0", 5249: "5.2", 5250: "5.3", 9949: "9.9", 9950: "10.0", 999: "1.0",
		-49: "0.0", -50: "-0.1", -1500: "-1.5", -1950: "-2.0", math.MaxInt64: "9223372036854775.8", math.MinInt64: "-9223372036854775.8",
	} {
		if got := Threads(n); got != want {
			t.Errorf("Threads(%d) = %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int64]string{
		0: "0.0", 12 << 30: "12.0", 17716740096: "16.5", 7623566950: "7.1", 1<<30 - 1: "1.0", 1<<30 + 1<<28: "1.3", -3 << 29: "-1.5",
		math.MaxInt64: "8589934592.0", math.MinInt64: "-8589934592.0",
	} {
		if got := GiB(n); got != want {
			t.Errorf("GiB(%d) = %q, want %q", n, got, want)
		}
	}
}
