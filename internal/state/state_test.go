package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoundtrip(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	in := []Entry{
		{TS: "2026-12-05T03:00:00Z", Job: "a", Engine: "rsync", Status: "ok", Exit: 0, DurationMS: 1200, Bytes: 4096},
		{TS: "2026-12-05T03:05:00Z", Job: "b", Engine: "zip", Status: "failed", Exit: 1, DurationMS: 30, Error: "zip failed"},
		{TS: "2026-12-05T03:10:00Z", Job: "a", Engine: "restic", Status: "ok", Exit: 0, DurationMS: 500, Snapshot: "abcd1234"},
	}
	for _, e := range in {
		if err := s.Append(e); err != nil {
			t.Fatal(err)
		}
	}

	all, err := s.Query("", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("got %d entries, want 3", len(all))
	}
	for i := range in {
		if all[i] != in[i] {
			t.Errorf("entry %d mismatch:\n got %+v\nwant %+v", i, all[i], in[i])
		}
	}

	// filter by job
	a, err := s.Query("a", "", 0)
	if err != nil || len(a) != 2 {
		t.Fatalf("job filter: %v, %d", err, len(a))
	}
	// filter by status
	failed, err := s.Query("", "failed", 0)
	if err != nil || len(failed) != 1 || failed[0].Job != "b" {
		t.Fatalf("status filter: %v", err)
	}
	// tail limit
	tail, err := s.Query("", "", 2)
	if err != nil || len(tail) != 2 || tail[0].Job != "b" {
		t.Fatalf("tail: %v, %+v", err, tail)
	}
}

func TestHistoryFileFormat(t *testing.T) {
	dir := t.TempDir()
	s, _ := New(dir)
	if err := s.Append(Entry{Job: "a", Engine: "rsync", Status: "ok", Exit: 0, DurationMS: 5}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("want 1 line, got %d", len(lines))
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &m); err != nil {
		t.Fatalf("line not valid JSON: %v", err)
	}
	if m["job"] != "a" || m["status"] != "ok" || m["engine"] != "rsync" {
		t.Errorf("unexpected keys: %v", m)
	}
	if _, ok := m["ts"]; !ok {
		t.Error("missing ts")
	}
	if _, ok := m["bytes"]; ok {
		t.Error("bytes should be omitempty for zero value")
	}
}

func TestRotation(t *testing.T) {
	dir := t.TempDir()
	s, _ := New(dir)
	// write a big fake history directly, over the rotate threshold
	big := strings.Repeat("x", 6*1024*1024)
	if err := os.WriteFile(filepath.Join(dir, "history.jsonl"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	// seed .2 so we can see it being dropped
	if err := os.WriteFile(filepath.Join(dir, "history.jsonl.2"), []byte("old2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(Entry{Job: "post", Engine: "rsync", Status: "ok", Exit: 0, DurationMS: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "history.jsonl.1")); err != nil {
		t.Error("history.jsonl.1 missing after rotate")
	}
	if _, err := os.Stat(filepath.Join(dir, "history.jsonl.2")); !os.IsNotExist(err) {
		t.Error("history.jsonl.2 should have been dropped (keep 2 = current + .1)")
	}
	entries, err := s.Query("", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Job != "post" {
		t.Errorf("after rotation entries = %+v", entries)
	}
}

func TestLockReentrancy(t *testing.T) {
	dir := t.TempDir()
	s, _ := New(dir)
	l1, err := s.Acquire("job1")
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	if _, err := s.Acquire("job1"); err != ErrBusy {
		t.Fatalf("second acquire err = %v, want ErrBusy", err)
	}
	// different job locks independently
	l2, err := s.Acquire("job2")
	if err != nil {
		t.Fatalf("other job acquire: %v", err)
	}
	l1.Release()
	l2.Release()
	// released lock is re-acquirable
	l3, err := s.Acquire("job1")
	if err != nil {
		t.Fatalf("re-acquire after release: %v", err)
	}
	l3.Release()
}
