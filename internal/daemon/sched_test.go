package daemon

import (
	"testing"
	"time"

	"haul/internal/config"
)

func TestFilterSkippedRemovesMarkerOnce(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 15, 30, 0, time.Local)
	job := func(name string) config.Job {
		return config.Job{Name: name, Engine: "rsync", Cron: "* * * * *",
			Dest: config.Dest{Kind: "local", Path: "/tmp"}}
	}
	due := []config.Job{job("a"), job("b"), job("c")}
	fired := Fired{}
	kept, skipped := FilterSkipped(due, map[string]bool{"a": true}, fired, MinuteKey, now)
	if len(kept) != 2 || kept[0].Name != "b" || kept[1].Name != "c" {
		t.Fatalf("kept = %v, want [b c]", kept)
	}
	if len(skipped) != 1 || skipped[0] != "a" {
		t.Fatalf("skipped = %v, want [a]", skipped)
	}
	if !fired[MinuteKey("a", now)] {
		t.Error("skipped job's minute key must be marked fired")
	}
	if fired[MinuteKey("b", now)] || fired[MinuteKey("c", now)] {
		t.Error("kept jobs must not be marked fired by FilterSkipped")
	}

	// Marker consumed: same minute, fired key keeps the job out until minute rollover.
	if _, again := FilterSkipped(due, nil, fired, MinuteKey, now); len(again) != 0 {
		t.Fatalf("skip reported twice in the same minute: %v", again)
	}
	if got := Due(&config.Config{Job: []config.Job{job("a")}}, nil, fired, now); len(got) != 0 {
		t.Fatalf("same-minute rerun: %v", got)
	}
	if got := Due(&config.Config{Job: []config.Job{job("a")}}, nil, fired, now.Add(time.Minute)); len(got) != 1 {
		t.Fatalf("next minute should run normally, got %d jobs", len(got))
	}
}

func TestFilterSkippedIgnoresUnrelatedMarkers(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 15, 0, 0, time.Local)
	due := []config.Job{{Name: "due", Cron: "* * * * *"}}
	kept, skipped := FilterSkipped(due, map[string]bool{"elsewhere": true}, Fired{}, MinuteKey, now)
	if len(kept) != 1 || kept[0].Name != "due" || len(skipped) != 0 {
		t.Fatalf("kept = %v, skipped = %v", kept, skipped)
	}
}
