package conf

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJobTimes(t *testing.T) {
	usual := DefaultJobTimes()
	for _, c := range []struct {
		text string
		want JobTimes
		err  string
	}{
		{"", usual, ""},
		{"machine_ = 1\n[[drive]]", usual, ""}, // what is wrong elsewhere is not the matter of a job
		{`job_suspend_after = "2h"`, JobTimes{2 * time.Hour, usual.End}, ""},
		{"job_suspend_after = \"0\"\njob_end_after = \"90s\"", JobTimes{0, 90 * time.Second}, ""},
		{"job_suspend_after = \"never\"\njob_end_after = \"never\"", JobTimes{Never, Never}, ""},
		{"job_suspend_after = \"2h\"\njob_end_after = \"0s\"", usual, `job_end_after: "0s" would end a job`},
		{`job_end_after = "24"`, usual, `job_end_after: expected a time such as "30m" or "24h", or "never", found the text "24"`},
		{`job_end_after = 24`, usual, "found the number 24"},
		{`job_suspend_after = "-1m"`, usual, "job_suspend_after: -1m is below zero"},
		{`job_suspend_after = `, usual, "agent.toml"},
	} {
		path := write(t, c.text)
		got, there, err := LoadJobTimes(path)
		if got != c.want || !there || (err == nil) != (c.err == "") || err != nil && !strings.Contains(strings.ReplaceAll(err.Error(), filepath.Base(path), "agent.toml"), c.err) {
			t.Errorf("%s\n%+v, %v, %v", c.text, got, there, err)
		}
	}
	if got, there, err := LoadJobTimes(filepath.Join(t.TempDir(), "agent.toml")); got != usual || there || err != nil {
		t.Errorf("no file: %+v, %v, %v", got, there, err)
	}
}
