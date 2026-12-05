package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSkipNextRoundtrip(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	before := time.Now().UTC().Add(-time.Second)
	markers, err := s.LoadSkipNext()
	if err != nil {
		t.Fatalf("LoadSkipNext (empty): %v", err)
	}
	if len(markers) != 0 {
		t.Fatalf("empty markers = %v", markers)
	}
	if err := s.SetSkipNext("photos"); err != nil {
		t.Fatalf("SetSkipNext: %v", err)
	}
	markers, err = s.LoadSkipNext()
	if err != nil {
		t.Fatalf("LoadSkipNext: %v", err)
	}
	setAt, ok := markers["photos"]
	if !ok {
		t.Fatalf("marker missing: %v", markers)
	}
	ts, err := time.Parse(time.RFC3339, setAt)
	if err != nil || ts.Before(before) {
		t.Fatalf("set_at = %q, want recent RFC3339: %v", setAt, err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "skip-next.json"))
	if err != nil {
		t.Fatalf("read skip-next.json: %v", err)
	}
	var doc map[string]string
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("skip-next.json is not a map of timestamps: %v", err)
	}
	if doc["photos"] != setAt {
		t.Errorf("on-disk set_at = %q, want %q", doc["photos"], setAt)
	}

	// A fresh Store (GUI/daemon restart) sees the persisted marker.
	fresh, _ := New(dir)
	markers, err = fresh.LoadSkipNext()
	if err != nil || markers["photos"] != setAt {
		t.Fatalf("after restart markers = %v, err = %v", markers, err)
	}
	if err := fresh.ClearSkipNext("photos"); err != nil {
		t.Fatalf("ClearSkipNext: %v", err)
	}
	markers, err = s.LoadSkipNext()
	if err != nil || len(markers) != 0 {
		t.Fatalf("after clear markers = %v, err = %v", markers, err)
	}
	if err := s.ClearSkipNext("never-armed"); err != nil {
		t.Fatalf("ClearSkipNext missing: %v", err)
	}
}

func TestConsumeSkipNextOnce(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range []string{"a", "b"} {
		if err := s.SetSkipNext(job); err != nil {
			t.Fatal(err)
		}
	}
	consumed := s.ConsumeSkipNext([]string{"a", "missing", "b"})
	if len(consumed) != 2 || consumed[0] != "a" || consumed[1] != "b" {
		t.Fatalf("consumed = %v, want [a b]", consumed)
	}
	markers, err := s.LoadSkipNext()
	if err != nil || len(markers) != 0 {
		t.Fatalf("markers after consume = %v, err = %v", markers, err)
	}
	if again := s.ConsumeSkipNext([]string{"a"}); len(again) != 0 {
		t.Fatalf("second consume = %v, want empty", again)
	}
}

func TestSkipNextLockBusyDoesNotBlock(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(s.Dir, skipNextLockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := lockSkipNext(lock); err != nil {
		t.Fatalf("hold lock: %v", err)
	}
	defer unlockSkipNext(lock)

	start := time.Now()
	if err := s.SetSkipNext("a"); err == nil {
		t.Fatal("SetSkipNext should fail while state lock is held")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("SetSkipNext blocked for %s", elapsed)
	}
	markers, err := s.LoadSkipNext()
	if err == nil {
		t.Fatalf("LoadSkipNext should report contention, got %v", markers)
	}
	if consumed := s.ConsumeSkipNext([]string{"a"}); len(consumed) != 0 {
		t.Fatalf("ConsumeSkipNext under contention = %v, want empty", consumed)
	}
}
