// Package instance keeps one deepin-lock per user.
//
// MyGo's RequestSingleInstanceLock already forwards a second launch to the
// first, but it is keyed by the app's name: a build with another -o, a
// renamed copy, or a stale executable kept in this directory each gets a
// lock of its own. As a presence daemon, two copies are worse than a
// duplicate window: both would drive logind, and one could unlock a screen
// the other locked. This lock is on a path the app chooses, so every copy
// of deepin-lock contends for the same file.
package instance

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// ErrAlreadyRunning means another deepin-lock holds the lock, and who it is.
type ErrAlreadyRunning struct {
	PID int
}

func (e *ErrAlreadyRunning) Error() string {
	if e.PID > 0 {
		return fmt.Sprintf("deepin-lock 已在运行（pid %d）", e.PID)
	}
	return "deepin-lock 已在运行"
}

// Lock is the held lock file. Release it when the process exits; the kernel
// drops it either way.
type Lock struct {
	f *os.File
}

// Path is where the lock lives: $XDG_RUNTIME_DIR/deepin-lock.lock, else the
// state directory, else /tmp.
func Path() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "deepin-lock.lock")
	}
	if dir := os.Getenv("XDG_STATE_HOME"); dir != "" {
		return filepath.Join(dir, "deepin-lock", "instance.lock")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "state", "deepin-lock", "instance.lock")
	}
	return filepath.Join(os.TempDir(), "deepin-lock.lock")
}

// Acquire takes the lock, or reports the process that holds it.
func Acquire(path string) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		pid := readPID(f)
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, &ErrAlreadyRunning{PID: pid}
		}
		return nil, err
	}
	// Write our pid for the message the next launch prints; a stale value is
	// harmless because the lock itself decides.
	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_, _ = f.WriteString(strconv.Itoa(os.Getpid()) + "\n")
	_ = f.Sync()
	return &Lock{f: f}, nil
}

// Release drops the lock. The file stays: removing it would let two
// processes lock two different files.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	_ = l.f.Close()
	l.f = nil
}

func readPID(f *os.File) int {
	data := make([]byte, 32)
	n, err := f.ReadAt(data, 0)
	if n == 0 || (err != nil && err != io.EOF) {
		return 0
	}
	// Take only the bytes read: the rest of the buffer is zeroes, which
	// TrimSpace does not strip and Atoi rejects.
	pid, err := strconv.Atoi(strings.TrimSpace(string(data[:n])))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}
