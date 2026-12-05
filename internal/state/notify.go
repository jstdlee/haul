package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// NotifyJob is the persisted hook state for one job: the failure streak
// (consecutive failures) drives failure/recovery notifications.
type NotifyJob struct {
	Streak       int    `json:"streak"` // consecutive failures; 0 = healthy
	LastStatus   string `json:"last_status,omitempty"`
	LastNotified string `json:"last_notified,omitempty"` // RFC3339 of last sent event
}

// NotifyState is the whole state/notify.json document.
type NotifyState struct {
	Jobs map[string]*NotifyJob `json:"jobs"`
}

const notifyName = "notify.json"

// LoadNotify reads state/notify.json; a missing file is an empty state.
func LoadNotify(dir string) (*NotifyState, error) {
	ns := &NotifyState{Jobs: map[string]*NotifyJob{}}
	data, err := os.ReadFile(filepath.Join(dir, notifyName))
	if err != nil {
		if os.IsNotExist(err) {
			return ns, nil
		}
		return nil, fmt.Errorf("read %s: %w", notifyName, err)
	}
	if err := json.Unmarshal(data, ns); err != nil {
		return nil, fmt.Errorf("parse %s: %w", notifyName, err)
	}
	if ns.Jobs == nil {
		ns.Jobs = map[string]*NotifyJob{}
	}
	return ns, nil
}

// Save writes state/notify.json atomically (0600).
func (ns *NotifyState) Save(dir string) error {
	if ns.Jobs == nil {
		ns.Jobs = map[string]*NotifyJob{}
	}
	data, err := json.MarshalIndent(ns, "", "  ")
	if err != nil {
		return err
	}
	p := filepath.Join(dir, notifyName)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", notifyName, err)
	}
	return os.Rename(tmp, p)
}

// Entry returns (creating) the per-job notify state.
func (ns *NotifyState) Entry(job string) *NotifyJob {
	if ns.Jobs == nil {
		ns.Jobs = map[string]*NotifyJob{}
	}
	if n, ok := ns.Jobs[job]; ok {
		return n
	}
	n := &NotifyJob{}
	ns.Jobs[job] = n
	return n
}

// Streak returns the current failure streak for a job.
func (ns *NotifyState) Streak(job string) int {
	if n, ok := ns.Jobs[job]; ok {
		return n.Streak
	}
	return 0
}

// MarkNotified stamps LastNotified with now for a job.
func (n *NotifyJob) MarkNotified() {
	n.LastNotified = time.Now().UTC().Format(time.RFC3339)
}
