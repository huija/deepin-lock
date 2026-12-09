// Package store persists the small amount of state that must survive a
// restart: whether the current screen lock belongs to deepin-lock.
//
// That flag is the safety interlock between runs. Without it, a restart while
// the screen is locked would look like a user lock and could never unlock;
// with it set wrongly, a restart could unlock a lock the user made. So it is
// only trusted for a bounded time.
package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// State is what survives a restart.
type State struct {
	// OwnedLock reports that deepin-lock applied the current lock.
	OwnedLock bool `json:"owned_lock"`
	// Since is when that lock was applied.
	Since time.Time `json:"since,omitempty"`
}

// Store reads and writes State at a path.
type Store struct {
	path string
	mu   sync.Mutex
}

// Open names the state file. It does not create it.
func Open(path string) *Store {
	return &Store{path: path}
}

// Load reads the state; a missing or broken file is the zero state.
func (s *Store) Load() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.path)
	if err != nil {
		return State{}
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return State{}
	}
	return st
}

// Save writes the state, creating the directory as needed.
func (s *Store) Save(st State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".state-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, s.path)
}

// Clear forgets the state.
func (s *Store) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
