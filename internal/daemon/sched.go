// Package daemon holds the scheduler's pure logic: due-job computation
// against the 5-field cron parser, the heartbeat/status file, and the
// single-instance flock. The tick loop itself lives in cmd/haul.
package daemon

import (
	"time"

	"haul/internal/config"
	"haul/internal/cron"
	"haul/internal/state"
)

// Fired tracks which job/minute combinations already fired during this
// daemon lifetime. Keys are MinuteKey(job, now).
type Fired map[string]bool

// FilterSkipped removes armed jobs from due, marks their minute key as fired
// (so later ticks in the same minute do not run them), and returns their
// names for marker consumption. Markers for jobs not in due are untouched.
func FilterSkipped(due []config.Job, skip map[string]bool, fired Fired, minuteKey func(string, time.Time) string, now time.Time) (kept []config.Job, skipped []string) {
	for _, j := range due {
		if !skip[j.Name] {
			kept = append(kept, j)
			continue
		}
		if fired != nil {
			fired[minuteKey(j.Name, now)] = true
		}
		skipped = append(skipped, j.Name)
	}
	return kept, skipped
}

// MinuteKey is the dedup key for one job/minute.
func MinuteKey(job string, t time.Time) string {
	return job + "@" + t.UTC().Truncate(time.Minute).Format("2006-01-02T15:04Z")
}

// Due returns the jobs that should run at now: not paused, cron matches
// the current minute, not already fired for this minute during this
// daemon lifetime, and — across daemon restarts — no history entry (any
// status) recorded at or after the start of this minute.
func Due(cfg *config.Config, last map[string]state.Entry, fired Fired, now time.Time) []config.Job {
	if cfg == nil {
		return nil
	}
	minuteStart := now.Truncate(time.Minute)
	var out []config.Job
	for _, j := range cfg.Job {
		if j.Paused {
			continue
		}
		if fired != nil && fired[MinuteKey(j.Name, now)] {
			continue
		}
		if e, ok := last[j.Name]; ok {
			if t, err := time.Parse(time.RFC3339, e.TS); err == nil && !t.Before(minuteStart) {
				continue // already ran for this minute (e.g. daemon restarted)
			}
		}
		s, err := cron.Parse(j.Cron)
		if err != nil {
			continue // invalid cron: validate would flag it; skip silently
		}
		if !s.Matches(now) {
			continue
		}
		out = append(out, j)
	}
	return out
}
