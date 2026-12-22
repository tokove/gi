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

// RefreshModelsContext belongs to a single provider invocation. Do not log
// Auth. HTTPClient is the provider's default client and may be nil.
type RefreshModelsContext struct {
	Auth       auth.ModelAuth
	HTTPClient *http.Client
	Force      bool
	// Stored is a detached snapshot from the previous successful refresh.
	Stored *ModelsStoreEntry
}

// ModelsRefreshOptions selects dynamic providers. A nil Providers slice
// selects all of them. Static and unknown IDs are ignored.
type ModelsRefreshOptions struct {
	// Offline restores cached models without resolving credentials or fetching.
	Offline   bool
	Providers []string
	Force     bool
}

// ModelsRefreshResult reports independent provider failures. Aborted
// reflects caller cancellation. Completed updates are retained.
type ModelsRefreshResult struct {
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
// the registered baseline by ID. A later refresh or provider replacement
// cancels any earlier refresh for that provider. Callbacks must honor ctx.
func (ms *Models) Refresh(ctx context.Context, opts ModelsRefreshOptions) ModelsRefreshResult {
	result := ModelsRefreshResult{Errors: make(map[string]error)}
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

func (ms *Models) refreshCatalog(ctx context.Context, p Provider, state *catalogRefresh, opts ModelsRefreshOptions) error {
	var stored *ModelsStoreEntry
	if ms.ModelsStore != nil {
		var err error
		stored, err = ms.ModelsStore.Read(ctx, p.ID)
		if err != nil {
			return err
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
	fetchOpts := RefreshModelsContext{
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
	if ms.ModelsStore != nil {
		entry := ModelsStoreEntry{Models: slices.Clone(dynamic), CheckedAt: time.Now().UnixMilli()}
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
func (ms *Models) saveCatalog(ctx context.Context, providerID string, state *catalogRefresh, e ModelsStoreEntry) error {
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
		return ms.ModelsStore.Write(ctx, providerID, e)
	}
}

func mergeCatalog(p Provider, baseline, dynamic []Model) ([]Model, error) {
	p.Models = dynamic
	if err := validateCatalog(p); err != nil {
		return nil, err
	}

	models := slices.Clone(baseline)
	index := make(map[string]int, len(models))
	for i, m := range models {
		index[m.ID] = i
	}
	for _, m := range dynamic {
		m.Provider = p.ID
		if i, ok := index[m.ID]; ok {
			models[i] = cloneModel(m)
		} else {
			models = append(models, cloneModel(m))
		}
	}
	return models, nil
}
