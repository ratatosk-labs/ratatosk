package scheduler

import (
	"strings"
	"testing"
	"time"
)

// A job whose last run is stored waits out the rest of its interval after a
// restart, instead of running again Delay after every start.
func TestFirstWait(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	day, delay := 24*time.Hour, 30*time.Minute
	for _, c := range []struct {
		last time.Time
		want time.Duration
	}{
		{time.Time{}, delay},                             // never ran
		{now.Add(-time.Hour), 23 * time.Hour},            // ran an hour ago
		{now.Add(-23*time.Hour - 50*time.Minute), delay}, // due within the delay
		{now.Add(-48 * time.Hour), delay},                // overdue
		{now.Add(time.Hour), delay},                      // clock went back: not a day longer
	} {
		if got := firstWait(c.last, now, day, delay); got != c.want {
			t.Errorf("last %v: wait %v, want %v", c.last, got, c.want)
		}
	}
}

// A panic in background work is an error, not a crash.
func TestSafely(t *testing.T) {
	err := Safely(func() error { panic("boom") })
	if err == nil || !strings.Contains(err.Error(), "internal error") {
		t.Errorf("err %v", err)
	}
}

func TestJobFolder(t *testing.T) {
	for _, c := range []struct {
		dir, title string
		want       bool
	}{
		{"/dl/complete/Show.S01E01-GRP", "Show.S01E01-GRP", true},
		{"/dl/complete/tv", "", false}, // a category folder, no job name
		{"/dl", "dl", false},
		{"/other/Show.S01E01-GRP", "Show.S01E01-GRP", false},
		{"/dl/complete/Other", "Show", false},
		{"/dl/complete/tv", "t", false},                             // a longer word is another folder
		{"/dl/complete/Show.S01E01-GRP.1", "Show.S01E01-GRP", true}, // a duplicate job
		{"/dl/Show.S01E01-GRP.mkv", "Show.S01E01-GRP", true},
	} {
		if got := jobFolder("/dl", c.dir, c.title); got != c.want {
			t.Errorf("%q %q: %v", c.dir, c.title, got)
		}
	}
}
