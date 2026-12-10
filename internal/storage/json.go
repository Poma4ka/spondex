package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"spondex/internal/domain"
)

const fileName = "state.json"

// Store keeps the application state in a JSON file. All access goes through
// View/Update, which work on deep copies so callers never share memory with the store.
type Store struct {
	path  string
	mu    sync.RWMutex
	state domain.State
}

func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	s := &Store{path: filepath.Join(dir, fileName)}

	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read state: %w", err)
	}
	if err := json.Unmarshal(data, &s.state); err != nil {
		return nil, fmt.Errorf("decode state: %w", err)
	}
	return s, nil
}

// View returns a copy of the current state.
func (s *Store) View() domain.State {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return clone(s.state)
}

// Update applies fn to a copy of the state and persists the result if fn succeeds.
func (s *Store) Update(fn func(*domain.State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := clone(s.state)
	if err := fn(&next); err != nil {
		return err
	}
	if err := s.write(next); err != nil {
		return err
	}
	s.state = next
	return nil
}

func (s *Store) write(st domain.State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write state: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("replace state: %w", err)
	}
	return nil
}

func clone(st domain.State) domain.State {
	data, _ := json.Marshal(st)
	var out domain.State
	_ = json.Unmarshal(data, &out)
	return out
}
