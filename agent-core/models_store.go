// Package agent provides host-side facilities for running agents with gi.
package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/tokove/gi/ai"
)

// FileModelsStore is a JSON-backed ai.ModelsStore. Use a separate private
// directory per account. Each provider has its own file. Concurrent writers
// replace complete snapshots; the last successful rename wins. Cancellation
// is checked before I/O and before committing a replacement.
type FileModelsStore struct {
	dir string
}

// NewFileModelsStore creates no files until the first write. The host owns
// the directory and must keep it private and stable while in use.
func NewFileModelsStore(dir string) *FileModelsStore {
	return &FileModelsStore{dir: dir}
}

func (s *FileModelsStore) path(id string) (string, error) {
	if s.dir == "" || id == "" {
		return "", errors.New("agent: missing catalog directory or provider ID")
	}
	// A host-defined provider ID can contain separators or reserved filenames.
	return filepath.Join(s.dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(id)))), nil
}

// Read returns an independent snapshot, or nil when no file exists.
func (s *FileModelsStore) Read(ctx context.Context, id string) (*ai.ModelsStoreEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name, err := s.path(id)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var entry *ai.ModelsStoreEntry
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
func (s *FileModelsStore) Write(ctx context.Context, id string, entry ai.ModelsStoreEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name, err := s.path(id)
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
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}

// Delete removes just this provider's cached catalog. Missing files are ignored.
func (s *FileModelsStore) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name, err := s.path(id)
	if err != nil {
		return err
	}
	if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
