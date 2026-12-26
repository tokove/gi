package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"

	"github.com/tokove/gi/ai"
)

// Windows can reject a replacement while another store is accessing the
// destination. Share the lock across instances, keeping temporary writes parallel.
var windowsCatalogMu sync.RWMutex

// FileCatalogStore is a JSON-backed ai.CatalogStore. Use a separate private
// directory per account. Each provider has its own file. Concurrent writers
// replace complete snapshots; the last successful rename wins. Cancellation
// is checked before I/O and before committing a replacement.
type FileCatalogStore struct {
	dir string
}

// NewFileCatalogStore creates no files until the first write. The host owns
// the directory and must keep it private and stable while in use.
func NewFileCatalogStore(dir string) *FileCatalogStore {
	return &FileCatalogStore{dir: dir}
}

func (s *FileCatalogStore) path(providerID string) (string, error) {
	if s.dir == "" || providerID == "" {
		return "", errors.New("agent: missing catalog directory or provider ID")
	}
	// A host-defined provider ID can contain separators or reserved filenames.
	return filepath.Join(s.dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(providerID)))), nil
}

// Read returns an independent snapshot, or nil when no file exists.
func (s *FileCatalogStore) Read(ctx context.Context, providerID string) (*ai.CatalogEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name, err := s.path(providerID)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "windows" {
		windowsCatalogMu.RLock()
	}
	data, err := os.ReadFile(name)
	if runtime.GOOS == "windows" {
		windowsCatalogMu.RUnlock()
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var entry *ai.CatalogEntry
	if json.Unmarshal(data, &entry) != nil || entry == nil {
		return nil, errors.New("agent: invalid model catalog")
	}
	for i := range entry.Models {
		entry.Models[i].Headers = nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return entry, nil
}

// Write replaces one provider's catalog. Request headers are never persisted.
func (s *FileCatalogStore) Write(ctx context.Context, providerID string, entry ai.CatalogEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name, err := s.path(providerID)
	if err != nil {
		return err
	}
	entry.Models = slices.Clone(entry.Models)
	for i := range entry.Models {
		entry.Models[i].Headers = nil
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.dir, ".models-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if runtime.GOOS == "windows" {
		windowsCatalogMu.Lock()
		defer windowsCatalogMu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}

// Delete removes just this provider's cached catalog. Missing files are ignored.
func (s *FileCatalogStore) Delete(ctx context.Context, providerID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name, err := s.path(providerID)
	if err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		windowsCatalogMu.Lock()
		defer windowsCatalogMu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
