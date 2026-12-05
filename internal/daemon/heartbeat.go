package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"syscall"
	"time"
)

// HeartbeatName is the heartbeat file inside the state dir.
const HeartbeatName = "daemon.json"

// Heartbeat is what the running daemon rewrites on every tick.
type Heartbeat struct {
	PID       int      `json:"pid"`
	StartedAt string   `json:"started_at"`
	LastTick  string   `json:"last_tick"`
	Running   []string `json:"running"`
}

// WriteHeartbeat atomically writes state/daemon.json (0600).
func WriteHeartbeat(dir string, hb Heartbeat) error {
	if hb.Running == nil {
		hb.Running = []string{}
	}
	data, err := json.MarshalIndent(hb, "", "  ")
	if err != nil {
		return err
	}
	p := dir + "/" + HeartbeatName
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", HeartbeatName, err)
	}
	return os.Rename(tmp, p)
}

// StaleAfter is how long a heartbeat may go untouched before the status
// reader treats the daemon as gone (pid checks catch crashes earlier).
const StaleAfter = 2*30*time.Second + 15*time.Second

// Status is what `haul daemon status --json` prints. Offline it is
// exactly {running:false}. (The heartbeat file keeps "running" for the
// jobs list; here it is "running_jobs" because "running" is the flag.)
type Status struct {
	Running   bool     `json:"running"`
	PID       int      `json:"pid,omitempty"`
	StartedAt string   `json:"started_at,omitempty"`
	LastTick  string   `json:"last_tick,omitempty"`
	Jobs      []string `json:"running_jobs,omitempty"`
}

// ReadStatus inspects the heartbeat file: the daemon counts as running
// only when the pid is alive AND the last tick is recent.
func ReadStatus(dir string, now time.Time) Status {
	data, err := os.ReadFile(dir + "/" + HeartbeatName)
	if err != nil {
		return Status{}
	}
	var hb Heartbeat
	if err := json.Unmarshal(data, &hb); err != nil {
		return Status{}
	}
	if !pidAlive(hb.PID) {
		return Status{}
	}
	if tick, err := time.Parse(time.RFC3339, hb.LastTick); err == nil && now.Sub(tick) > StaleAfter {
		return Status{}
	}
	return Status{
		Running:   true,
		PID:       hb.PID,
		StartedAt: hb.StartedAt,
		LastTick:  hb.LastTick,
		Jobs:      hb.Running,
	}
}

// pidAlive reports whether a process with the pid exists (EPERM counts:
// we may lack signal rights, but the process is there).
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
