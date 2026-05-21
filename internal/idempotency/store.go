package idempotency

import (
	"context"
	"sync"
	"time"

	"gadgetconnect/internal/state"
)

type Store interface {
	Seen(ctx context.Context, key string, within time.Duration) (bool, error)
	Mark(ctx context.Context, key string) error
}

type StateStore struct {
	store state.StateStore
}

func NewStateStore(store state.StateStore) *StateStore {
	return &StateStore{store: store}
}

func (s *StateStore) Seen(ctx context.Context, key string, within time.Duration) (bool, error) {
	if s == nil || s.store == nil {
		return false, nil
	}
	return s.store.HasProcessedEvent(key, within)
}

func (s *StateStore) Mark(ctx context.Context, key string) error {
	if s == nil || s.store == nil {
		return nil
	}
	return s.store.MarkProcessedEvent(key)
}

type MemoryStore struct {
	mu        sync.Mutex
	processed map[string]time.Time
	now       func() time.Time
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		processed: make(map[string]time.Time),
		now:       time.Now,
	}
}

func (s *MemoryStore) Seen(ctx context.Context, key string, within time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	at, ok := s.processed[key]
	if !ok {
		return false, nil
	}
	if within <= 0 {
		return true, nil
	}
	if s.now().Sub(at) <= within {
		return true, nil
	}
	delete(s.processed, key)
	return false, nil
}

func (s *MemoryStore) Mark(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.processed[key] = s.now()
	return nil
}
