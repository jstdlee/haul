// Package state manages the append-only history (history.jsonl), the
// per-job run logs, and re-entrancy flocking.
package state

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Entry is one history.jsonl row.
type Entry struct {
	TS         string `json:"ts"`           // RFC3339
	Job        string `json:"job"`
	Engine     string `json:"engine"`
	Status     string `json:"status"`       // ok | failed
	Exit       int    `json:"exit"`
	DurationMS int64  `json:"duration_ms"`
	Bytes      int64  `json:"bytes,omitempty"`
	Snapshot   string `json:"snapshot,omitempty"`
	ZipCipher  string `json:"zip_cipher,omitempty"`
	Error      string `json:"error,omitempty"`
	DryRun     bool   `json:"dry_run,omitempty"`
	Trigger    string `json:"trigger,omitempty"` // "schedule" when fired by the daemon (M2)
}

const (
	historyName   = "history.jsonl"
	rotateSize    = 5 * 1024 * 1024
	maxKeptRotate = 2 // history.jsonl.1, history.jsonl.2
)

// Store points at a state directory.
type Store struct {
	Dir string
}

// New opens (creating if needed) the state directory.
func New(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create state dir: %w", err)
	}
	return &Store{Dir: dir}, nil
}

func (s *Store) historyPath() string { return filepath.Join(s.Dir, historyName) }

// Append adds one entry, rotating if needed.
func (s *Store) Append(e Entry) error {
	if e.TS == "" {
		e.TS = time.Now().UTC().Format(time.RFC3339)
	}
	if err := s.rotateIfNeeded(); err != nil {
		return err
	}
	f, err := os.OpenFile(s.historyPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open history: %w", err)
	}
	defer f.Close()
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("append history: %w", err)
	}
	return nil
}

// rotateIfNeeded shifts history.jsonl → .1 → .2 at 5MB (keep 2).
func (s *Store) rotateIfNeeded() error {
	fi, err := os.Stat(s.historyPath())
	if err != nil {
		return nil // no file yet
	}
	if fi.Size() < rotateSize {
		return nil
	}
	oldest := filepath.Join(s.Dir, historyName+"."+strconv.Itoa(maxKeptRotate))
	os.Remove(oldest) // drop history.jsonl.2
	for i := maxKeptRotate - 1; i >= 1; i-- {
		os.Rename(
			filepath.Join(s.Dir, historyName+"."+strconv.Itoa(i)),
			filepath.Join(s.Dir, historyName+"."+strconv.Itoa(i+1)),
		)
	}
	return os.Rename(s.historyPath(), filepath.Join(s.Dir, historyName+".1"))
}

// Query filters and returns history entries, newest last by file order.
// job, status filter; limit ≤ 0 = all.
func (s *Store) Query(job, status string, limit int) ([]Entry, error) {
	var entries []Entry
	for _, p := range rotatePaths(s.Dir) {
		f, err := os.Open(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var e Entry
			if err := json.Unmarshal([]byte(line), &e); err != nil {
				continue // skip corrupt lines
			}
			if job != "" && e.Job != job {
				continue
			}
			if status != "" && e.Status != status {
				continue
			}
			entries = append(entries, e)
		}
		f.Close()
	}
	if limit > 0 && len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	return entries, nil
}

func rotatePaths(dir string) []string {
	paths := []string{
		filepath.Join(dir, historyName+"."+strconv.Itoa(maxKeptRotate)),
		filepath.Join(dir, historyName+".1"),
		filepath.Join(dir, historyName),
	}
	var out []string
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil && fi.Size() > 0 {
			out = append(out, p)
		}
	}
	return out
}

// LogFile appends (creating) the per-job run log and returns a closer.
func (s *Store) LogFile(job string) (io.WriteCloser, error) {
	p := filepath.Join(s.Dir, job+".log")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(f, "---- run %s ----\n", time.Now().UTC().Format(time.RFC3339))
	return f, nil
}

// Lock is a re-entrancy guard on state/<job>.lock via flock(LOCK_EX|LOCK_NB).
type Lock struct {
	f *os.File
}

// Acquire tries to grab the job lock; a second concurrent run fails fast.
func (s *Store) Acquire(job string) (*Lock, error) {
	p := filepath.Join(s.Dir, job+".lock")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock %s: %w", p, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if err == syscall.EWOULDBLOCK {
			return nil, ErrBusy
		}
		return nil, fmt.Errorf("flock %s: %w", p, err)
	}
	return &Lock{f: f}, nil
}

// Release drops the lock.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	l.f.Close()
	l.f = nil
}

// ErrBusy is returned when the same job is already running (exit code 3).
var ErrBusy = fmt.Errorf("job is already running (lock busy)")

// LastByJob returns, for each job, its most recent entry.
func (s *Store) LastByJob() (map[string]Entry, error) {
	all, err := s.Query("", "", 0)
	if err != nil {
		return nil, err
	}
	out := map[string]Entry{}
	for _, e := range all {
		out[e.Job] = e
	}
	return out, nil
}

// SortEntries orders entries by timestamp ascending (for display).
func SortEntries(entries []Entry) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].TS < entries[j].TS })
}
