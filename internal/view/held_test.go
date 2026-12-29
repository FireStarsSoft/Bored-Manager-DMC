package view

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestApart(t *testing.T) {
	at := time.FixedZone("", 7*3600)
	now := time.Date(2026, 12, 31, 14, 22, 0, 0, at)
	of := func(d time.Duration) time.Time { return now.Add(d).UTC() }
	const h, m = time.Hour, time.Minute
	for want, j := range map[string]Job{
		"": {Sign: of(-m)},
		"suspended since 14:05, ends 14:05 tomorrow, nobody is connected to it": {Cut: of(-47 * m), Suspended: of(-17 * m), Ends: of(24*h - 17*m)},
		"suspended since 14:05, nobody is connected to it":                      {Suspended: of(-17 * m)},
		"suspended since 16:22 on 30/12, ends 16:22, nobody is connected to it": {Suspended: of(-22 * h), Ends: of(2 * h)},
		"suspended since 14:05, ends 14:05 on 02/01, nobody is connected to it": {Suspended: of(-17 * m), Ends: of(48*h - 17*m)},
		"cut off at 14:12, suspends 14:42":                                      {Cut: of(-10 * m), Suspends: of(20 * m)},
		"cut off at 14:12, suspends 00:12 tomorrow":                             {Cut: of(-10 * m), Suspends: of(9*h + 50*m)},
		"cut off at 14:12 on 30/12, runs on":                                    {Cut: of(-24*h - 10*m)},
	} {
		if got := j.Apart(now.UTC(), at); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestLater(t *testing.T) {
	for _, one := range []*Held{{}, {Stays: true}} { // the reason goes with it, whichever of the two has it
		two := &Held{Stays: true}
		if a, b := one.Later(two), two.Later(one); a.Suspend != nil || !a.Stays || !b.Stays {
			t.Errorf("%+v, %+v", a, b)
		}
	}
	s := func(suspend, end int64) *Held {
		h := &Held{}
		if suspend >= 0 {
			h.Suspend = &suspend
		}
		if end >= 0 {
			h.End = &end
		}
		return h
	}
	for _, c := range []struct{ one, two, want *Held }{
		{nil, nil, nil},
		{nil, s(1, 2), s(1, 2)},
		{s(1800, 86400), s(60, 90000), s(1800, 90000)},
		{s(1800, 86400), s(-1, -1), s(-1, -1)},
		{s(1800, 86400), s(0, -1), s(1800, -1)},
	} {
		for _, got := range []*Held{c.one.Later(c.two), c.two.Later(c.one)} {
			if !reflect.DeepEqual(got, c.want) {
				a, _ := json.Marshal(got)
				b, _ := json.Marshal(c.want)
				t.Errorf("%s, want %s", a, b)
			}
		}
	}
}
