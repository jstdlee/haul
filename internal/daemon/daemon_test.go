package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"haul/internal/config"
	"haul/internal/state"
)

// TestDueCronMatches checks the core scheduling rules at the 30s-tick
// granularity (dedup within the minute, history dedup across restarts).
func TestDueCronMatches(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 15, 30, 0, time.Local) // Sat 10:15
	job := func(name, cron string, paused bool) config.Job {
		return config.Job{Name: name, Engine: "rsync", Cron: cron, Paused: paused,
			Dest: config.Dest{Kind: "local", Path: "/tmp"}}
	}
	entry := func(job string, at time.Time, status string) state.Entry {
		return state.Entry{TS: at.UTC().Format(time.RFC3339), Job: job, Status: status}
	}

	cases := []struct {
		name   string
		job    config.Job
		fired  Fired
		last   map[string]state.Entry
		want   bool
	}{
		{"every-minute cron matches", job("a", "* * * * *", false), nil, nil, true},
		{"specific minute matches", job("a", "15 10 * * *", false), nil, nil, true},
		{"wrong hour", job("a", "15 11 * * *", false), nil, nil, false},
		{"wrong minute", job("a", "16 * * * *", false), nil, nil, false},
		{"weekday restricted", job("a", "* * * * mon", false), nil, nil, false},
		{"paused never due", job("a", "* * * * *", true), nil, nil, false},
		{"invalid cron skipped", job("a", "not a cron", false), nil, nil, false},
		{"already fired this minute", job("a", "* * * * *", false),
			Fired{MinuteKey("a", now): true}, nil, false},
		{"history this minute dedups (ok)", job("a", "* * * * *", false), nil,
			map[string]state.Entry{"a": entry("a", now.Add(-10*time.Second), "ok")}, false},
		{"history this minute dedups (failed)", job("a", "* * * * *", false), nil,
			map[string]state.Entry{"a": entry("a", now.Add(-10*time.Second), "failed")}, false},
		{"older history does not dedup", job("a", "* * * * *", false), nil,
			map[string]state.Entry{"a": entry("a", now.Add(-61*time.Second), "ok")}, true},
	}
	for _, c := range cases {
		got := Due(&config.Config{Job: []config.Job{c.job}}, c.last, c.fired, now)
		if (len(got) == 1) != c.want {
			t.Errorf("%s: Due len=%d, want due=%v", c.name, len(got), c.want)
		}
	}
}

// A job that ran the previous minute must fire again on the next tick.
func TestDueRefiresNextMinute(t *testing.T) {
	m1 := time.Date(2026, 12, 5, 10, 15, 0, 0, time.Local)
	m2 := m1.Add(time.Minute)
	j := config.Job{Name: "a", Engine: "rsync", Cron: "* * * * *",
		Dest: config.Dest{Kind: "local", Path: "/tmp"}}
	last := map[string]state.Entry{"a": {TS: m1.UTC().Format(time.RFC3339), Job: "a", Status: "ok"}}
	fired := Fired{MinuteKey("a", m1): true}
	if got := Due(&config.Config{Job: []config.Job{j}}, last, fired, m2); len(got) != 1 {
		t.Errorf("job should be due one minute later, got %d", len(got))
	}
}

func TestHeartbeatRoundtrip(t *testing.T) {
	dir := t.TempDir()
	hb := Heartbeat{PID: os.Getpid(), StartedAt: "2026-12-05T10:00:00Z",
		LastTick: time.Now().UTC().Format(time.RFC3339), Running: []string{"zeta", "alpha"}}
	if err := WriteHeartbeat(dir, hb); err != nil {
		t.Fatalf("WriteHeartbeat: %v", err)
	}
	// nil running list normalizes to []
	if err := WriteHeartbeat(dir, Heartbeat{PID: 1, LastTick: hb.LastTick, StartedAt: hb.StartedAt}); err != nil {
		t.Fatalf("WriteHeartbeat nil: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, HeartbeatName))
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("heartbeat not valid json: %v", err)
	}
	if _, ok := m["running"].([]any); !ok {
		t.Errorf("running missing or not a list: %v", m["running"])
	}

	// live pid + fresh tick → running
	st := ReadStatus(dir, time.Now())
	if !st.Running {
		t.Errorf("status: running = false, want true (pid %d)", hb.PID)
	}
	if st.PID != 1 {
		t.Errorf("pid = %d, want 1", st.PID)
	}

	// stale tick → offline
	stale, _ := os.ReadFile(filepath.Join(dir, HeartbeatName))
	if err := os.WriteFile(filepath.Join(dir, HeartbeatName), stale, 0o600); err != nil {
		t.Fatal(err)
	}
	hb2 := Heartbeat{PID: os.Getpid(), StartedAt: hb.StartedAt,
		LastTick: time.Now().Add(-StaleAfter - time.Minute).UTC().Format(time.RFC3339), Running: []string{}}
	if err := WriteHeartbeat(dir, hb2); err != nil {
		t.Fatal(err)
	}
	if st := ReadStatus(dir, time.Now()); st.Running {
		t.Errorf("stale heartbeat must read as offline")
	}

	// dead pid → offline
	if err := WriteHeartbeat(dir, Heartbeat{PID: -1, StartedAt: hb.StartedAt, LastTick: hb.LastTick}); err != nil {
		t.Fatal(err)
	}
	if st := ReadStatus(dir, time.Now()); st.Running {
		t.Errorf("dead pid must read as offline")
	}

	// no file → offline
	if st := (ReadStatus(filepath.Join(t.TempDir()), time.Now())); st.Running {
		t.Errorf("missing heartbeat must read as offline")
	}
}

func TestDaemonLockSingleInstance(t *testing.T) {
	dir := t.TempDir()
	l1, err := Acquire(dir)
	if err != nil {
		t.Fatalf("first Acquire: %v", err)
	}
	l2, err := Acquire(dir)
	if err == nil {
		l2.Release()
		t.Fatalf("second Acquire should fail with ErrBusy, got %v", err)
	}
	if err != ErrBusy {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
	l1.Release()
	// released: acquiring again works
	l3, err := Acquire(dir)
	if err != nil {
		t.Fatalf("re-Acquire after release: %v", err)
	}
	l3.Release()
}
