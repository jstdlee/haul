package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// LockName is the single-instance lock inside the state dir.
const LockName = "daemon.lock"

// ErrBusy is returned by Acquire when another daemon instance holds the
// lock (CLI exits 3).
var ErrBusy = fmt.Errorf("another daemon is already running")

// Lock wraps the held daemon.lock flock file.
type Lock struct{ f *os.File }

// Acquire takes the exclusive non-blocking flock on state/daemon.lock.
// A second daemon start fails immediately with ErrBusy.
func Acquire(dir string) (*Lock, error) {
	p := filepath.Join(dir, LockName)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", p, err)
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

// Release drops the flock.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	l.f.Close()
	l.f = nil
}
