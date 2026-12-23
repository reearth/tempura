package store

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// MemoryStore is an in-memory implementation of Store.
// Not suitable for production as state is lost on restart.
type MemoryStore struct {
	grants        map[string]*GrantState
	mu            sync.RWMutex
	next          int64
	recoveryUntil time.Time
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		grants: make(map[string]*GrantState),
	}
}

func (s *MemoryStore) SaveGrantState(ctx context.Context, state *GrantState) error {
	key, err := state.Key()
	if err != nil {
		return fmt.Errorf("invalid grant state: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	current := s.grants[key]
	if (current == nil && state.Generation != 0) || (current != nil && state.Generation != current.Generation) {
		return ErrConflict
	}
	s.next++
	state.Generation = s.next
	if state.CreatedAt.IsZero() {
		state.CreatedAt = time.Now()
	}
	s.grants[key] = state.clone()
	return nil
}

func (s *MemoryStore) GetGrantState(ctx context.Context, key string) (*GrantState, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.grants[key].clone(), nil
}

func (s *MemoryStore) DeleteGrantState(ctx context.Context, key string, generation int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if state := s.grants[key]; state != nil && state.Generation != generation {
		return ErrConflict
	}
	delete(s.grants, key)
	return nil
}

func (s *MemoryStore) CheckRecovery(ctx context.Context) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if time.Now().Before(s.recoveryUntil) {
		return ErrConflict
	}
	return nil
}

func (s *MemoryStore) LockRecovery(ctx context.Context) (func(context.Context) error, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Now().Before(s.recoveryUntil) {
		return nil, ErrConflict
	}
	until := time.Now().Add(LeaseDuration)
	s.recoveryUntil = until
	return func(context.Context) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.recoveryUntil != until {
			return ErrConflict
		}
		s.recoveryUntil = time.Time{}
		return nil
	}, nil
}

func (s *MemoryStore) ListGrants(ctx context.Context) ([]*GrantState, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var grants []*GrantState
	for _, state := range s.grants {
		if state.Phase != Completed {
			grants = append(grants, state.clone())
		}
	}
	return grants, nil
}

func (s *MemoryStore) Close() error {
	return nil
}

var _ Store = (*MemoryStore)(nil)
