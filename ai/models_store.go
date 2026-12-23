package ai

import (
	"context"
	"slices"
	"sync"
)

// CatalogEntry holds one dynamic catalog. Times are Unix milliseconds.
// The store is scoped to a host account. Never share personalized catalogs
// between accounts or put secrets in Source or ETag.
type CatalogEntry struct {
	Models                  []Model
	CheckedAt, LastModified int64
	ETag, Source            string
}

// CatalogStore persists provider catalogs. Implementations must be safe for
// concurrent calls and honor cancellation before committing a write. Read
// returns nil for missing entries and a caller-owned snapshot otherwise.
// Write must not retain references to the caller's data.
type CatalogStore interface {
	Read(ctx context.Context, providerID string) (*CatalogEntry, error)
	Write(ctx context.Context, providerID string, entry CatalogEntry) error
	Delete(ctx context.Context, providerID string) error
}

// MemoryCatalogStore keeps snapshots for the lifetime of the store.
// Its zero value is ready to use. Do not copy after first use.
type MemoryCatalogStore struct {
	mu      sync.RWMutex
	entries map[string]CatalogEntry
}

func cloneEntry(e CatalogEntry) CatalogEntry {
	e.Models = slices.Clone(e.Models)
	for i, m := range e.Models {
		e.Models[i] = cloneModel(m)
	}
	return e
}

func (s *MemoryCatalogStore) Read(ctx context.Context, providerID string) (*CatalogEntry, error) {
	s.mu.RLock()
	e, ok := s.entries[providerID]
	s.mu.RUnlock()
	if err := ctx.Err(); err != nil || !ok {
		return nil, err
	}
	snapshot := cloneEntry(e)
	return &snapshot, nil
}

func (s *MemoryCatalogStore) Write(ctx context.Context, providerID string, e CatalogEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	snapshot := cloneEntry(e)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.entries == nil {
		s.entries = make(map[string]CatalogEntry)
	}
	s.entries[providerID] = snapshot
	return nil
}

func (s *MemoryCatalogStore) Delete(ctx context.Context, providerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	delete(s.entries, providerID)
	return nil
}
