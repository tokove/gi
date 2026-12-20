package ai

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"

	"github.com/tokove/gi/ai/auth"
)

// RefreshModelsContext belongs to a single provider invocation. Do not log
// Auth. HTTPClient is the provider's default client and may be nil.
type RefreshModelsContext struct {
	Auth       auth.ModelAuth
	HTTPClient *http.Client
	Force      bool
}

// ModelsRefreshOptions selects dynamic providers. A nil Providers slice
// selects all of them. Static and unknown IDs are ignored.
type ModelsRefreshOptions struct {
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
func (ms *Models) removeRefresh(id string) {
	if state := ms.refreshes[id]; state != nil {
		if state.cancel != nil {
			state.cancel()
		}
		delete(ms.refreshes, id)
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
			updated, err := ms.fetchCatalog(child, p, state.baseline, opts.Force)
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
				return
			}
			p.Models = updated
			ms.providers[id] = p
		}()
	}
	ms.mu.Unlock()
	wg.Wait()
	result.Aborted = ctx.Err() != nil
	return result
}

func (ms *Models) fetchCatalog(ctx context.Context, p Provider, baseline []Model, force bool) ([]Model, error) {
	credentials, err := ms.resolveAuth(ctx, p, Model{}, StreamOptions{}, false)
	if err != nil {
		return nil, err
	}
	opts := RefreshModelsContext{Auth: credentials, HTTPClient: p.Defaults.HTTPClient, Force: force}
	dynamic, err := p.FetchModels(ctx, opts)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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
