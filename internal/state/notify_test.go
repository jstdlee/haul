package state

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNotifyRoundtrip(t *testing.T) {
	dir := t.TempDir()

	// missing file → empty state
	ns, err := LoadNotify(dir)
	if err != nil {
		t.Fatalf("LoadNotify missing: %v", err)
	}
	if ns.Streak("x") != 0 {
		t.Errorf("streak on empty state = %d", ns.Streak("x"))
	}

	ns.Entry("jobA").Streak = 3
	ns.Entry("jobA").LastStatus = "failed"
	ns.Entry("jobA").MarkNotified()
	if err := ns.Save(dir); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// file must be 0600
	fi, err := os.Stat(filepath.Join(dir, notifyName))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}

	ns2, err := LoadNotify(dir)
	if err != nil {
		t.Fatalf("LoadNotify: %v", err)
	}
	if got := ns2.Streak("jobA"); got != 3 {
		t.Errorf("persisted streak = %d, want 3", got)
	}
	if ns2.Entry("jobA").LastStatus != "failed" {
		t.Errorf("last_status = %q", ns2.Entry("jobA").LastStatus)
	}
	if ns2.Entry("jobA").LastNotified == "" {
		t.Errorf("last_notified not stamped")
	}
	// entry creation on demand
	if ns2.Entry("newjob") == nil {
		t.Errorf("Entry should create")
	}
}

func TestNotifyCorruptFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, notifyName), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadNotify(dir); err == nil {
		t.Errorf("corrupt notify.json should error")
	}
}
