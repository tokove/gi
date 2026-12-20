package tools

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
)

// Each channel represents one writer. Only the first channel in a queue is
// closed. The mutex protects queue membership, never file I/O.
var (
	mutationMu sync.Mutex
	mutations  = make(map[string][]chan struct{})
)

func lockFile(ctx context.Context, path string) (func(), error) {
	key, err := mutationKey(path)
	if err != nil {
		return nil, err
	}

	ready := make(chan struct{})
	mutationMu.Lock()
	mutations[key] = append(mutations[key], ready)
	if len(mutations[key]) == 1 {
		close(ready)
	}
	mutationMu.Unlock()

	release := func() {
		mutationMu.Lock()
		defer mutationMu.Unlock()
		queue := mutations[key]
		i := slices.Index(queue, ready)
		queue = slices.Delete(queue, i, i+1)
		if len(queue) == 0 {
			delete(mutations, key)
			return
		}
		mutations[key] = queue
		if i == 0 {
			close(queue[0])
		}
	}
	select {
	case <-ready:
	case <-ctx.Done():
	}
	// The queue can advance at the same time as cancellation.
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// Resolve the existing prefix so a new file under a linked directory keeps
// the same queue before and after it is created.
func mutationKey(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var suffix string
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			key := filepath.Join(resolved, suffix)
			if runtime.GOOS == "windows" {
				key = strings.ToLower(key)
			}
			return key, nil
		}
		parent := filepath.Dir(path)
		if !errors.Is(err, fs.ErrNotExist) || parent == path {
			return "", err
		}
		suffix = filepath.Join(filepath.Base(path), suffix)
		path = parent
	}
}
