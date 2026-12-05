package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// skip-next.json is a JSON map: job name → RFC3339 timestamp when the
// one-shot marker was armed. Markers live in the state dir, never in the
// config, because the GUI and daemon both write/read them concurrently.
const (
	skipNextName      = "skip-next.json"
	skipNextLockName  = "skip-next.lock"
	skipNextRetryWait = 25 * time.Millisecond
	skipNextMaxWait   = 500 * time.Millisecond
)

func lockSkipNext(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func unlockSkipNext(f *os.File) {
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

// withSkipNextLock runs fn under an exclusive flock on state/skip-next.lock.
// Contention is retried briefly so a daemon tick does not fail when the GUI
// is clicking skip at the same moment.
func (s *Store) withSkipNextLock(fn func() error) error {
	if s == nil || s.Dir == "" {
		return fmt.Errorf("skip-next: empty state dir")
	}
	f, err := os.OpenFile(filepath.Join(s.Dir, skipNextLockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open %s: %w", skipNextLockName, err)
	}
	defer f.Close()
	deadline := time.Now().Add(skipNextMaxWait)
	for {
		err := lockSkipNext(f)
		if err == nil {
			defer unlockSkipNext(f)
			return fn()
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			return fmt.Errorf("flock %s: %w", skipNextLockName, err)
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("%s: %w", skipNextLockName, ErrBusy)
		}
		time.Sleep(skipNextRetryWait)
	}
}

func (s *Store) skipNextPath() string { return filepath.Join(s.Dir, skipNextName) }

func (s *Store) readSkipNextLocked() (map[string]string, error) {
	data, err := os.ReadFile(s.skipNextPath())
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, fmt.Errorf("read %s: %w", skipNextName, err)
	}
	markers := map[string]string{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &markers); err != nil {
			return nil, fmt.Errorf("parse %s: %w", skipNextName, err)
		}
	}
	if markers == nil {
		markers = map[string]string{}
	}
	return markers, nil
}

func (s *Store) writeSkipNextLocked(markers map[string]string) error {
	data, err := json.MarshalIndent(markers, "", "  ")
	if err != nil {
		return err
	}
	p := s.skipNextPath()
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", skipNextName, err)
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("rename %s: %w", skipNextName, err)
	}
	return nil
}

// LoadSkipNext returns job → RFC3339 set-at for all armed markers.
func (s *Store) LoadSkipNext() (map[string]string, error) {
	var markers map[string]string
	err := s.withSkipNextLock(func() error {
		var err error
		markers, err = s.readSkipNextLocked()
		return err
	})
	return markers, err
}

// SetSkipNext arms the one-shot marker for job (idempotent; refreshes set_at).
func (s *Store) SetSkipNext(job string) error {
	if job == "" {
		return fmt.Errorf("skip-next: empty job name")
	}
	return s.withSkipNextLock(func() error {
		markers, err := s.readSkipNextLocked()
		if err != nil {
			return err
		}
		markers[job] = time.Now().UTC().Format(time.RFC3339)
		return s.writeSkipNextLocked(markers)
	})
}

// ClearSkipNext disarms the marker for job; clearing an unarmed job is a no-op.
func (s *Store) ClearSkipNext(job string) error {
	if job == "" {
		return fmt.Errorf("skip-next: empty job name")
	}
	return s.withSkipNextLock(func() error {
		markers, err := s.readSkipNextLocked()
		if err != nil {
			return err
		}
		if _, ok := markers[job]; !ok {
			return nil
		}
		delete(markers, job)
		return s.writeSkipNextLocked(markers)
	})
}

// ConsumeSkipNext atomically removes markers for the given jobs and returns
// the names actually consumed. On lock or I/O failure it consumes nothing.
func (s *Store) ConsumeSkipNext(jobs []string) []string {
	var consumed []string
	err := s.withSkipNextLock(func() error {
		markers, err := s.readSkipNextLocked()
		if err != nil {
			return err
		}
		changed := false
		for _, job := range jobs {
			if _, ok := markers[job]; !ok {
				continue
			}
			delete(markers, job)
			consumed = append(consumed, job)
			changed = true
		}
		if !changed {
			return nil
		}
		return s.writeSkipNextLocked(markers)
	})
	if err != nil {
		return nil
	}
	return consumed
}
