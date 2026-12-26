package ai

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/tokove/gi/ai/auth"
)

// FetchModelsOptions belongs to a single provider invocation. Do not log
// Auth. HTTPClient is the provider's default client and may be nil.
type FetchModelsOptions struct {
	Auth       auth.RequestCredentials
	HTTPClient *http.Client
	Force      bool
	// Stored is a detached snapshot from the previous successful refresh.
	Stored *CatalogEntry
}

// RefreshOptions selects dynamic providers. A nil Providers slice
// selects all of them. Static and unknown IDs are ignored.
type RefreshOptions struct {
	// Offline restores cached models without resolving credentials or fetching.
	Offline   bool
	Providers []string
	Force     bool
}

// RefreshResult reports independent provider failures. Aborted
// reflects caller cancellation. Completed updates are retained.
type RefreshResult struct {
	Aborted bool
	Errors  map[string]error
}

// baseline is immutable. Replacing this pointer supersedes older requests
// even when a callback ignores cancellation and eventually returns.
type catalogRefresh struct {
	baseline []Model
	cancel   context.CancelFunc
}

// Caller holds ms.mu for writing.
func (ms *Models) removeRefresh(providerID string) {
	if state := ms.refreshes[providerID]; state != nil {
		if state.cancel != nil {
			state.cancel()
		}
		delete(ms.refreshes, providerID)
	}
}

// Refresh runs opt-in discovery concurrently, leaving the last good catalog
// readable until a complete, valid result can be published. Results overlay
// the baseline by type and ID unless the provider declares CatalogSource.
// A later refresh or replacement cancels earlier work for that provider.
// Callbacks must honor ctx.
func (ms *Models) Refresh(ctx context.Context, opts RefreshOptions) RefreshResult {
	result := RefreshResult{Errors: make(map[string]error)}
	if ctx.Err() != nil {
		result.Aborted = true
		return result
	}

	var wg sync.WaitGroup
	ms.mu.Lock()
	for id, old := range ms.refreshes {
		if opts.Providers != nil && !slices.Contains(opts.Providers, id) {
			continue
		}
		if old.cancel != nil {
			old.cancel()
		}
		child, cancel := context.WithCancel(ctx)
		state := &catalogRefresh{baseline: old.baseline, cancel: cancel}
		ms.refreshes[id] = state
		p := ms.providers[id]
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer cancel()
			err := ms.refreshCatalog(child, p, state, opts)
			ms.mu.Lock()
			defer ms.mu.Unlock()
			if ms.refreshes[id] != state {
				return
			}
			state.cancel = nil
			if child.Err() != nil || errors.Is(err, ErrMissingCredentials) {
				return
			}
			if err != nil {
				result.Errors[id] = err
			}
		}()
	}
	ms.mu.Unlock()
	wg.Wait()
	result.Aborted = ctx.Err() != nil
	return result
}

func (ms *Models) refreshCatalog(ctx context.Context, p Provider, state *catalogRefresh, opts RefreshOptions) error {
	var stored *CatalogEntry
	if ms.CatalogStore != nil {
		var err error
		stored, err = ms.CatalogStore.Read(ctx, p.ID)
		if err != nil {
			return err
		}
		if stored != nil && p.CatalogSource != "" && stored.Source != p.CatalogSource {
			stored = nil
		}
		if stored != nil {
			// A cache entry must not introduce credentials or request headers.
			for i := range stored.Models {
				stored.Models[i].Headers = nil
			}
			restored, err := mergeCatalog(p, state.baseline, stored.Models)
			if err != nil {
				return err
			}
			if !ms.publishCatalog(ctx, p, state, restored) {
				return nil
			}
		}
	}
	if opts.Offline || ctx.Err() != nil {
		return ctx.Err()
	}
	credentials, err := ms.resolveProviderAuth(ctx, p, Model{}, StreamOptions{}, nil)
	if err != nil {
		return err
	}
	fetchOpts := FetchModelsOptions{
		Auth:       credentials,
		HTTPClient: p.Defaults.HTTPClient,
		Force:      opts.Force,
		Stored:     stored,
	}
	dynamic, err := p.FetchModels(ctx, fetchOpts)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	updated, err := mergeCatalog(p, state.baseline, dynamic)
	if err != nil {
		return err
	}
	if ms.CatalogStore != nil {
		entry := CatalogEntry{Models: slices.Clone(dynamic), CheckedAt: time.Now().UnixMilli(), Source: p.CatalogSource}
		for i := range entry.Models {
			entry.Models[i].Provider = p.ID
			entry.Models[i].Headers = nil
		}
		if err := ms.saveCatalog(ctx, p.ID, state, entry); err != nil {
			return err
		}
	}
	ms.publishCatalog(ctx, p, state, updated)
	return nil
}

func (ms *Models) publishCatalog(ctx context.Context, p Provider, state *catalogRefresh, models []Model) bool {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.refreshes[p.ID] != state || ctx.Err() != nil {
		return false
	}
	p.Models = models
	ms.providers[p.ID] = p
	return true
}

// Order writes across replacement and re-registration without holding the
// registry lock while the host performs I/O. Recheck after each wait.
func (ms *Models) saveCatalog(ctx context.Context, providerID string, state *catalogRefresh, e CatalogEntry) error {
	for {
		ms.mu.Lock()
		if ctx.Err() != nil || ms.refreshes[providerID] != state {
			ms.mu.Unlock()
			return ctx.Err()
		}
		if done := ms.writes[providerID]; done != nil {
			ms.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-done:
				continue
			}
		}
		if ms.writes == nil {
			ms.writes = make(map[string]chan struct{})
		}
		done := make(chan struct{})
		ms.writes[providerID] = done
		ms.mu.Unlock()
		defer func() {
			ms.mu.Lock()
			delete(ms.writes, providerID)
			close(done)
			ms.mu.Unlock()
		}()
		return ms.CatalogStore.Write(ctx, providerID, e)
	}
}

func mergeCatalog(p Provider, baseline, dynamic []Model) ([]Model, error) {
	p.Models = dynamic
	if err := validateCatalog(p); err != nil {
		return nil, err
	}

	models := slices.Clone(baseline)
	index := make(map[modelKey]int, len(models))
	for i, m := range models {
		index[m.key()] = i
	}
	for _, m := range dynamic {
		m.Provider = p.ID
		if i, ok := index[m.key()]; ok {
			models[i] = cloneModel(m)
		} else {
			models = append(models, cloneModel(m))
		}
	}
	return models, nil
}
